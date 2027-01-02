package backup_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/api"
	"github.com/zkingboos/verto/internal/backup"
	"github.com/zkingboos/verto/internal/store"
)

var (
	adminURL string
	dbSeq    atomic.Int64
)

// databaseURL points adminURL at another database of the same container.
func databaseURL(name string) string {
	u, err := url.Parse(adminURL)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + name
	return u.String()
}

func createDatabase(ctx context.Context, stmt string) error {
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, stmt)
	return err
}

// One Postgres container for the package: migrations run once into a template
// database and every test gets its own copy.
func TestMain(m *testing.M) {
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres:", err)
		os.Exit(1)
	}
	adminURL, err = pg.ConnectionString(ctx, "sslmode=disable")
	if err == nil {
		err = createDatabase(ctx, "CREATE DATABASE migrated")
	}
	if err == nil {
		err = api.Migrate(ctx, databaseURL("migrated"))
	}
	code := 1
	if err == nil {
		code = m.Run()
	} else {
		fmt.Fprintln(os.Stderr, "prepare database:", err)
	}
	_ = pg.Terminate(ctx, testcontainers.StopTimeout(0))
	os.Exit(code)
}

func newDB(t *testing.T) (*pgxpool.Pool, *store.Queries) {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("t%d", dbSeq.Add(1))
	check(t, createDatabase(ctx, "CREATE DATABASE "+name+" TEMPLATE migrated"))
	pool, err := pgxpool.New(ctx, databaseURL(name))
	check(t, err)
	t.Cleanup(pool.Close)
	return pool, store.New(pool)
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seed puts at least one row in every archived table, with values that stress
// the text encoding (tabs, newlines, backslashes, NULLs, bytea, arrays, JSON).
func seed(t *testing.T, pool *pgxpool.Pool, q *store.Queries) {
	t.Helper()
	ctx := context.Background()
	must(q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 9007199254740993, Login: "operator"}))(t)
	check(t, q.UpsertSetting(ctx, store.UpsertSettingParams{Key: "vm_url", Value: "https://metrics.acme.example.com"}))
	must(q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "shared-s3", Kind: "s3", Scope: "external", TargetMode: "only", TargetClusters: []string{"cluster-a", `we"ird, {name}`},
		Endpoint: "https://s3.acme.example.com", Column9: []byte(`{"access_key_id":"AK","secret_access_key":"SK"}`),
		Column10: []byte(`{"region":"garage"}`), Enabled: true,
	}))(t)
	ws := must(q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "cluster-a", BaseDomain: "*.acme.example.com"}))(t)
	app := must(q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "backend", Repo: "acme/backend", RecipePath: "deploy.yaml", Image: "registry.acme.example.com/backend",
	}))(t)
	env := must(q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "staging", Namespace: "acme-staging", Mode: "auto"}))(t)
	must(q.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
		EnvironmentID: env.ID, Key: "TRICKY", Value: "tab\there\nnew line \\N \\. ünïcødé 🚀\n\\.\n",
	}))(t)
	must(q.CreateEnvironmentDomain(ctx, store.CreateEnvironmentDomainParams{EnvironmentID: env.ID, Host: "api.acme.example.com", Path: "/"}))(t)
	must(q.CreateManagedResource(ctx, store.CreateManagedResourceParams{EnvironmentID: env.ID, Kind: "postgres", Name: "acme_backend", Secret: "s3cr3t"}))(t)
	dep := must(q.CreateDeploy(ctx, store.CreateDeployParams{AppID: app.ID, EnvironmentID: env.ID, Sha: "abc123", Image: "img:1"}))(t)
	check(t, q.AddDeployEvent(ctx, store.AddDeployEventParams{DeployID: dep.ID, Stage: "pending"}))
	// Remaining tables: direct inserts keep the fixture independent of handlers.
	for _, stmt := range []string{
		`INSERT INTO agents (cluster, agent_token_hash) VALUES ('cluster-a', 'agent-hash')`,
		`INSERT INTO managed_domains (host) VALUES ('*.acme.example.com')`,
		`INSERT INTO deploy_tokens (app_id, token_hash) SELECT id, 'token-hash' FROM apps`,
		`INSERT INTO oidc_trust_policies (app_id, workspace_id, repository) SELECT id, workspace_id, 'acme/backend' FROM apps`,
		`INSERT INTO access_policies (environment_id, provider) SELECT id, 'otp' FROM environments`,
		`INSERT INTO environment_integrations (environment_id, kind, value) SELECT id, 'glitchtip', 'https://key@errors.acme.example.com/1' FROM environments`,
		`UPDATE workspaces SET avatar_data = '\x00ff5c0a0974', avatar_content_type = 'image/png'`,
		`UPDATE deploys SET state = 'done', source = 'token', source_repo = 'acme/backend', deploy_token_id = (SELECT id FROM deploy_tokens LIMIT 1)`,
		`UPDATE users SET is_super_admin = true, avatar_url = 'https://avatars.example.com/1'`,
		`INSERT INTO user_invitations (login, github_id, invited_by) SELECT 'guest', 42, id FROM users`,
		`INSERT INTO permission_grants (invitation_id, permission, scope, app_id) SELECT i.id, 'project:read', 'project', a.id FROM user_invitations i, apps a`,
		`INSERT INTO permission_grants (user_id, permission, scope, workspace_id) SELECT u.id, 'workspace', 'workspace', w.id FROM users u, workspaces w`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// contents returns every archived table as sorted JSON rows.
func contents(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range backup.Tables {
		var v string
		if err := pool.QueryRow(context.Background(),
			"SELECT COALESCE(jsonb_agg(to_jsonb(x) ORDER BY to_jsonb(x)::text)::text, '') FROM "+table+" x").Scan(&v); err != nil {
			t.Fatal(err)
		}
		out[table] = v
	}
	return out
}

func assertSame(t *testing.T, want, got map[string]string) {
	t.Helper()
	for _, table := range backup.Tables {
		if want[table] != got[table] {
			t.Errorf("%s differs\nwant %s\ngot  %s", table, want[table], got[table])
		}
	}
}

func TestBackupRestoreRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, srcQ := newDB(t)
	seed(t, src, srcQ)
	want := contents(t, src)
	for table, rows := range want {
		if rows == "" {
			t.Errorf("fixture leaves %s empty: the round trip would not prove anything for it", table)
		}
	}
	plain, _, err := backup.Dump(ctx, src)
	check(t, err)
	const pass = "a long enough passphrase"
	sealed, err := backup.Encrypt(plain, pass)
	check(t, err)

	for name, data := range map[string][]byte{"plain": plain, "encrypted": sealed} {
		t.Run(name+" into a fresh instance", func(t *testing.T) {
			dst, _ := newDB(t)
			svc := backup.NewService(ctx, dst, backup.Options{})
			_, err := svc.RestoreFirstAccess(ctx, bytes.NewReader(data), pass)
			check(t, err)
			assertSame(t, want, contents(t, dst))
		})
	}

	t.Run("wipe and restore in place", func(t *testing.T) {
		if _, err := src.Exec(ctx, "DELETE FROM workspaces; DELETE FROM users; DELETE FROM agents; DELETE FROM central_settings"); err != nil {
			t.Fatal(err)
		}
		must(srcQ.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "unrelated", Cluster: "c", BaseDomain: "d"}))(t)
		must(srcQ.CreateAgentCommand(ctx, store.CreateAgentCommandParams{Cluster: "cluster-a", Kind: "health", Column3: []byte(`{}`)}))(t)
		svc := backup.NewService(ctx, src, backup.Options{})
		if _, err := svc.RestoreFirstAccess(ctx, bytes.NewReader(plain), ""); !errors.Is(err, backup.ErrInitialized) {
			t.Fatalf("first-access restore on an initialized instance: %v", err)
		}
		_, err := svc.RestoreUpload(ctx, bytes.NewReader(plain), "")
		check(t, err)
		assertSame(t, want, contents(t, src))
		var stale int
		check(t, src.QueryRow(ctx, "SELECT count(*) FROM agent_commands").Scan(&stale))
		if stale != 0 {
			t.Error("stale agent commands survived the restore")
		}
	})
}

