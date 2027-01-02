package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zkingboos/verto/internal/store"
)

// This file holds the only hand-written SQL of the feature: whole-table COPY
// and catalog lookups that sqlc cannot express. Table names and row filters
// come exclusively from the constants in tables.go, column names are checked against the
// database catalog, and both are quoted as identifiers.

// ErrInitialized blocks the first-access restore.
var ErrInitialized = errors.New("this instance already holds data, so it cannot be restored from the setup page")

// ErrNoAdministrator refuses a restore after which nobody could administer the
// instance, and nobody could claim it either.
var ErrNoAdministrator = errors.New("this backup has no active super admin, so nobody could manage the instance after restoring it; nothing was changed")

// ErrBusy is returned while another backup or restore holds the lock.
var ErrBusy = errors.New("another backup or restore is already running")

// lockKey is the advisory lock shared by backups and restores on all replicas.
const lockKey int64 = 0x766572746f626b70 // "vertobkp"

// sessionSettings pin the COPY text representation, and make a role subject to
// row-level security fail loudly instead of dumping a filtered subset.
const sessionSettings = `
SET LOCAL datestyle = 'ISO, MDY';
SET LOCAL intervalstyle = 'postgres';
SET LOCAL timezone = 'UTC';
SET LOCAL bytea_output = 'hex';
SET LOCAL extra_float_digits = 1;
SET LOCAL row_security = off;
SET LOCAL statement_timeout = 0;
SET LOCAL lock_timeout = '15s'`

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func quoteAll(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = quote(n)
	}
	return strings.Join(out, ", ")
}

