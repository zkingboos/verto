package web

import (
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/backup"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/services"
)

const (
	backupsPath = "/settings/backups"
	// backupIOTimeout replaces the server-wide read/write deadlines on routes
	// that move whole archives.
	backupIOTimeout = 10 * time.Minute
	backupRunsShown = 50
)

// backupHandler serves /settings/backups and the first-access restore, which
// only needs svc.
type backupHandler struct {
	h   *Handler
	svc *backup.Service
}

// MountBackups registers the backup routes. The routes table in permissions.go
// limits them to super admins: a backup holds every stored credential. Without
// sign-in everyone counts as one, so only the page explaining that is served.
func (h *Handler) MountBackups(r chi.Router, svc *backup.Service) {
	b := &backupHandler{h: h, svc: svc}
	r.Get(backupsPath, b.page)
	r.Group(func(r chi.Router) {
		r.Use(requireSignIn)
		r.Post(backupsPath, b.save)
		r.Post(backupsPath+"/run", b.runNow)
		r.Post(backupsPath+"/restore", b.restoreUpload)
		r.Get(backupsPath+"/runs/{id}/download", b.download)
		r.Post(backupsPath+"/runs/{id}/restore", b.restoreRun)
	})
}

// signInEnforced fails closed when the request carries no instance state.
func signInEnforced(r *http.Request) bool {
	st, ok := instance.StateFrom(r.Context())
	return ok && st.Gate != instance.GateOpen
}

func requireSignIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !signInEnforced(r) {
			backupFailure(w, r, http.StatusForbidden, "sign_in_required",
				"backups are unavailable until sign-in is configured: anyone who can reach this instance could download every credential or replace everything")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// firstAccessRestore is the WithRestore handler of the backup engine. Callers
// must have checked the setup token.
type firstAccessRestore struct{ backupHandler }

// NewFirstAccessRestore restores an upload into an instance without any data.
func NewFirstAccessRestore(svc *backup.Service) http.Handler {
	return &firstAccessRestore{backupHandler{svc: svc}}
}

// MaxUploadBytes is shown by the onboarding page.
func (f *firstAccessRestore) MaxUploadBytes() int64 { return f.svc.MaxUploadBytes() }

// ServeHTTP checks early to avoid reading a body that would be refused anyway;
// the authoritative check runs inside the restore transaction.
func (f *firstAccessRestore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	initialized, err := f.svc.Initialized(r.Context())
	if err != nil {
		backupError(w, r, err)
		return
	}
	if initialized {
		backupError(w, r, backup.ErrInitialized)
		return
	}
	f.upload(w, r, true)
}

// ---- views ----

// BackupConfigView is the secret-free configuration sent to the UI.
type BackupConfigView struct {
	Enabled           bool   `json:"enabled"`
	IntervalHours     int32  `json:"interval_hours"`
	RetentionCount    int32  `json:"retention_count"`
	ProviderID        string `json:"provider_id"`
	Endpoint          string `json:"endpoint"`
	Region            string `json:"region"`
	Bucket            string `json:"bucket"`
	Prefix            string `json:"prefix"`
	HasAccessKey      bool   `json:"has_access_key"`
	HasSecretKey      bool   `json:"has_secret_key"`
	EncryptionEnabled bool   `json:"encryption_enabled"`
	HasPassphrase     bool   `json:"has_passphrase"`
}

// BackupRunView is one history row.
type BackupRunView struct {
	ID        string `json:"id"`
	Trigger   string `json:"trigger"`
	Status    string `json:"status"`
	Key       string `json:"key"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Encrypted bool   `json:"encrypted"`
	Pruned    bool   `json:"pruned"`
	Available bool   `json:"available"`
	Error     string `json:"error"`
	// DuplicateOf is the start time of the stored backup a skipped run matched.
	DuplicateOf string `json:"duplicate_of"`
	StartedAt   string `json:"started_at"`
	Started     string `json:"started"`
}

// BackupProviderView is one selectable s3 service provider.
type BackupProviderView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Usable   bool   `json:"usable"`
}

func (b *backupHandler) page(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !signInEnforced(r) {
		// Nothing about the configuration or the history leaves the server.
		st, _ := instance.StateFrom(ctx)
		b.h.renderPage(r, w, "BackupsPage", "Backups", "backups", false, httpx.Props{
			"signInRequired": true, "canSetUpSignIn": st.OnboardingOpen,
		})
		return
	}
	cfg, err := b.svc.Config(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	rows, err := b.h.q.ListServiceProvidersByKind(ctx, services.KindS3)
	if err != nil {
		serverError(w, err)
		return
	}
	providers := make([]BackupProviderView, 0, len(rows))
	for _, row := range rows {
		if row.Scope != services.ScopeExternal {
			continue // in-cluster credentials never reach the central
		}
		providers = append(providers, BackupProviderView{
			ID: deploy.UUIDString(row.ID), Name: row.Name,
			Endpoint: services.MaskEndpoint(row.Endpoint), Usable: backup.ProviderUsable(row),
		})
	}
	runs, err := b.svc.Runs(ctx, backupRunsShown)
	if err != nil {
		serverError(w, err)
		return
	}
	available := b.svc.Available(ctx, cfg)
	running := false
	started := make(map[string]string, len(runs))
	for _, run := range runs {
		started[deploy.UUIDString(run.ID)] = timeAgo(run.StartedAt)
	}
	views := make([]BackupRunView, 0, len(runs))
	for _, run := range runs {
		running = running || run.Status == backup.StatusRunning
		views = append(views, BackupRunView{
			ID: deploy.UUIDString(run.ID), Trigger: run.Trigger, Status: run.Status, Key: run.S3Key,
			SizeBytes: run.SizeBytes, SHA256: run.Sha256, Encrypted: run.Encrypted,
			Pruned: run.PrunedAt.Valid, Available: available(run), Error: run.ErrorMessage,
			DuplicateOf: started[deploy.UUIDString(run.DuplicateOf)],
			StartedAt:   run.StartedAt.Time.UTC().Format(time.RFC3339), Started: timeAgo(run.StartedAt),
		})
	}
	b.h.renderPage(r, w, "BackupsPage", "Backups", "backups", running, httpx.Props{
		"config": BackupConfigView{
			Enabled: cfg.Enabled, IntervalHours: cfg.IntervalHours, RetentionCount: cfg.RetentionCount,
			ProviderID: deploy.UUIDString(cfg.ProviderID), Endpoint: cfg.S3Endpoint, Region: cfg.S3Region,
			Bucket: cfg.S3Bucket, Prefix: cfg.S3Prefix,
			HasAccessKey: cfg.S3AccessKey != "", HasSecretKey: cfg.S3SecretKey != "",
			EncryptionEnabled: cfg.EncryptionEnabled, HasPassphrase: cfg.EncryptionPassphrase != "",
		},
		"providers":      providers,
		"runs":           views,
		"maxUploadBytes": b.svc.MaxUploadBytes(),
	})
}

// ---- mutations ----

func (b *backupHandler) save(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		backupFailure(w, r, http.StatusBadRequest, "invalid_form", "invalid form")
		return
	}
	// Start from the stored row: blank secrets keep their current value.
	cfg, err := b.svc.Config(r.Context())
	if err != nil {
		backupError(w, r, err)
		return
	}
	field := func(name string) string { return strings.TrimSpace(r.FormValue(name)) }
	number := func(name string) int32 {
		n, _ := strconv.ParseInt(field(name), 10, 32)
		return int32(n) // 0 is rejected by validation
	}
	cfg.Enabled = field("enabled") == "true"
	cfg.IntervalHours = number("interval_hours")
	cfg.RetentionCount = number("retention_count")
	cfg.S3Bucket = field("bucket")
	cfg.S3Prefix = field("prefix")
	cfg.ProviderID = pgtype.UUID{}
	if id := field("provider_id"); id != "" {
		if cfg.ProviderID, err = deploy.ParseUUID(id); err != nil {
			backupFailure(w, r, http.StatusBadRequest, "invalid_form", "invalid S3 provider")
			return
		}
		provider, err := b.h.q.GetServiceProvider(r.Context(), cfg.ProviderID)
		if err != nil || !backup.ProviderUsable(provider) {
			backupFailure(w, r, http.StatusBadRequest, "invalid_form",
				"the selected S3 provider needs an S3 endpoint, access key id and secret access key")
			return
		}
	} else {
		cfg.S3Endpoint = strings.TrimRight(field("endpoint"), "/")
		cfg.S3Region = field("region")
		if v := field("access_key"); v != "" {
			cfg.S3AccessKey = v
		}
		if v := field("secret_key"); v != "" {
			cfg.S3SecretKey = v
		}
	}
	cfg.EncryptionEnabled = field("encryption_enabled") == "true"
	if v := r.FormValue("passphrase"); v != "" {
		cfg.EncryptionPassphrase = v
	}
	if err := b.svc.SaveConfig(r.Context(), cfg); err != nil {
		backupFailure(w, r, http.StatusBadRequest, "invalid_config", err.Error())
		return
	}
	backupOK(w, r, backupsPath, map[string]any{"message": "Backup settings saved"})
}

func (b *backupHandler) runNow(w http.ResponseWriter, r *http.Request) {
	run, err := b.svc.StartManual(r.Context())
	if err != nil {
		backupError(w, r, err)
		return
	}
	backupOK(w, r, backupsPath, map[string]any{"message": "Backup started", "run_id": deploy.UUIDString(run.ID)})
}

func (b *backupHandler) download(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid backup id")
		return
	}
	extendDeadlines(w)
	run, data, err := b.svc.Fetch(r.Context(), id)
	if err != nil {
		backupError(w, r, err)
		return
	}
	log.Printf("backup %s downloaded by %s", deploy.UUIDString(id), actorName(r))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(run.S3Key)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (b *backupHandler) restoreRun(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		backupFailure(w, r, http.StatusBadRequest, "invalid_form", "invalid backup id")
		return
	}
	extendDeadlines(w)
	m, err := b.svc.RestoreRun(r.Context(), id, r.FormValue("passphrase"))
	b.restored(w, r, m, err)
}

func (b *backupHandler) restoreUpload(w http.ResponseWriter, r *http.Request) {
	b.upload(w, r, false)
}

func (b *backupHandler) upload(w http.ResponseWriter, r *http.Request, firstAccess bool) {
	extendDeadlines(w)
	// Allow for the multipart framing on top of the file itself.
	r.Body = http.MaxBytesReader(w, r.Body, b.svc.MaxUploadBytes()+64<<10)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			backupFailure(w, r, http.StatusRequestEntityTooLarge, "too_large", "the backup file exceeds the upload limit")
			return
		}
		backupFailure(w, r, http.StatusBadRequest, "invalid_form", "expected a multipart form with a backup file")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	file, header, err := r.FormFile("backup")
	if err != nil {
		backupFailure(w, r, http.StatusBadRequest, "invalid_form", "choose a backup file to upload")
		return
	}
	defer file.Close()
	if header.Size > b.svc.MaxUploadBytes() {
		backupFailure(w, r, http.StatusRequestEntityTooLarge, "too_large", "the backup file exceeds the upload limit")
		return
	}
	restore := b.svc.RestoreUpload
	if firstAccess {
		restore = b.svc.RestoreFirstAccess
	}
	m, err := restore(r.Context(), file, r.FormValue("passphrase"))
	b.restored(w, r, m, err)
}

func (b *backupHandler) restored(w http.ResponseWriter, r *http.Request, m backup.Manifest, err error) {
	if err != nil {
		log.Printf("restore requested by %s failed: %v", actorName(r), err)
		backupError(w, r, err)
		return
	}
	log.Printf("control plane restored by %s from a backup taken at %s", actorName(r), m.CreatedAt.Format(time.RFC3339))
	backupOK(w, r, "/", map[string]any{
		"message":    "Backup restored",
		"created_at": m.CreatedAt.Format(time.RFC3339),
	})
}

// ---- helpers ----

func actorName(r *http.Request) string {
	if login := auth.RequestAuthFromContext(r.Context()).User.Login; login != "" {
		return login
	}
	return "an operator without a session"
}

func extendDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(backupIOTimeout)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// backupOK answers scripts with JSON and plain form posts with a redirect.
func backupOK(w http.ResponseWriter, r *http.Request, next string, body map[string]any) {
	if !wantsJSON(r) {
		redirect(w, r, next)
		return
	}
	body["redirect"] = next
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func backupFailure(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if !wantsJSON(r) {
		http.Error(w, msg, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

func backupError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, msg := http.StatusInternalServerError, "internal", "the operation failed; see the server log for details"
	switch {
	case errors.Is(err, backup.ErrInitialized):
		status, code, msg = http.StatusForbidden, "initialized", err.Error()
	case errors.Is(err, backup.ErrPassphraseRequired):
		status, code, msg = http.StatusUnprocessableEntity, "passphrase_required", err.Error()
	case errors.Is(err, backup.ErrWrongPassphrase):
		status, code, msg = http.StatusUnprocessableEntity, "wrong_passphrase", err.Error()
	case errors.Is(err, backup.ErrInvalidArchive), errors.Is(err, backup.ErrNewerSchema), errors.Is(err, backup.ErrNoAdministrator):
		status, code, msg = http.StatusUnprocessableEntity, "invalid_backup", err.Error()
	case errors.Is(err, backup.ErrBusy):
		status, code, msg = http.StatusConflict, "busy", err.Error()
	case errors.Is(err, backup.ErrNotConfigured):
		status, code, msg = http.StatusBadRequest, "not_configured", err.Error()
	case errors.Is(err, backup.ErrNotAvailable), errors.Is(err, pgx.ErrNoRows):
		status, code, msg = http.StatusNotFound, "not_available", backup.ErrNotAvailable.Error()
	default:
		log.Printf("backup: %v", err)
	}
	backupFailure(w, r, status, code, msg)
}