// The setup token claims an instance, redeemed tickets must stay redeemed and
// the audit trail must outlive a restore: none of them may travel in a backup.
func TestInstanceSecretsAndTrailStayLocal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, srcQ := newDB(t)
	seed(t, src, srcQ)
	fill := func(pool *pgxpool.Pool, mark string) {
		t.Helper()
		for _, stmt := range []string{
			"INSERT INTO central_settings (key, value) VALUES ('setup_token', '" + mark + "-token')",
			"INSERT INTO access_tickets_used (id, expires_at) VALUES ('" + mark + "-ticket', now() + interval '1 minute')",
			"INSERT INTO audit_logs (actor_type, method, path, status_code) VALUES ('system', 'POST', '/" + mark + "-trail', 200)",
		} {
			_, err := pool.Exec(ctx, stmt)
			check(t, err)
		}
	}
	_, before, err := backup.Dump(ctx, src)
	check(t, err)
	fill(src, "source")
	data, after, err := backup.Dump(ctx, src)
	check(t, err)
	if before != after {
		t.Error("a setup token, ticket or audit entry makes the content look changed")
	}
	if all := backup.ArchiveText(t, data); strings.Contains(all, "source-t") {
		t.Error("the archive holds a setup token, a ticket or an audit entry")
	}

	forged := backup.ForgeSetting(t, data, "setup_token", "forged-token")
	for name, archive := range map[string][]byte{"own": data, "forged": forged} {
		t.Run(name, func(t *testing.T) {
			dst, _ := newDB(t)
			fill(dst, "local")
			_, err := backup.NewService(ctx, dst, backup.Options{}).RestoreFirstAccess(ctx, bytes.NewReader(archive), "")
			check(t, err)
			var tokens int
			var ticket, trail string
			check(t, dst.QueryRow(ctx, `SELECT (SELECT count(*) FROM central_settings WHERE key = 'setup_token'),
				(SELECT string_agg(id, ',') FROM access_tickets_used), (SELECT string_agg(path, ',') FROM audit_logs)`).Scan(&tokens, &ticket, &trail))
			if tokens != 0 || ticket != "local-ticket" || trail != "/local-trail" {
				t.Errorf("after the restore: %d setup tokens, tickets %q, trail %q", tokens, ticket, trail)
			}
		})
	}
}

