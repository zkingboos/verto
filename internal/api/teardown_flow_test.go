package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	redismodule "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestEnvironmentRemovalFlowEndToEnd boots Postgres, Redis, a fake Garage
// Admin API, fake Cloudflare Access and a fake GlitchTip, creates an
// environment through the UI (which provisions postgres+redis+s3 and the
// GlitchTip project), configures Cloudflare Access, variables and a custom
// domain, then removes the environment: wrong confirmation is rejected; the
// right one tears down the database/role (after a pg_dump backup), Redis ACL
// user, Garage bucket/key, Cloudflare app and GlitchTip project, deletes the
// environment row and its dependent data, and redirects to the app page.
func TestEnvironmentRemovalFlowEndToEnd(t *testing.T) {
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	redisC, err := redismodule.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatalf("start redis: %v", err)
	}
	t.Cleanup(func() { _ = redisC.Terminate(context.Background()) })
	redisURL, err := redisC.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("redis connection string: %v", err)
	}

	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	garage := newFakeGarage("garage-token")
	garageSrv := httptest.NewServer(garage)
	t.Cleanup(garageSrv.Close)

	cf := newFakeCloudflareAccess()
	cfSrv := httptest.NewServer(cf)
	t.Cleanup(cfSrv.Close)

	var gtDeleted atomic.Int32
	const dsn = "https://publickey@glitchtip.example.com/42"
	gtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme/verto/projects/":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"42","slug":"acme-rem-backend-staging"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme/acme-rem-backend-staging/keys/":
			_, _ = w.Write([]byte(`[{"id":"k1","dsn":"` + dsn + `"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/0/projects/acme/acme-rem-backend-staging/":
			gtDeleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gtSrv.Close)

	backupDir := t.TempDir()
	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "rem-cluster",
		DryRun:      true,
		RecipeRoot:  recipeRoot,
		PollHold:    2 * time.Second,

		PGAdminDSN:       connStr,
		RedisAdminURL:    redisURL,
		GarageAdminURL:   garageSrv.URL,
		GarageAdminToken: "garage-token",
		S3Endpoint:       "https://s3.example.com",
		BackupDir:        backupDir,

		CloudflareAccountID: "acct-1",
		CloudflareAPIToken:  "cf-token",
		CloudflareAPIURL:    cfSrv.URL,
		CloudflareIDPGitHub: "idp-gh",

		GlitchTipURL:   gtSrv.URL,
		GlitchTipToken: "gt-token",
		GlitchTipOrg:   "acme",
		GlitchTipTeam:  "verto",
	}

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-rem", Cluster: "rem-cluster", BaseDomain: "*.rem.example.com",
	})
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "backend", Repo: "example/backend",
		RecipePath: "deploy.yaml", Image: "registry.example.com/acme/backend",
	})
	if err != nil {
		t.Fatalf("seed app: %v", err)
	}

	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	envPath := "/workspaces/acme-rem/apps/backend/environments/staging"
	// 1. create the environment through the UI (provisioning + GlitchTip).
	postForm(t, ts.URL, "/workspaces/acme-rem/apps/backend/environments/preview", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "ConfirmEnvironment")
	postForm(t, ts.URL, "/workspaces/acme-rem/apps/backend/environments", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "")

	// 2. configure Access, a variable and a custom domain.
	postForm(t, ts.URL, envPath+"/access", url.Values{
		"provider": {"github"}, "allowed_emails": {"alice@example.com"},
	}, "")
	postForm(t, ts.URL, envPath+"/variables", url.Values{"key": {"LOG_LEVEL"}, "value": {"info"}}, "")
	postForm(t, ts.URL, envPath+"/domains", url.Values{"host": {"app.example.com"}, "path": {"/api"}}, "")

	env, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: app.ID, Name: "staging"})
	if err != nil {
		t.Fatalf("environment lookup: %v", err)
	}
	resources, err := q.ListManagedResourcesForEnvironment(ctx, env.ID)
	if err != nil || len(resources) != 3 {
		t.Fatalf("resources = %d, err=%v", len(resources), err)
	}
	var pgName, redisName, bucket, s3Key string
	for _, r := range resources {
		switch r.Kind {
		case "postgres":
			pgName = r.Name
		case "redis":
			redisName = r.Name
		case "s3":
			bucket, s3Key = r.Name, r.AccessKeyID
		}
	}

	// 3. confirmation page summarizes everything that will be removed.
	page := getPage(t, ts.URL+envPath+"/delete")
	removePage := requirePage(t, page, "RemoveEnvironment")
	view := decodeProp[struct {
		Environment  string
		Resources    []struct{ Kind, Name, Ref string }
		Variables    int
		Domains      int
		AccessAppID  string
		Integrations []struct{ Kind, ExternalID, Value string }
	}](t, removePage, "view")
	if view.Environment != "staging" || view.Variables != 1 || view.Domains != 1 {
		t.Errorf("remove view = %+v", view)
	}
	if view.AccessAppID == "" {
		t.Error("remove view missing access app id")
	}
	foundKinds := map[string]string{}
	for _, res := range view.Resources {
		foundKinds[res.Kind] = res.Name
	}
	if foundKinds["postgres"] != pgName || foundKinds["redis"] != redisName || foundKinds["s3"] != bucket {
		t.Errorf("remove resources = %+v, want postgres=%s redis=%s s3=%s", view.Resources, pgName, redisName, bucket)
	}
	if len(view.Integrations) != 1 || view.Integrations[0].Kind != "glitchtip" {
		t.Errorf("remove integrations = %+v, want one glitchtip", view.Integrations)
	}
	// environment page links to removal.
	envBody := getPage(t, ts.URL+envPath)
	requirePage(t, envBody, "EnvironmentPage")

	// 4. wrong typed confirmation is rejected and nothing is removed.
	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := noRedirect.PostForm(ts.URL+envPath+"/delete", url.Values{"confirm": {"wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("wrong confirmation status = %d, want 400", resp.StatusCode)
	}
	if _, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: app.ID, Name: "staging"}); err != nil {
		t.Fatalf("environment gone after rejected removal: %v", err)
	}

	// 5. correct confirmation tears everything down and deletes the environment.
	resp, err = noRedirect.PostForm(ts.URL+envPath+"/delete", url.Values{"confirm": {"staging"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/workspaces/acme-rem/apps/backend" {
		t.Fatalf("remove status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: app.ID, Name: "staging"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("environment still exists after removal: %v", err)
	}

	// Postgres database and role are gone, backup exists.
	admin, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("admin connect: %v", err)
	}
	defer admin.Close(ctx)
	var count int
	if err := admin.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname = $1", pgName).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("database %s still exists", pgName)
	}
	if err := admin.QueryRow(ctx, "SELECT count(*) FROM pg_roles WHERE rolname = $1", pgName).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("role %s still exists", pgName)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("backup dir entries = %d, err=%v, want 1 pg_dump file", len(entries), err)
	}
	if !strings.HasPrefix(entries[0].Name(), pgName+"-") || !strings.HasSuffix(entries[0].Name(), ".dump") {
		t.Errorf("backup filename = %q", entries[0].Name())
	}
	dump, err := os.ReadFile(filepath.Join(backupDir, entries[0].Name()))
	if err != nil || len(dump) == 0 || !strings.HasPrefix(string(dump), "PGDMP") {
		t.Errorf("backup file invalid: len=%d err=%v prefix=%q", len(dump), err, string(dump[:min(5, len(dump))]))
	}

	// Redis ACL user is gone.
	redisAddr := strings.TrimPrefix(redisURL, "redis://")
	rc := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer rc.Close()
	acl, err := rc.ACLList(ctx).Result()
	if err != nil {
		t.Fatalf("acl list: %v", err)
	}
	for _, line := range acl {
		if strings.Contains(line, "user "+redisName+" ") {
			t.Errorf("redis ACL user still present: %s", line)
		}
	}

	// Garage bucket/key are gone.
	garage.mu.Lock()
	garageBuckets, garageKeys := len(garage.buckets), len(garage.keys)
	garage.mu.Unlock()
	if garageBuckets != 0 || garageKeys != 0 {
		t.Errorf("garage buckets=%d keys=%d after removal (bucket=%s key=%s)", garageBuckets, garageKeys, bucket, s3Key)
	}

	// Cloudflare Access app deleted, GlitchTip project deleted.
	cf.mu.Lock()
	cfApps, cfDeleted := len(cf.apps), cf.deleted
	cf.mu.Unlock()
	if cfApps != 0 || cfDeleted == 0 {
		t.Errorf("cloudflare apps=%d deleted=%d after removal", cfApps, cfDeleted)
	}
	if gtDeleted.Load() == 0 {
		t.Error("glitchtip project was not deleted")
	}

	// dependent rows cascaded.
	if vars, err := q.ListEnvironmentVariablesForEnvironment(ctx, env.ID); err != nil || len(vars) != 0 {
		t.Errorf("variables after removal = %d, err=%v", len(vars), err)
	}
	if domains, err := q.ListEnvironmentDomainsForEnvironment(ctx, env.ID); err != nil || len(domains) != 0 {
		t.Errorf("domains after removal = %d, err=%v", len(domains), err)
	}
	if resources, err := q.ListManagedResourcesForEnvironment(ctx, env.ID); err != nil || len(resources) != 0 {
		t.Errorf("managed resources after removal = %d, err=%v", len(resources), err)
	}

	// 6. second removal is a 404 (environment no longer exists).
	resp, err = noRedirect.PostForm(ts.URL+envPath+"/delete", url.Values{"confirm": {"staging"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("second removal status = %d, want 404", resp.StatusCode)
	}

	// app page no longer lists staging.
	appPage := getPage(t, ts.URL+"/workspaces/acme-rem/apps/backend")
	if strings.Contains(appPage, "staging.rem.example.com") || strings.Contains(appPage, "backend-staging") {
		t.Errorf("app page still lists removed environment:\n%s", appPage)
	}
}