func tableColumns(ctx context.Context, tx pgx.Tx, table string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT attname::text FROM pg_catalog.pg_attribute
		WHERE attrelid = to_regclass($1) AND attnum > 0 AND NOT attisdropped AND attgenerated = ''
		ORDER BY attnum`, quote(table))
	if err != nil {
		return nil, err
	}
	cols, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table %q does not exist", table)
	}
	return cols, nil
}

func schemaVersion(ctx context.Context, tx pgx.Tx) (int64, error) {
	var v int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&v)
	return v, err
}

// txBeginner is satisfied by both a pool and a single connection.
type txBeginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// Dump captures every archived table inside one repeatable-read, read-only
// transaction. It returns the plain archive and a hash of its logical content:
// equal hashes mean a restore would produce the same state, apart from
// volatileColumns and the snapshot time.
func Dump(ctx context.Context, db txBeginner) (archive []byte, contentHash string, err error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, "", fmt.Errorf("begin snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, sessionSettings); err != nil {
		return nil, "", fmt.Errorf("snapshot settings: %w", err)
	}
	version, err := schemaVersion(ctx, tx)
	if err != nil {
		return nil, "", fmt.Errorf("schema version: %w", err)
	}
	content := sha256.New()
	fmt.Fprintf(content, "%d\n", version)
	w, err := newArchiveWriter(version, time.Now())
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	for _, table := range Tables {
		cols, err := tableColumns(ctx, tx, table)
		if err != nil {
			return nil, "", fmt.Errorf("inspect %s: %w", table, err)
		}
		rows, err := copyOut(ctx, tx, &buf, table, cols)
		if err != nil {
			return nil, "", fmt.Errorf("dump %s: %w", table, err)
		}
		if err := w.addTable(table, cols, rows, buf.Bytes()); err != nil {
			return nil, "", fmt.Errorf("archive %s: %w", table, err)
		}
		if volatile := volatileColumns[table]; volatile != nil {
			cols = slices.DeleteFunc(slices.Clone(cols), func(c string) bool { return slices.Contains(volatile, c) })
			if _, err := copyOut(ctx, tx, &buf, table, cols); err != nil {
				return nil, "", fmt.Errorf("hash %s: %w", table, err)
			}
		}
		fmt.Fprintf(content, "%s %q %s\n", table, cols, sumHex(buf.Bytes()))
	}
	archive, err = w.finish()
	return archive, hex.EncodeToString(content.Sum(nil)), err
}

// copyOut replaces buf with the rows of table. Ordering by the first column
// (every archived table's primary key) keeps the output independent of where
// updates moved rows on disk.
func copyOut(ctx context.Context, tx pgx.Tx, buf *bytes.Buffer, table string, cols []string) (int64, error) {
	buf.Reset()
	where := ""
	if filter := rowFilters[table]; filter != "" {
		where = " WHERE " + filter
	}
	tag, err := tx.Conn().PgConn().CopyTo(ctx, buf,
		"COPY (SELECT "+quoteAll(cols)+" FROM "+quote(table)+where+" ORDER BY 1) TO STDOUT")
	return tag.RowsAffected(), err
}

// Apply replaces the control-plane state with the archive in one transaction:
// any error leaves the database exactly as it was. With firstAccess it refuses
// to run on an initialized instance; that check happens after the tables are
// locked, so a concurrent first login cannot slip in between.
func Apply(ctx context.Context, db txBeginner, a *Archive, firstAccess bool) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin restore: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := store.New(tx)

	if _, err := tx.Exec(ctx, sessionSettings); err != nil {
		return fmt.Errorf("restore settings: %w", err)
	}
	// A login decides who becomes the first administrator under this lock.
	if err := q.LockUserAdministration(ctx); err != nil {
		return fmt.Errorf("lock user administration: %w", err)
	}
	if locked, err := q.TryRestoreLock(ctx, lockKey); err != nil {
		return fmt.Errorf("restore lock: %w", err)
	} else if !locked {
		return ErrBusy
	}
	replaced := slices.Concat(Tables, transientTables)
	// EXCLUSIVE blocks writers while readers keep seeing the previous state.
	if _, err := tx.Exec(ctx, "LOCK TABLE "+quoteAll(replaced)+" IN EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("lock tables: %w", err)
	}
	if firstAccess {
		initialized, err := q.IsInstanceInitialized(ctx)
		if err != nil {
			return fmt.Errorf("check instance: %w", err)
		}
		if initialized {
			return ErrInitialized
		}
	}
	if err := checkCompatible(ctx, tx, a.Manifest); err != nil {
		return err
	}

	cfg, err := q.GetBackupConfig(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read backup settings: %w", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL verto.restore_mode = 'on'"); err != nil {
		return fmt.Errorf("enable restore mode: %w", err)
	}
	for _, table := range slices.Backward(replaced) {
		if _, err := tx.Exec(ctx, "DELETE FROM "+quote(table)); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}
	hasNamespaceOwners := false
	next := 0
	err = a.walk(func(_ string, r io.Reader) error {
		if next >= len(a.Manifest.Tables) {
			return nil // manifest entries
		}
		t := a.Manifest.Tables[next]
		next++
		if t.Name == "namespace_owners" {
			hasNamespaceOwners = true
		}
		tag, err := tx.Conn().PgConn().CopyFrom(ctx, r,
			"COPY "+quote(t.Name)+" ("+quoteAll(t.Columns)+") FROM STDIN")
		if err != nil {
			return loadError(t.Name, err)
		}
		if tag.RowsAffected() != t.Rows {
			return fmt.Errorf("%w: table %q has %d rows, expected %d", ErrInvalidArchive, t.Name, tag.RowsAffected(), t.Rows)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL verto.restore_mode = 'off'"); err != nil {
		return fmt.Errorf("disable restore mode: %w", err)
	}
	if a.Manifest.SchemaVersion < 22 || !hasNamespaceOwners {
		if err := q.BackfillNamespaceOwners(ctx); err != nil {
			return fmt.Errorf("backfill namespace ownership: %w", err)
		}
	}
	for table, filter := range rowFilters {
		if _, err := tx.Exec(ctx, "DELETE FROM "+quote(table)+" WHERE NOT ("+filter+")"); err != nil {
			return fmt.Errorf("filter %s: %w", table, err)
		}
	}
	if ok, err := q.HasActiveSuperAdmin(ctx); err != nil {
		return fmt.Errorf("check restored administrators: %w", err)
	} else if !ok {
		return ErrNoAdministrator
	}
	if cfg.ProviderID.Valid {
		if err := q.RelinkBackupProvider(ctx, cfg.ProviderID); err != nil {
			return fmt.Errorf("relink backup provider: %w", err)
		}
	}
	if err := q.FailUnfinishedDeploys(ctx); err != nil {
		return fmt.Errorf("close unfinished deploys: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit restore: %w", err)
	}
	return nil
}

// loadError reports rows the database refused as an archive problem.
func loadError(table string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23") || strings.HasPrefix(pgErr.Code, "VN")) {
		return fmt.Errorf("%w: table %q was rejected by the database: %s", ErrInvalidArchive, table, pgErr.Message)
	}
	return fmt.Errorf("load %s: %w", table, err)
}

// checkCompatible verifies every table and column of the archive against the
// live schema. Archives from older schemas are accepted: columns added since
// then take their defaults, and the load fails (and rolls back) if that is not
// possible.
func checkCompatible(ctx context.Context, tx pgx.Tx, m Manifest) error {
	current, err := schemaVersion(ctx, tx)
	if err != nil {
		return fmt.Errorf("schema version: %w", err)
	}
	if m.SchemaVersion > current {
		return fmt.Errorf("%w (backup schema %d, this instance %d)", ErrNewerSchema, m.SchemaVersion, current)
	}
	last := -1
	for _, t := range m.Tables {
		pos := slices.Index(Tables, t.Name)
		if pos < 0 {
			return fmt.Errorf("%w: unknown table %q", ErrInvalidArchive, t.Name)
		}
		if pos <= last {
			return fmt.Errorf("%w: table %q is repeated or out of order", ErrInvalidArchive, t.Name)
		}
		last = pos
		live, err := tableColumns(ctx, tx, t.Name)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", t.Name, err)
		}
		if len(t.Columns) == 0 {
			return fmt.Errorf("%w: table %q has no columns", ErrInvalidArchive, t.Name)
		}
		for _, c := range t.Columns {
			if !slices.Contains(live, c) {
				return fmt.Errorf("%w: unknown column %q in table %q", ErrInvalidArchive, c, t.Name)
			}
		}
	}
	if m.SchemaVersion == current && len(m.Tables) != len(Tables) {
		return fmt.Errorf("%w: it does not contain every table", ErrInvalidArchive)
	}
	return nil
}