// A restore nobody could manage afterwards is refused as a whole.
func TestRestoreNeedsAnActiveSuperAdmin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, stmt := range map[string]string{
		"no users":             "DELETE FROM users",
		"no super admin":       "UPDATE users SET is_super_admin = false",
		"disabled super admin": "UPDATE users SET status = 'disabled'",
	} {
		t.Run(name, func(t *testing.T) {
			src, srcQ := newDB(t)
			seed(t, src, srcQ)
			check(t, srcQ.UpsertSetting(ctx, store.UpsertSettingParams{Key: "setup_completed", Value: "true"}))
			_, err := src.Exec(ctx, stmt)
			check(t, err)
			data, _, err := backup.Dump(ctx, src)
			check(t, err)

			used, usedQ := newDB(t)
			seed(t, used, usedQ)
			must(usedQ.CreateAgentCommand(ctx, store.CreateAgentCommandParams{Cluster: "cluster-a", Kind: "health", Column3: []byte(`{}`)}))(t)
			want := contents(t, used)
			svc := backup.NewService(ctx, used, backup.Options{})
			if _, err := svc.RestoreUpload(ctx, bytes.NewReader(data), ""); !errors.Is(err, backup.ErrNoAdministrator) {
				t.Errorf("restore: %v", err)
			}
			assertSame(t, want, contents(t, used))
			var commands int
			check(t, used.QueryRow(ctx, "SELECT count(*) FROM agent_commands").Scan(&commands))
			if commands != 1 {
				t.Error("the refused restore dropped agent commands")
			}

			empty, _ := newDB(t)
			want = contents(t, empty)
			svc = backup.NewService(ctx, empty, backup.Options{})
			if _, err := svc.RestoreFirstAccess(ctx, bytes.NewReader(data), ""); !errors.Is(err, backup.ErrNoAdministrator) {
				t.Errorf("first-access restore: %v", err)
			}
			assertSame(t, want, contents(t, empty))
		})
	}
}

func TestRestoreDoesNotReplayUnfinishedDeploys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	_, err := pool.Exec(ctx, "UPDATE deploys SET state = 'pending'")
	check(t, err)
	data, _, err := backup.Dump(ctx, pool)
	check(t, err)
	_, err = backup.NewService(ctx, pool, backup.Options{}).RestoreUpload(ctx, bytes.NewReader(data), "")
	check(t, err)
	var state string
	check(t, pool.QueryRow(ctx, "SELECT state FROM deploys").Scan(&state))
	if state != "failed" {
		t.Fatalf("restored deploy state = %q, agents would run it again", state)
	}
}

// The deploy provenance columns (who deployed) are part of the archive.
func TestRestoreKeepsDeploySource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	data, _, err := backup.Dump(ctx, pool)
	check(t, err)
	_, err = backup.NewService(ctx, pool, backup.Options{}).RestoreUpload(ctx, bytes.NewReader(data), "")
	check(t, err)
	var source, repo string
	var tokenSet bool
	check(t, pool.QueryRow(ctx, "SELECT source, source_repo, deploy_token_id IS NOT NULL FROM deploys").Scan(&source, &repo, &tokenSet))
	if source != "token" || repo != "acme/backend" || !tokenSet {
		t.Fatalf("restored deploy provenance = %q %q token=%v", source, repo, tokenSet)
	}
}

