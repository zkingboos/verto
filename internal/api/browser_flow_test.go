package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	redismodule "github.com/testcontainers/testcontainers-go/modules/redis"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

// TestBrowserFlowEndToEnd provisions a real PostgreSQL role/database, Redis
// ACL user and S3 bucket key for an environment, then drives the built-in
// browsers through the UI: the SQL console runs as the environment role,
// Redis lists/reads only keys under the ACL prefix, S3 lists/previews objects
// with the scoped key, and the workspace Shared services catalog links to all
// three browsers.
func TestBrowserFlowEndToEnd(t *testing.T) {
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
	redisC, err := redismodule.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatalf("start redis: %v", err)
	}
	t.Cleanup(func() { _ = redisC.Terminate(context.Background()) })
	redisURL, err := redisC.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("redis connection string: %v", err)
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

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-browse", Cluster: "browse-cluster", BaseDomain: "*.browse.example.com",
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
	env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-browse-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	// A second environment without provisioned resources to check 404s.
	_, err = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "empty", Namespace: "acme-browse-empty", Mode: "manual",
	})
	if err != nil {
		t.Fatalf("seed empty environment: %v", err)
	}

	// Fake Garage Admin API + fake S3 API (SigV4-authenticated path-style).
	garage := newFakeGarage("garage-admin-token")
	garageSrv := httptest.NewServer(garage)
	t.Cleanup(garageSrv.Close)
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=") {
			http.Error(w, "missing sigv4 authorization", http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("list-type") == "2" {
			prefix := r.URL.Query().Get("prefix")
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, `<ListBucketResult><Contents><Key>%shello.txt</Key><Size>16</Size><LastModified>2027-01-01T00:00:00Z</LastModified></Contents></ListBucketResult>`, prefix)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/hello.txt") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello s3 object"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(s3Srv.Close)

	provCfg := provision.Config{
		PGAdminDSN:       connStr,
		RedisAdminURL:    redisURL,
		GarageAdminURL:   garageSrv.URL,
		GarageAdminToken: "garage-admin-token",
		S3Endpoint:       s3Srv.URL,
		S3Region:         "garage",
	}
	prov := provision.NewManager(q, provCfg)
	resources, err := prov.Ensure(ctx, env.ID, "acme-browse", "backend", "staging")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if len(resources) != 3 {
		t.Fatalf("resources = %d, want 3", len(resources))
	}
	var pgName, redisName, s3Bucket string
	for _, res := range resources {
		switch res.Kind {
		case "postgres":
			pgName = res.Name
		case "redis":
			redisName = res.Name
		case "s3":
			s3Bucket = res.Name
		}
	}

	// Seed Redis with one key inside the environment's ACL prefix and one
	// belonging to another workspace namespace (must never be visible).
	admin := redis.NewClient(&redis.Options{Addr: strings.TrimPrefix(redisURL, "redis://")})
	defer admin.Close()
	scopedKey := redisName + ":session:1"
	if err := admin.Set(ctx, scopedKey, "ok-value", 0).Err(); err != nil {
		t.Fatalf("seed redis key: %v", err)
	}
	if err := admin.Set(ctx, "other-workspace:secret", "nope", 0).Err(); err != nil {
		t.Fatalf("seed foreign redis key: %v", err)
	}

	cfg := config.Config{
		Addr:             ":0",
		DatabaseURL:      connStr,
		Cluster:          "browse-cluster",
		DryRun:           true,
		PGAdminDSN:       provCfg.PGAdminDSN,
		RedisAdminURL:    provCfg.RedisAdminURL,
		GarageAdminURL:   provCfg.GarageAdminURL,
		GarageAdminToken: provCfg.GarageAdminToken,
		S3Endpoint:       provCfg.S3Endpoint,
		S3Region:         provCfg.S3Region,
	}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: t.TempDir()})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	envPath := "/workspaces/acme-browse/apps/backend/environments/staging"

	// 1. Environment page links every provisioned resource to its browser.
	envBody := getPage(t, ts.URL+envPath)
	envPage := requirePage(t, envBody, "EnvironmentPage")
	resourcesJSON := propJSON(t, envPage, "resources")
	for _, want := range []string{
		envPath + "/browse/postgres", envPath + "/browse/redis", envPath + "/browse/s3",
		pgName, redisName, s3Bucket,
	} {
		if !strings.Contains(resourcesJSON, want) {
			t.Errorf("environment resources prop missing %q: %s", want, resourcesJSON)
		}
	}

	// 2. PostgreSQL SQL console runs as the environment role (never the admin
	// user) and returns columns/rows and the command tag.
	sqlGET := getPage(t, ts.URL+envPath+"/browse/postgres")
	sqlGetPage := requirePage(t, sqlGET, "SQLBrowsePage")
	if got := propJSON(t, sqlGetPage, "v"); !strings.Contains(got, pgName) ||
		!strings.Contains(got, envPath+"/browse/postgres") {
		t.Errorf("SQL page props missing console details: %s", got)
	}
	form := url.Values{"query": {"SELECT current_user AS role, 42 AS answer"}}
	resp, err := http.Post(ts.URL+envPath+"/browse/postgres", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("POST sql: %v", err)
	}
	sqlPageBody := readAll(t, resp)
	resp.Body.Close()
	sqlPage := requirePage(t, sqlPageBody, "SQLBrowsePage")
	sqlView := decodeProp[struct {
		Query      string
		Columns    []string
		Rows       [][]string
		CommandTag string
		Error      string
	}](t, sqlPage, "v")
	if len(sqlView.Columns) != 2 || sqlView.Columns[0] != "role" || sqlView.Columns[1] != "answer" ||
		len(sqlView.Rows) != 1 || len(sqlView.Rows[0]) != 2 || sqlView.Rows[0][0] != pgName ||
		sqlView.Rows[0][1] != "42" || sqlView.CommandTag != "SELECT 1" || sqlView.Query == "" {
		t.Errorf("SQL result props = %+v", sqlView)
	}
	for _, row := range sqlView.Rows {
		for _, cell := range row {
			if cell == "verto" {
				t.Errorf("SQL console ran as the admin role: %+v", sqlView.Rows)
			}
		}
	}
	badForm := url.Values{"query": {"SELECT FROM WHERE"}}
	resp, err = http.Post(ts.URL+envPath+"/browse/postgres", "application/x-www-form-urlencoded", strings.NewReader(badForm.Encode()))
	if err != nil {
		t.Fatalf("POST bad sql: %v", err)
	}
	badPageBody := readAll(t, resp)
	resp.Body.Close()
	badPage := requirePage(t, badPageBody, "SQLBrowsePage")
	badView := decodeProp[struct {
		Error string
	}](t, badPage, "v")
	if !strings.Contains(badView.Error, "syntax error") {
		t.Errorf("bad SQL error prop = %q", badView.Error)
	}

	// 3. Redis browser scans only the environment prefix and reads the key.
	redisListBody := getPage(t, ts.URL+envPath+"/browse/redis?pattern="+url.QueryEscape(redisName+":*"))
	redisListPage := requirePage(t, redisListBody, "RedisBrowsePage")
	redisList := decodeProp[struct {
		Keys []struct {
			Key  string
			Type string
			URL  string
		}
	}](t, redisListPage, "v")
	if len(redisList.Keys) != 1 || redisList.Keys[0].Key != scopedKey || redisList.Keys[0].Type != "string" {
		t.Errorf("redis scan props = %+v", redisList.Keys)
	}
	redisAll := getPage(t, ts.URL+envPath+"/browse/redis")
	if strings.Contains(redisAll, "other-workspace:secret") {
		t.Errorf("redis browser leaked a key outside the ACL prefix:\n%s", redisAll)
	}
	redisDetailBody := getPage(t, ts.URL+envPath+"/browse/redis?pattern="+url.QueryEscape(redisName+":*")+"&key="+url.QueryEscape(scopedKey))
	redisDetailPage := requirePage(t, redisDetailBody, "RedisBrowsePage")
	redisDetail := decodeProp[struct {
		Selected  string
		ValueType string
		Entries   []struct {
			Field string
			Value string
		}
	}](t, redisDetailPage, "v")
	if redisDetail.Selected != scopedKey || len(redisDetail.Entries) == 0 || redisDetail.Entries[0].Value != "ok-value" {
		t.Errorf("redis detail props = %+v", redisDetail)
	}

	// 4. S3 browser lists and previews objects with the environment's key.
	s3ListBody := getPage(t, ts.URL+envPath+"/browse/s3")
	s3ListPage := requirePage(t, s3ListBody, "S3BrowsePage")
	s3List := decodeProp[struct {
		Bucket  string
		Objects []struct {
			Key string
		}
	}](t, s3ListPage, "v")
	if s3List.Bucket != s3Bucket || len(s3List.Objects) != 1 || s3List.Objects[0].Key != "hello.txt" {
		t.Errorf("s3 list props = %+v", s3List)
	}
	s3ObjectBody := getPage(t, ts.URL+envPath+"/browse/s3?key=hello.txt")
	s3ObjectPage := requirePage(t, s3ObjectBody, "S3BrowsePage")
	s3Object := decodeProp[struct {
		Preview     string
		ContentType string
		HasPreview  bool
	}](t, s3ObjectPage, "v")
	if !s3Object.HasPreview || !strings.Contains(s3Object.Preview, "hello s3 object") || s3Object.ContentType != "text/plain" {
		t.Errorf("s3 object props = %+v", s3Object)
	}

	// 5. Workspace Shared services catalog lists all resources with links.
	wsPageBody := getPage(t, ts.URL+"/workspaces/acme-browse")
	wsPage := requirePage(t, wsPageBody, "WorkspacePage")
	if !strings.Contains(propJSON(t, wsPage, "apps"), "backend") {
		t.Errorf("workspace page apps prop missing backend: %s", propJSON(t, wsPage, "apps"))
	}
	sharedBody := getPage(t, ts.URL+"/workspaces/acme-browse/shared")
	sharedPage := requirePage(t, sharedBody, "SharedServicesPage")
	shared := decodeProp[struct {
		Workspace string
		Services  []struct {
			Kind      string
			Name      string
			EnvURL    string
			BrowseURL string
		}
	}](t, sharedPage, "view")
	if shared.Workspace != "acme-browse" || len(shared.Services) != 3 {
		t.Fatalf("shared services props = %+v", shared)
	}
	wantServices := map[string]struct{ name, browse string }{
		"postgres": {pgName, envPath + "/browse/postgres"},
		"redis":    {redisName, envPath + "/browse/redis"},
		"s3":       {s3Bucket, envPath + "/browse/s3"},
	}
	for _, svc := range shared.Services {
		want, ok := wantServices[svc.Kind]
		if !ok || svc.Name != want.name || svc.BrowseURL != want.browse || svc.EnvURL != envPath {
			t.Errorf("shared service = %+v, want %+v", svc, want)
		}
		delete(wantServices, svc.Kind)
	}
	if len(wantServices) != 0 {
		t.Errorf("shared services missing kinds %v", wantServices)
	}

	// 6. Environments without a resource of that kind get 404.
	for _, kind := range []string{"postgres", "redis", "s3"} {
		resp, err := http.Get(ts.URL + "/workspaces/acme-browse/apps/backend/environments/empty/browse/" + kind)
		if err != nil {
			t.Fatalf("GET empty %s: %v", kind, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("empty env %s status = %d, want 404", kind, resp.StatusCode)
		}
	}
}
