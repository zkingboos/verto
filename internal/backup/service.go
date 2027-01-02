package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zkingboos/verto/internal/browser"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

const (
	TriggerScheduled = "scheduled"
	TriggerManual    = "manual"

	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped" // unchanged since the newest stored backup

	// DefaultMaxUploadBytes caps an uploaded backup file.
	DefaultMaxUploadBytes = 50 << 20
	// maxStoredBytes caps an archive read back from S3.
	maxStoredBytes = 1 << 30

	runTimeout       = 15 * time.Minute
	retryMinutes     = 15
	defaultCheckTick = time.Minute
	defaultRegion    = "us-east-1"
	archiveMediaType = "application/octet-stream"
)

var (
	ErrNotConfigured = errors.New("no S3 backup target is configured")
	ErrNotAvailable  = errors.New("this backup is not available in the configured S3 target")
)

// Options tunes a Service; zero values use the defaults.
type Options struct {
	MaxUploadBytes int64
	CheckInterval  time.Duration
}

// Service runs backups and restores against the central's database.
type Service struct {
	pool *pgxpool.Pool
	q    *store.Queries
	opts Options

	ctx       context.Context // cancels manual runs on shutdown
	wg        sync.WaitGroup
	restoring sync.Mutex // bounds restore memory use to one archive per process
}

// NewService returns a Service whose background work stops when ctx is done.
func NewService(ctx context.Context, pool *pgxpool.Pool, opts Options) *Service {
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = DefaultMaxUploadBytes
	}
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = defaultCheckTick
	}
	return &Service{pool: pool, q: store.New(pool), opts: opts, ctx: ctx}
}

// MaxUploadBytes is the largest backup file accepted by an upload.
func (s *Service) MaxUploadBytes() int64 { return s.opts.MaxUploadBytes }