func TestRejectedRestoreLeavesDatabaseUntouched(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	good, _, err := backup.Dump(ctx, pool)
	check(t, err)
	sealed, err := backup.Encrypt(good, "a long enough passphrase")
	check(t, err)
	// Same schema version, valid checksums, but rows that violate a constraint:
	// this fails in the middle of the load, after the tables were cleared.
	dup := backup.ForgeDuplicateEnvironment(t, good)
	newer := backup.ForgeSchemaVersion(t, good, 1<<30)
	unknown := backup.ForgeTableName(t, good, "users", "pg_authid")
	corrupt := bytes.Clone(good)
	corrupt[len(corrupt)/2] ^= 0xff

	// Something newer than the backup must survive every failed attempt.
	check(t, q.UpsertSetting(ctx, store.UpsertSettingParams{Key: "glitchtip_url", Value: "https://errors.acme.example.com"}))
	want := contents(t, pool)
	svc := backup.NewService(ctx, pool, backup.Options{})
	for _, tc := range []struct {
		name string
		data []byte
		pass string
		want error
	}{
		{"corrupted", corrupt, "", backup.ErrInvalidArchive},
		{"wrong passphrase", sealed, "not the passphrase", backup.ErrWrongPassphrase},
		{"missing passphrase", sealed, "", backup.ErrPassphraseRequired},
		{"constraint violation mid-load", dup, "", backup.ErrInvalidArchive},
		{"newer schema", newer, "", backup.ErrNewerSchema},
		{"table outside the allowlist", unknown, "", backup.ErrInvalidArchive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.RestoreUpload(ctx, bytes.NewReader(tc.data), tc.pass); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			assertSame(t, want, contents(t, pool))
		})
	}
}

// Every table must be archived or explicitly excluded, and archived tables
// must not rely on sequences (COPY does not advance them).
func TestEveryTableIsClassified(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, _ := newDB(t)
	rows, err := pool.Query(ctx, `SELECT tablename::text FROM pg_tables WHERE schemaname = 'public'`)
	check(t, err)
	live, err := pgx.CollectRows(rows, pgx.RowTo[string])
	check(t, err)
	known := backup.ClassifiedTables()
	for _, table := range live {
		if !slices.Contains(known, table) {
			t.Errorf("table %q is not classified in internal/backup/tables.go: add it to Tables (backed up) or excludedTables", table)
		}
	}
	for _, table := range known {
		if !slices.Contains(live, table) {
			t.Errorf("internal/backup/tables.go lists unknown table %q", table)
		}
	}
	var sequences int
	check(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns c
		WHERE c.table_name = ANY($1) AND pg_get_serial_sequence(quote_ident(c.table_name), c.column_name) IS NOT NULL`,
		backup.Tables).Scan(&sequences))
	if sequences != 0 {
		t.Error("an archived table uses a sequence: Apply must restore its value")
	}
}

// Dump orders by the first column and ignores volatileColumns: both must match
// the real schema for content hashes to be stable.
func TestContentHashAssumptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, _ := newDB(t)
	for _, table := range backup.Tables {
		var ok bool
		check(t, pool.QueryRow(ctx, "SELECT indkey::text = '1' FROM pg_index WHERE indrelid = $1::regclass AND indisprimary", table).Scan(&ok))
		if !ok {
			t.Errorf("the primary key of %q is not its first column", table)
		}
	}
	for table, cols := range backup.VolatileColumns {
		for _, col := range cols {
			var n int
			check(t, pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE table_name = $1 AND column_name = $2", table, col).Scan(&n))
			if n != 1 {
				t.Errorf("volatileColumns lists unknown column %s.%s", table, col)
			}
		}
	}
}

// ---- S3 ----

type fakeS3 struct {
	*httptest.Server
	mu      sync.Mutex
	objects map[string][]byte
	fail    bool
}

func newFakeS3(t *testing.T) *fakeS3 {
	f := &fakeS3{objects: map[string][]byte{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKTEST/") ||
			r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
			http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
			return
		}
		if f.fail {
			http.Error(w, "SlowDown", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodPut:
			f.objects[r.URL.Path] = body
		case http.MethodGet, http.MethodHead:
			data, ok := f.objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(f.objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeS3) setFail(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = v
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func customTarget(f *fakeS3) store.BackupConfig {
	return store.BackupConfig{
		Enabled: true, IntervalHours: 6, RetentionCount: 2, S3Endpoint: f.URL, S3Region: "garage",
		S3Bucket: "verto-backups", S3Prefix: "/central/", S3AccessKey: "AKTEST", S3SecretKey: "SKTEST",
	}
}

func runManual(t *testing.T, svc *backup.Service, q *store.Queries) store.BackupRun {
	t.Helper()
	run, err := svc.StartManual(context.Background())
	check(t, err)
	svc.Wait()
	run, err = q.GetBackupRun(context.Background(), run.ID)
	check(t, err)
	return run
}

func TestS3BackupRetentionAndRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	s3 := newFakeS3(t)
	s3.objects["/verto-backups/central/not-ours.txt"] = []byte("keep me")
	svc := backup.NewService(ctx, pool, backup.Options{})

	if _, err := svc.StartManual(ctx); !errors.Is(err, backup.ErrNotConfigured) {
		t.Fatalf("unconfigured: %v", err)
	}
	cfg := customTarget(s3)
	cfg.EncryptionEnabled, cfg.EncryptionPassphrase = true, "a long enough passphrase"
	check(t, svc.SaveConfig(ctx, cfg))

	want := contents(t, pool)
	var runs []store.BackupRun
	for range 4 {
		run := runManual(t, svc, q)
		if run.Status != backup.StatusSucceeded || run.SizeBytes == 0 || len(run.Sha256) != 64 || !run.Encrypted {
			t.Fatalf("unexpected run: %+v", run)
		}
		runs = append(runs, run)
	}
	expected := []string{
		"/verto-backups/" + runs[2].S3Key, "/verto-backups/" + runs[3].S3Key, "/verto-backups/central/not-ours.txt",
	}
	slices.Sort(expected)
	if got := s3.keys(); !slices.Equal(got, expected) {
		t.Fatalf("objects after retention = %v, want %v", got, expected)
	}
	if _, _, err := svc.Fetch(ctx, runs[0].ID); !errors.Is(err, backup.ErrNotAvailable) {
		t.Fatalf("fetch pruned run: %v", err)
	}

	// Restore from S3 uses the stored passphrase and keeps the local settings.
	_, err := pool.Exec(ctx, "DELETE FROM workspaces")
	check(t, err)
	_, err = svc.RestoreRun(ctx, runs[3].ID, "")
	check(t, err)
	assertSame(t, want, contents(t, pool))
	if after, err := svc.Config(ctx); err != nil || after.S3SecretKey != "SKTEST" {
		t.Fatalf("backup settings changed by a restore: %+v %v", after, err)
	}

	// An object replaced behind Verto's back is refused.
	s3.mu.Lock()
	s3.objects["/verto-backups/"+runs[3].S3Key] = []byte("garbage")
	s3.mu.Unlock()
	if _, err := svc.RestoreRun(ctx, runs[3].ID, ""); !errors.Is(err, backup.ErrInvalidArchive) {
		t.Fatalf("tampered object: %v", err)
	}
}

func TestServiceProviderTargetSurvivesRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	s3 := newFakeS3(t)
	creds, _ := json.Marshal(map[string]string{"access_key_id": "AKTEST", "secret_access_key": "SKTEST"})
	p := must(q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "backup-s3", Kind: "s3", Scope: "external", TargetMode: "all", TargetClusters: []string{},
		Endpoint: s3.URL, Column9: creds, Column10: []byte(`{"region":"garage"}`), Enabled: true,
	}))(t)
	svc := backup.NewService(ctx, pool, backup.Options{})
	check(t, svc.SaveConfig(ctx, customTarget(s3)))
	cfg, err := svc.Config(ctx)
	check(t, err)
	cfg.ProviderID = p.ID
	check(t, svc.SaveConfig(ctx, cfg))
	run := runManual(t, svc, q)
	if run.Status != backup.StatusSucceeded {
		t.Fatalf("run failed: %s", run.ErrorMessage)
	}
	_, err = svc.RestoreRun(ctx, run.ID, "")
	check(t, err)
	cfg, err = svc.Config(ctx)
	check(t, err)
	if cfg.ProviderID != p.ID {
		t.Fatal("restore unlinked the S3 provider from the backup settings")
	}

	// The custom target saved before is gone, so deleting the provider cannot
	// bring it back.
	if cfg.S3Endpoint+cfg.S3Region+cfg.S3AccessKey+cfg.S3SecretKey != "" {
		t.Errorf("stale custom S3 settings: %+v", cfg)
	}
	_, err = pool.Exec(ctx, "DELETE FROM service_providers WHERE id = $1", p.ID)
	check(t, err)
	if _, err := svc.StartManual(ctx); !errors.Is(err, backup.ErrNotConfigured) {
		t.Errorf("backup after deleting the provider: %v", err)
	}
}

func TestSchedulerRunsOncePerIntervalAcrossReplicas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	s3 := newFakeS3(t)
	svc := backup.NewService(ctx, pool, backup.Options{})
	check(t, svc.SaveConfig(ctx, customTarget(s3)))

	tickAll := func() {
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() { _ = backup.NewService(ctx, pool, backup.Options{}).RunDue(ctx) })
		}
		wg.Wait()
	}
	count := func() int {
		runs, err := q.ListBackupRuns(ctx, 100)
		check(t, err)
		return len(runs)
	}
	shift := func(interval string) {
		_, err := pool.Exec(ctx, "UPDATE backup_runs SET started_at = started_at - $1::interval", interval)
		check(t, err)
	}
	tickAll()
	tickAll()
	if n := count(); n != 1 {
		t.Fatalf("runs in the first interval = %d, want 1", n)
	}
	shift("5 hours")
	if tickAll(); count() != 1 {
		t.Fatal("ran before the interval elapsed")
	}
	_, err := pool.Exec(ctx, "INSERT INTO central_settings (key, value) VALUES ('k', 'v')") // content changed
	check(t, err)
	shift("2 hours")
	s3.setFail(true)
	tickAll()
	runs, err := q.ListBackupRuns(ctx, 1)
	check(t, err)
	if count() != 2 || runs[0].Status != backup.StatusFailed || !strings.Contains(runs[0].ErrorMessage, "503") {
		t.Fatalf("failed upload not recorded: %+v", runs[0])
	}
	s3.setFail(false)
	if tickAll(); count() != 2 {
		t.Fatal("a failed run was retried without delay")
	}
	shift("20 minutes")
	tickAll()
	runs, err = q.ListBackupRuns(ctx, 1)
	check(t, err)
	if count() != 3 || runs[0].Status != backup.StatusSucceeded {
		t.Fatal("a failed run was not retried")
	}

	cfg := customTarget(s3)
	cfg.Enabled = false
	check(t, svc.SaveConfig(ctx, cfg))
	shift("48 hours")
	if tickAll(); count() != 3 {
		t.Fatal("ran while disabled")
	}
}

func TestBackupsAndRestoresExcludeEachOther(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	s3 := newFakeS3(t)
	svc := backup.NewService(ctx, pool, backup.Options{})
	check(t, svc.SaveConfig(ctx, customTarget(s3)))
	data, _, err := backup.Dump(ctx, pool)
	check(t, err)

	s3.mu.Lock() // hold the upload so the run keeps the lock
	run, err := svc.StartManual(ctx)
	if err == nil {
		if _, err := svc.StartManual(ctx); !errors.Is(err, backup.ErrBusy) {
			t.Errorf("second backup: %v", err)
		}
		if _, err := svc.RestoreUpload(ctx, bytes.NewReader(data), ""); !errors.Is(err, backup.ErrBusy) {
			t.Errorf("restore during a backup: %v", err)
		}
	}
	s3.mu.Unlock()
	check(t, err)
	svc.Wait()
	if run, err = q.GetBackupRun(ctx, run.ID); err != nil || run.Status != backup.StatusSucceeded {
		t.Fatalf("run = %+v, %v", run, err)
	}
}

func TestShutdownStopsSchedulerAndRecordsRun(t *testing.T) {
	t.Parallel()
	pool, q := newDB(t)
	s3 := newFakeS3(t)
	ctx, cancel := context.WithCancel(context.Background())
	svc := backup.NewService(ctx, pool, backup.Options{CheckInterval: 10 * time.Millisecond})
	check(t, svc.SaveConfig(ctx, customTarget(s3)))
	s3.mu.Lock()
	svc.Start()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if runs, _ := q.ListBackupRuns(ctx, 1); len(runs) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	done := make(chan struct{})
	go func() { svc.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("service did not stop")
	}
	s3.mu.Unlock()
	runs, err := q.ListBackupRuns(context.Background(), 10)
	check(t, err)
	if len(runs) != 1 || runs[0].Status != backup.StatusFailed || !runs[0].FinishedAt.Valid {
		t.Fatalf("interrupted run not recorded: %+v", runs)
	}
}

func TestSaveConfigValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, _ := newDB(t)
	svc := backup.NewService(ctx, pool, backup.Options{})
	base := store.BackupConfig{
		IntervalHours: 24, RetentionCount: 7, S3Endpoint: "https://backups.acme.example.com", S3Bucket: "verto-backups",
		S3AccessKey: "AK", S3SecretKey: "SK",
	}
	check(t, svc.SaveConfig(ctx, base))
	for name, mutate := range map[string]func(*store.BackupConfig){
		"interval":             func(c *store.BackupConfig) { c.IntervalHours = 0 },
		"retention":            func(c *store.BackupConfig) { c.RetentionCount = 0 },
		"endpoint scheme":      func(c *store.BackupConfig) { c.S3Endpoint = "file:///etc" },
		"endpoint credentials": func(c *store.BackupConfig) { c.S3Endpoint = "https://user:pw@backups.acme.example.com" },
		"metadata endpoint":    func(c *store.BackupConfig) { c.S3Endpoint = "http://169.254.169.254" },
		"bucket path":          func(c *store.BackupConfig) { c.S3Bucket = "a/b" },
		"prefix traversal":     func(c *store.BackupConfig) { c.S3Prefix = "a/../b" },
		"short passphrase":     func(c *store.BackupConfig) { c.EncryptionEnabled, c.EncryptionPassphrase = true, "short" },
		"enabled, no target":   func(c *store.BackupConfig) { c.Enabled, c.S3Bucket = true, "" },
		"missing provider":     func(c *store.BackupConfig) { c.Enabled, c.ProviderID = true, pgtype.UUID{Valid: true} },
	} {
		cfg := base
		mutate(&cfg)
		if err := svc.SaveConfig(ctx, cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestScheduledBackupSkipsUnchangedContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool, q := newDB(t)
	seed(t, pool, q)
	s3 := newFakeS3(t)
	svc := backup.NewService(ctx, pool, backup.Options{})
	cfg := customTarget(s3)
	cfg.RetentionCount = 1
	cfg.EncryptionEnabled, cfg.EncryptionPassphrase = true, "a long enough passphrase"
	check(t, svc.SaveConfig(ctx, cfg))

	exec := func(stmt string) {
		t.Helper()
		_, err := pool.Exec(ctx, stmt)
		check(t, err)
	}
	// next runs one due scheduled backup and checks its outcome.
	next := func(what, want string) store.BackupRun {
		t.Helper()
		exec("UPDATE backup_runs SET started_at = started_at - interval '7 hours'")
		check(t, svc.RunDue(ctx))
		runs, err := q.ListBackupRuns(ctx, 1)
		check(t, err)
		if runs[0].Status != want {
			t.Fatalf("%s: status %q (%s), want %q", what, runs[0].Status, runs[0].ErrorMessage, want)
		}
		if n := len(s3.keys()); n != 1 {
			t.Fatalf("%s: %d objects stored, want 1", what, n)
		}
		return runs[0]
	}

	first := next("first run", backup.StatusSucceeded)
	// More skips than the retention count must not evict the only copy.
	for range 3 {
		exec("UPDATE agents SET last_seen = now()")
		exec("UPDATE users SET updated_at = now(), last_login_at = now()")
		// Rewriting rows moves them on disk without changing them.
		exec("UPDATE deploy_events SET stage = stage")
		if run := next("volatile changes", backup.StatusSkipped); run.DuplicateOf != first.ID {
			t.Fatal("skipped run does not point to the stored backup")
		}
	}
	if got := s3.keys(); got[0] != "/verto-backups/"+first.S3Key {
		t.Fatalf("stored object changed: %v", got)
	}
	runs, err := q.ListBackupRuns(ctx, 1)
	check(t, err)
	if len(runs) != 2 || runs[1].ID != first.ID {
		t.Fatal("history hides the stored backup behind skipped runs")
	}
	_, err = svc.RestoreRun(ctx, first.ID, "")
	check(t, err)
	next("restored from the stored backup", backup.StatusSkipped)

	exec("UPDATE environment_variables SET value = 'changed'")
	next("content changed", backup.StatusSucceeded)
	next("unchanged again", backup.StatusSkipped)

	cfg.EncryptionPassphrase = "another long passphrase"
	check(t, svc.SaveConfig(ctx, cfg))
	next("passphrase changed", backup.StatusSucceeded)

	s3.mu.Lock()
	clear(s3.objects)
	s3.mu.Unlock()
	next("object deleted from the bucket", backup.StatusSucceeded)

	if run := runManual(t, svc, q); run.Status != backup.StatusSucceeded {
		t.Fatalf("manual run: %s", run.Status)
	}
}

func TestBackupRestoreWithNamespaceConflict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, srcQ := newDB(t)
	seed(t, src, srcQ)

	// Add a second workspace with a pre-existing conflict in acme-staging.
	wsB := must(srcQ.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "globex", Cluster: "cluster-a", BaseDomain: "*.globex.example.com"}))(t)
	appB := must(srcQ.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: wsB.ID, Name: "shop", Repo: "globex/shop", RecipePath: "deploy.yaml", Image: "img",
	}))(t)
	_, err := src.Exec(ctx, "SET session_replication_role = replica")
	check(t, err)
	_, err = src.Exec(ctx, `INSERT INTO environments (app_id, workspace_id, name, namespace, mode) VALUES ($1, $2, 'staging', 'acme-staging', 'auto')`, appB.ID, wsB.ID)
	check(t, err)
	_, err = src.Exec(ctx, "SET session_replication_role = origin")
	check(t, err)

	want := contents(t, src)
	plain, _, err := backup.Dump(ctx, src)
	check(t, err)

	// Fresh restore.
	dst, dstQ := newDB(t)
	_, err = backup.NewService(ctx, dst, backup.Options{}).RestoreFirstAccess(ctx, bytes.NewReader(plain), "")
	check(t, err)
	assertSame(t, want, contents(t, dst))
	conflicts, err := dstQ.ListNamespaceConflicts(ctx)
	check(t, err)
	if len(conflicts) != 1 || conflicts[0].WorkspaceName != "globex" || conflicts[0].OwnerWorkspaceName != "acme" {
		t.Fatalf("restored conflicts = %+v", conflicts)
	}

	// In-place restore over existing state.
	_, err = backup.NewService(ctx, src, backup.Options{}).RestoreUpload(ctx, bytes.NewReader(plain), "")
	check(t, err)
	assertSame(t, want, contents(t, src))
}

func TestRestorePre0022SharedNamespaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Build a schema-21 archive (no namespace_owners table) without mutating global backup.Tables.
	srcDB, srcQ := newDB(t)
	check(t, srcQ.UpsertSetting(ctx, store.UpsertSettingParams{Key: "setup_completed", Value: "true"}))
	for _, stmt := range []string{
		`INSERT INTO users (github_id, login, is_super_admin) VALUES (1, 'admin', true)`,
		`INSERT INTO workspaces (id, name, cluster, base_domain) VALUES
			('00000000-0000-0000-0000-00000000000a', 'old-ws', 'c1', '*.a.example.com'),
			('00000000-0000-0000-0000-00000000000b', 'new-ws', 'c1', '*.b.example.com')`,
		`INSERT INTO apps (id, workspace_id, name, repo, image) VALUES
			('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-00000000000a', 'app', 'o/a', 'img'),
			('00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-00000000000b', 'app', 'o/b', 'img')`,
		`SET session_replication_role = replica`,
		`INSERT INTO environments (id, app_id, workspace_id, name, namespace, created_at) VALUES
			('00000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-00000000000b', 'prod', 'SHARED', now() - interval '1 day'),
			('00000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-00000000000a', 'prod', 'shared', now() - interval '10 days')`,
		`SET session_replication_role = origin`,
	} {
		if _, err := srcDB.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	raw, _, err := backup.Dump(ctx, srcDB)
	check(t, err)
	archive := backup.ForgePre0022(t, raw)

	dst, dstQ := newDB(t)
	_, err = backup.NewService(ctx, dst, backup.Options{}).RestoreFirstAccess(ctx, bytes.NewReader(archive), "")
	check(t, err)

	var envCount int
	check(t, dst.QueryRow(ctx, "SELECT count(*) FROM environments").Scan(&envCount))
	if envCount != 2 {
		t.Fatalf("restored environments = %d, want 2", envCount)
	}
	owner, err := dstQ.GetNamespaceOwner(ctx, store.GetNamespaceOwnerParams{Cluster: "c1", Namespace: "shared"})
	check(t, err)
	if owner.WorkspaceName != "old-ws" {
		t.Fatalf("backfilled owner = %+v, want old-ws", owner)
	}
	conflicts, err := dstQ.ListNamespaceConflicts(ctx)
	check(t, err)
	if len(conflicts) != 1 || conflicts[0].WorkspaceName != "new-ws" || conflicts[0].OwnerWorkspaceName != "old-ws" {
		t.Fatalf("conflicts after pre-0022 restore = %+v", conflicts)
	}
	oldEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe1}, Valid: true}
	newEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe2}, Valid: true}
	check(t, dstQ.EnsureNamespaceOwnership(ctx, oldEnv))
	if err := dstQ.EnsureNamespaceOwnership(ctx, newEnv); !errors.Is(err, store.ErrNamespaceOwned) {
		t.Fatalf("conflicting env after pre-0022 restore = %v, want ErrNamespaceOwned", err)
	}
}