// Start launches the scheduler; Wait blocks until it and any manual run ended.
func (s *Service) Start() {
	s.wg.Go(func() {
		ticker := time.NewTicker(s.opts.CheckInterval)
		defer ticker.Stop()
		for {
			if err := s.RunDue(s.ctx); err != nil && s.ctx.Err() == nil {
				log.Printf("scheduled backup: %v", err)
			}
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

// Wait blocks until background work has finished.
func (s *Service) Wait() { s.wg.Wait() }

// ---- configuration ----

// Config returns the stored configuration, or the defaults when none is saved.
func (s *Service) Config(ctx context.Context) (store.BackupConfig, error) {
	cfg, err := s.q.GetBackupConfig(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.BackupConfig{IntervalHours: 24, RetentionCount: 7}, nil
	}
	return cfg, err
}

// target is a resolved S3 destination.
type target struct {
	endpoint, region, bucket, prefix, accessKey, secretKey string
}

// ProviderUsable reports whether an s3 service provider can hold backups: the
// central needs its S3 endpoint and a static key pair.
func ProviderUsable(row store.ServiceProvider) bool {
	_, err := providerTarget(row)
	return err == nil
}

func providerTarget(row store.ServiceProvider) (target, error) {
	p := services.FromStore(row)
	t := target{
		endpoint:  p.Config.S3Endpoint,
		region:    p.Config.Region,
		accessKey: p.Credentials.AccessKeyID,
		secretKey: p.Credentials.SecretAccessKey,
	}
	if t.endpoint == "" {
		t.endpoint = p.Endpoint
	}
	switch {
	case p.Kind != services.KindS3 || p.Scope != services.ScopeExternal:
		return target{}, fmt.Errorf("provider %q is not an external S3 provider", p.Name)
	case !p.Enabled:
		return target{}, fmt.Errorf("S3 provider %q is disabled", p.Name)
	case t.endpoint == "" || t.accessKey == "" || t.secretKey == "":
		return target{}, fmt.Errorf("S3 provider %q needs an S3 endpoint, access key id and secret access key", p.Name)
	}
	return t, nil
}

func (s *Service) resolveTarget(ctx context.Context, cfg store.BackupConfig) (target, error) {
	t := target{
		endpoint: cfg.S3Endpoint, region: cfg.S3Region,
		accessKey: cfg.S3AccessKey, secretKey: cfg.S3SecretKey,
	}
	if cfg.ProviderID.Valid {
		row, err := s.q.GetServiceProvider(ctx, cfg.ProviderID)
		if err != nil {
			return target{}, fmt.Errorf("load S3 provider: %w", err)
		}
		if t, err = providerTarget(row); err != nil {
			return target{}, fmt.Errorf("%w: %w", ErrNotConfigured, err)
		}
	}
	t.bucket, t.prefix = cfg.S3Bucket, cfg.S3Prefix
	t.endpoint = strings.TrimRight(t.endpoint, "/")
	if t.region == "" {
		t.region = defaultRegion
	}
	if t.endpoint == "" || t.bucket == "" || t.accessKey == "" || t.secretKey == "" {
		return target{}, ErrNotConfigured
	}
	return t, nil
}

// SaveConfig validates and stores cfg.
func (s *Service) SaveConfig(ctx context.Context, cfg store.BackupConfig) error {
	if cfg.IntervalHours < 1 || cfg.IntervalHours > 8760 {
		return errors.New("schedule interval must be between 1 and 8760 hours")
	}
	if cfg.RetentionCount < 1 || cfg.RetentionCount > 1000 {
		return errors.New("retention must be between 1 and 1000 backups")
	}
	cfg.S3Prefix = strings.Trim(cfg.S3Prefix, "/")
	if strings.ContainsAny(cfg.S3Bucket, "/?# ") {
		return errors.New("bucket must be a plain bucket name")
	}
	for _, r := range cfg.S3Prefix {
		if r < 0x20 || r == 0x7f {
			return errors.New("prefix must not contain control characters")
		}
	}
	for _, part := range strings.Split(cfg.S3Prefix, "/") {
		if part == "." || part == ".." {
			return errors.New("prefix must not contain relative path segments")
		}
	}
	if cfg.ProviderID.Valid {
		// The provider's own endpoint and keys are used. Keeping unused ones
		// would silently bring them back if the provider is deleted.
		cfg.S3Endpoint, cfg.S3Region, cfg.S3AccessKey, cfg.S3SecretKey = "", "", "", ""
	} else if cfg.S3Endpoint != "" {
		if err := services.ValidateServiceBaseURL(cfg.S3Endpoint); err != nil {
			return err
		}
		if strings.Contains(cfg.S3Endpoint, "@") {
			return errors.New("S3 endpoint must not embed credentials")
		}
		if err := browser.CheckS3Endpoint(cfg.S3Endpoint); err != nil {
			return err
		}
	}
	if cfg.EncryptionEnabled && len(cfg.EncryptionPassphrase) < 12 {
		return errors.New("encryption needs a passphrase of at least 12 characters")
	}
	if cfg.Enabled {
		if _, err := s.resolveTarget(ctx, cfg); err != nil {
			return fmt.Errorf("scheduled backups need a complete S3 target: %w", err)
		}
	}
	return s.q.UpsertBackupConfig(ctx, store.UpsertBackupConfigParams{
		Enabled: cfg.Enabled, IntervalHours: cfg.IntervalHours, RetentionCount: cfg.RetentionCount,
		ProviderID: cfg.ProviderID, S3Endpoint: cfg.S3Endpoint, S3Region: cfg.S3Region,
		S3Bucket: cfg.S3Bucket, S3Prefix: cfg.S3Prefix, S3AccessKey: cfg.S3AccessKey, S3SecretKey: cfg.S3SecretKey,
		EncryptionEnabled: cfg.EncryptionEnabled, EncryptionPassphrase: cfg.EncryptionPassphrase,
	})
}

// ---- running backups ----

// lease is a connection holding the cross-replica advisory lock.
type lease struct{ conn *pgxpool.Conn }

func (s *Service) acquire(ctx context.Context) (*lease, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	locked, err := store.New(conn).TryBackupLock(ctx, lockKey)
	if err != nil || !locked {
		conn.Release()
		if err == nil {
			err = ErrBusy
		}
		return nil, err
	}
	return &lease{conn}, nil
}

func (l *lease) release() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ok, err := store.New(l.conn).ReleaseBackupLock(ctx, lockKey); err != nil || !ok {
		// Closing the session is the only other way to drop the lock.
		_ = l.conn.Conn().Close(ctx)
	}
	l.conn.Release()
}

// RunDue executes the scheduled backup when it is due. The lock plus the
// second due check guarantee one run per interval across replicas.
func (s *Service) RunDue(ctx context.Context) error {
	if cfg, due, err := s.due(ctx); err != nil || !due || !cfg.Enabled {
		return err
	}
	l, err := s.acquire(ctx)
	if errors.Is(err, ErrBusy) {
		return nil // another replica is on it
	}
	if err != nil {
		return err
	}
	defer l.release()
	cfg, due, err := s.due(ctx)
	if err != nil || !due || !cfg.Enabled {
		return err
	}
	t, targetErr := s.resolveTarget(ctx, cfg)
	run, err := s.begin(ctx, cfg, t, TriggerScheduled)
	if err != nil {
		return err
	}
	if targetErr != nil {
		s.finish(ctx, run, nil, "", targetErr)
		return targetErr
	}
	return s.perform(ctx, l, cfg, t, run)
}

func (s *Service) due(ctx context.Context) (store.BackupConfig, bool, error) {
	cfg, err := s.Config(ctx)
	if err != nil || !cfg.Enabled {
		return cfg, false, err
	}
	due, err := s.q.GetScheduledBackupDue(ctx, store.GetScheduledBackupDueParams{
		IntervalHours: cfg.IntervalHours, RetryMinutes: retryMinutes,
	})
	return cfg, due, err
}

// StartManual records a run and executes it in the background.
func (s *Service) StartManual(ctx context.Context) (store.BackupRun, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return store.BackupRun{}, err
	}
	t, err := s.resolveTarget(ctx, cfg)
	if err != nil {
		return store.BackupRun{}, err
	}
	l, err := s.acquire(ctx)
	if err != nil {
		return store.BackupRun{}, err
	}
	run, err := s.begin(ctx, cfg, t, TriggerManual)
	if err != nil {
		l.release()
		return store.BackupRun{}, err
	}
	s.wg.Go(func() {
		defer l.release()
		if err := s.perform(s.ctx, l, cfg, t, run); err != nil {
			log.Printf("manual backup: %v", err)
		}
	})
	return run, nil
}

// begin must be called while holding the lock.
func (s *Service) begin(ctx context.Context, cfg store.BackupConfig, t target, trigger string) (store.BackupRun, error) {
	if err := s.q.FailInterruptedBackupRuns(ctx); err != nil {
		return store.BackupRun{}, err
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return store.BackupRun{}, err
	}
	key := "verto-" + time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(suffix) + ".verto.tar.gz"
	if cfg.EncryptionEnabled {
		key += ".enc"
	}
	if t.prefix != "" {
		key = t.prefix + "/" + key
	}
	return s.q.CreateBackupRun(ctx, store.CreateBackupRunParams{
		Trigger: trigger, S3Endpoint: t.endpoint, S3Bucket: t.bucket, S3Key: key, Encrypted: cfg.EncryptionEnabled,
		ConfigUpdatedAt: cfg.UpdatedAt,
	})
}

func (s *Service) perform(ctx context.Context, l *lease, cfg store.BackupConfig, t target, run store.BackupRun) error {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	data, contentHash, err := Dump(ctx, l.conn)
	if err == nil && run.Trigger == TriggerScheduled {
		stored, ok, lookupErr := s.unchangedSince(ctx, t, run, contentHash)
		if lookupErr != nil {
			log.Printf("backup deduplication: %v", lookupErr) // upload instead
		}
		if ok {
			return s.q.SkipBackupRun(ctx, store.SkipBackupRunParams{
				ID: run.ID, ContentSha256: contentHash, DuplicateOf: stored.ID,
			})
		}
	}
	if err == nil && cfg.EncryptionEnabled {
		data, err = Encrypt(data, cfg.EncryptionPassphrase)
	}
	if err == nil {
		err = browser.S3PutObject(ctx, t.endpoint, t.region, t.accessKey, t.secretKey, t.bucket, run.S3Key, archiveMediaType, data)
	}
	s.finish(ctx, run, data, contentHash, err)
	if err != nil {
		return err
	}
	// The new backup is safe at this point; anything left is retried next run.
	if err := s.prune(ctx, t, cfg.RetentionCount); err != nil {
		log.Printf("backup retention: %v", err)
	}
	return nil
}

// unchangedSince returns the newest stored backup when uploading run would only
// duplicate it. Comparing plaintext makes this work for encrypted backups, whose
// bytes always differ. Any saved settings change (a new passphrase, prefix or
// encryption switch) forces a fresh upload, and the object must still be in the
// bucket: something else may have deleted it.
func (s *Service) unchangedSince(ctx context.Context, t target, run store.BackupRun, contentHash string) (store.BackupRun, bool, error) {
	last, err := s.q.GetLatestStoredBackupRun(ctx, store.GetLatestStoredBackupRunParams{
		S3Endpoint: t.endpoint, S3Bucket: t.bucket,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return last, false, nil
	}
	if err != nil {
		return last, false, err
	}
	if last.ContentSha256 != contentHash || !last.ConfigUpdatedAt.Valid ||
		!last.ConfigUpdatedAt.Time.Equal(run.ConfigUpdatedAt.Time) {
		return last, false, nil
	}
	size, err := browser.S3ObjectSize(ctx, t.endpoint, t.region, t.accessKey, t.secretKey, t.bucket, last.S3Key)
	if err != nil {
		return last, false, fmt.Errorf("check %s: %w", last.S3Key, err)
	}
	if size != last.SizeBytes {
		return last, false, fmt.Errorf("stored object %s has %d bytes, expected %d", last.S3Key, size, last.SizeBytes)
	}
	return last, true, nil
}

// finish records the outcome even when ctx was cancelled by a shutdown.
func (s *Service) finish(ctx context.Context, run store.BackupRun, data []byte, contentHash string, runErr error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	p := store.FinishBackupRunParams{ID: run.ID, Status: StatusSucceeded}
	if runErr != nil {
		p.Status, p.ErrorMessage = StatusFailed, cleanMessage(runErr.Error())
	} else {
		p.SizeBytes, p.Sha256, p.ContentSha256 = int64(len(data)), sumHex(data), contentHash
	}
	if err := s.q.FinishBackupRun(ctx, p); err != nil {
		log.Printf("record backup result: %v", err)
	}
}

func cleanMessage(msg string) string {
	msg = strings.ReplaceAll(strings.ToValidUTF8(msg, "?"), "\x00", "")
	if len(msg) > 500 {
		msg = msg[:500]
		for !utf8.ValidString(msg) {
			msg = msg[:len(msg)-1]
		}
	}
	return msg
}

// prune deletes this instance's objects beyond the newest keep. It works from
// the run history, so it never touches objects Verto did not write.
func (s *Service) prune(ctx context.Context, t target, keep int32) error {
	old, err := s.q.ListPrunableBackupRuns(ctx, store.ListPrunableBackupRunsParams{
		S3Endpoint: t.endpoint, S3Bucket: t.bucket, Keep: keep,
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range old {
		if err := browser.S3DeleteObject(ctx, t.endpoint, t.region, t.accessKey, t.secretKey, t.bucket, run.S3Key); err != nil {
			errs = append(errs, fmt.Errorf("delete %s: %w", run.S3Key, err))
			continue
		}
		if err := s.q.MarkBackupRunPruned(ctx, run.ID); err != nil {
			errs = append(errs, err)
		}
	}
	if err := s.q.DeleteOldBackupRuns(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Runs returns the newest limit runs plus every backup still stored.
func (s *Service) Runs(ctx context.Context, limit int32) ([]store.BackupRun, error) {
	return s.q.ListBackupRuns(ctx, limit)
}

// Available reports whether the object of run can be read from the target cfg
// points to.
func (s *Service) Available(ctx context.Context, cfg store.BackupConfig) func(store.BackupRun) bool {
	t, err := s.resolveTarget(ctx, cfg)
	return func(run store.BackupRun) bool { return err == nil && t.holds(run) }
}

func (t target) holds(run store.BackupRun) bool {
	return run.Status == StatusSucceeded && !run.PrunedAt.Valid &&
		run.S3Endpoint == t.endpoint && run.S3Bucket == t.bucket
}

// Fetch downloads the archive of a past run and verifies it is byte-for-byte
// the one that was uploaded.
func (s *Service) Fetch(ctx context.Context, id pgtype.UUID) (store.BackupRun, []byte, error) {
	run, err := s.q.GetBackupRun(ctx, id)
	if err != nil {
		return run, nil, err
	}
	cfg, err := s.Config(ctx)
	if err != nil {
		return run, nil, err
	}
	t, err := s.resolveTarget(ctx, cfg)
	if err != nil {
		return run, nil, err
	}
	if !t.holds(run) {
		return run, nil, ErrNotAvailable
	}
	data, err := browser.S3ReadObject(ctx, t.endpoint, t.region, t.accessKey, t.secretKey, t.bucket, run.S3Key, maxStoredBytes)
	if err != nil {
		return run, nil, err
	}
	if sumHex(data) != run.Sha256 {
		return run, nil, fmt.Errorf("%w: the stored object does not match its recorded SHA-256", ErrInvalidArchive)
	}
	return run, data, nil
}

// ---- restoring ----

// Initialized reports whether first-access restore is closed.
func (s *Service) Initialized(ctx context.Context) (bool, error) {
	return s.q.IsInstanceInitialized(ctx)
}

// RestoreUpload replaces the control-plane state with an uploaded archive.
// When the archive is encrypted and no passphrase is given, the configured one
// is tried.
func (s *Service) RestoreUpload(ctx context.Context, file io.Reader, passphrase string) (Manifest, error) {
	return s.restore(ctx, func() ([]byte, error) { return s.readUpload(file) }, passphrase, false)
}

// RestoreFirstAccess is RestoreUpload for an instance nobody signed in to yet.
func (s *Service) RestoreFirstAccess(ctx context.Context, file io.Reader, passphrase string) (Manifest, error) {
	return s.restore(ctx, func() ([]byte, error) { return s.readUpload(file) }, passphrase, true)
}

// RestoreRun replaces the control-plane state with a past run's S3 object.
func (s *Service) RestoreRun(ctx context.Context, id pgtype.UUID, passphrase string) (Manifest, error) {
	return s.restore(ctx, func() ([]byte, error) {
		_, data, err := s.Fetch(ctx, id)
		return data, err
	}, passphrase, false)
}

func (s *Service) readUpload(file io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, s.opts.MaxUploadBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.opts.MaxUploadBytes {
		return nil, fmt.Errorf("%w: file is too large", ErrInvalidArchive)
	}
	return data, nil
}

func (s *Service) restore(ctx context.Context, read func() ([]byte, error), passphrase string, firstAccess bool) (Manifest, error) {
	if !s.restoring.TryLock() {
		return Manifest{}, ErrBusy
	}
	defer s.restoring.Unlock()
	data, err := read()
	if err != nil {
		return Manifest{}, err
	}
	if passphrase == "" && !firstAccess && IsEncrypted(data) {
		cfg, err := s.Config(ctx)
		if err != nil {
			return Manifest{}, err
		}
		passphrase = cfg.EncryptionPassphrase
	}
	a, err := OpenArchive(data, passphrase)
	if err != nil {
		return Manifest{}, err
	}
	if err := Apply(ctx, s.pool, a, firstAccess); err != nil {
		return Manifest{}, err
	}
	return a.Manifest, nil
}
