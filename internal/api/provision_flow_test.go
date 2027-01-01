package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

// TestProvisionedDeployInjectsSecret boots real Postgres and Redis
// (testcontainers) as the admin endpoints, provisions an environment through
// the provisioner, then claims a deploy as the agent and asserts the job
// carries the verto-managed Secret and resolved %VERTO_*% placeholders.
func TestProvisionedDeployInjectsSecret(t *testing.T) {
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

	// recipe with %VERTO_*% placeholders in a temp root.
	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeRoot, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy", "deployment.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  DATABASE_URL: "+provision.PlaceholderDatabase+"\n  REDIS_URL: "+provision.PlaceholderRedis+"\n  S3_BUCKET: "+provision.PlaceholderS3Bucket+"\n  S3_ENDPOINT: "+provision.PlaceholderS3Endpoint+"\n  S3_ACCESS_KEY_ID: "+provision.PlaceholderS3AccessKeyID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// seed workspace/app/env/token/agent (fixture in this test).
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-prov", Cluster: "prov-cluster", BaseDomain: "*.prov.example.com",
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
		AppID: app.ID, Name: "staging", Namespace: "acme-prov-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken("vt_prov_test"),
	}); err != nil {
		t.Fatalf("seed deploy token: %v", err)
	}
	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "prov-cluster", AgentTokenHash: deploy.HashToken("vt_prov_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	// fake Garage Admin API (real bucket/key/grant logic lives in Garage).
	garage := newFakeGarage("garage-admin-token")
	garageSrv := httptest.NewServer(garage)
	t.Cleanup(garageSrv.Close)

	cfg := config.Config{
		Addr:             ":0",
		DatabaseURL:      connStr,
		Cluster:          "prov-cluster",
		AgentToken:       "vt_prov_agent",
		DryRun:           true,
		RecipeRoot:       recipeRoot,
		PollHold:         2 * time.Second,
		PGAdminDSN:       connStr, // verto superuser can CREATE ROLE/DATABASE
		RedisAdminURL:    redisURL,
		GarageAdminURL:   garageSrv.URL,
		GarageAdminToken: "garage-admin-token",
		S3Endpoint:       "https://s3.example.com",
		S3Region:         "garage",
	}

	// provision the environment against the real services.
	prov := provision.NewManager(q, provision.Config{
		PGAdminDSN:       cfg.PGAdminDSN,
		RedisAdminURL:    cfg.RedisAdminURL,
		GarageAdminURL:   cfg.GarageAdminURL,
		GarageAdminToken: cfg.GarageAdminToken,
		S3Endpoint:       cfg.S3Endpoint,
		S3Region:         cfg.S3Region,
	})
	resources, err := prov.Ensure(ctx, env.ID, "acme-prov", "backend", "staging")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if len(resources) != 3 {
		t.Fatalf("expected 3 resources (postgres+redis+s3), got %d", len(resources))
	}

	// the postgres role really works: connect as the created user.
	var pgName, pgPassword string
	for _, res := range resources {
		if res.Kind == "postgres" {
			pgName, pgPassword = res.Name, res.Secret
		}
	}
	pgHost := dsnHost(t, connStr)
	userConn, err := pgx.Connect(ctx, "postgres://"+pgName+":"+pgPassword+"@"+pgHost+"/"+pgName+"?sslmode=disable")
	if err != nil {
		t.Fatalf("connect as provisioned role: %v", err)
	}
	var one int
	if err := userConn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("query as provisioned role: %v", err)
	}
	userConn.Close(ctx)

	// the redis ACL user really works: authenticate as it and write within
	// its prefix; writes outside the prefix must be rejected.
	var redisName, redisPassword string
	for _, res := range resources {
		if res.Kind == "redis" {
			redisName, redisPassword = res.Name, res.Secret
		}
	}
	redisAddr := strings.TrimPrefix(redisURL, "redis://")
	userClient := redis.NewClient(&redis.Options{
		Addr:     redisAddr,
		Username: redisName,
		Password: redisPassword,
	})
	defer userClient.Close()
	if err := userClient.Set(ctx, redisName+":scoped:key", "ok", 0).Err(); err != nil {
		t.Fatalf("redis ACL user write within prefix: %v", err)
	}
	if err := userClient.Set(ctx, "other:key", "nope", 0).Err(); err == nil {
		t.Error("redis ACL user wrote outside its prefix (should be rejected)")
	}

	// the s3 bucket and scoped key exist in Garage and the key is granted
	// read/write on that bucket only.
	var s3Bucket, s3KeyID, s3Secret string
	for _, res := range resources {
		if res.Kind == "s3" {
			s3Bucket, s3KeyID, s3Secret = res.Name, res.AccessKeyID, res.Secret
		}
	}
	if s3Bucket != "acme-prov-backend-staging" {
		t.Fatalf("s3 bucket = %q", s3Bucket)
	}
	if s3KeyID == "" || s3Secret == "" {
		t.Fatalf("s3 key credentials missing: %q/%q", s3KeyID, s3Secret)
	}
	garage.mu.Lock()
	bucketID, bucketOK := garage.buckets[s3Bucket]
	_, keyOK := garage.keys[s3KeyID]
	grantOK := garage.grants[s3KeyID][bucketID]
	bucketCount, keyCount := len(garage.buckets), len(garage.keys)
	garage.mu.Unlock()
	if !bucketOK || !keyOK || !grantOK {
		t.Fatalf("garage state bucket=%v key=%v grant=%v", bucketOK, keyOK, grantOK)
	}

	// idempotent re-provision: no new bucket, key or credential.
	again, err := prov.Ensure(ctx, env.ID, "acme-prov", "backend", "staging")
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if len(again) != 3 {
		t.Fatalf("re-provision resources = %d, want 3", len(again))
	}
	for _, res := range again {
		if res.Kind == "s3" && (res.AccessKeyID != s3KeyID || res.Secret != s3Secret) {
			t.Errorf("s3 credentials changed on re-provision")
		}
	}
	garage.mu.Lock()
	if len(garage.buckets) != bucketCount || len(garage.keys) != keyCount {
		t.Errorf("garage grew on re-provision: buckets %d->%d keys %d->%d",
			bucketCount, len(garage.buckets), keyCount, len(garage.keys))
	}
	garage.mu.Unlock()

	// central with provisioning enabled.
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// POST a deploy, then claim it as the agent.
	body := `{"env":"staging","sha":"provsha001","image":"registry.example.com/acme/backend","actor":"test"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/deploy", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer vt_prov_test")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST deploy: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST deploy: status %d", resp.StatusCode)
	}

	pollReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/agent/poll",
		strings.NewReader(`{"cluster":"prov-cluster"}`))
	pollReq.Header.Set("Authorization", "Bearer vt_prov_agent")
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatalf("agent poll: %v", err)
	}
	defer pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK {
		t.Fatalf("agent poll: status %d", pollResp.StatusCode)
	}
	var job deploy.Job
	if err := json.NewDecoder(pollResp.Body).Decode(&job); err != nil {
		t.Fatalf("decode job: %v", err)
	}

	// the job must carry the managed Secret first, with real connection strings.
	if len(job.Manifests) == 0 {
		t.Fatal("job has no manifests")
	}
	secret := job.Manifests[0]
	if secret.Name != "verto-managed-secret.yaml" {
		t.Fatalf("first manifest = %q, want the managed secret", secret.Name)
	}
	if !strings.Contains(secret.Content, "kind: Secret") ||
		!strings.Contains(secret.Content, "name: verto-managed") ||
		!strings.Contains(secret.Content, "namespace: acme-prov-staging") {
		t.Errorf("secret manifest malformed:\n%s", secret.Content)
	}
	for _, want := range []string{
		"DATABASE_URL:", "REDIS_URL:",
		"S3_BUCKET: acme-prov-backend-staging",
		"S3_ACCESS_KEY_ID: " + s3KeyID,
		"S3_SECRET_ACCESS_KEY: " + s3Secret,
		"S3_ENDPOINT: https://s3.example.com",
		"S3_REGION: garage",
	} {
		if !strings.Contains(secret.Content, want) {
			t.Errorf("secret missing %q:\n%s", want, secret.Content)
		}
	}

	// placeholders resolved in the recipe manifest.
	var cfgMap string
	for _, m := range job.Manifests {
		if m.Name == "deployment.yaml" {
			cfgMap = m.Content
		}
	}
	for _, token := range []string{
		provision.PlaceholderDatabase, provision.PlaceholderRedis,
		provision.PlaceholderS3Bucket, provision.PlaceholderS3Endpoint,
		provision.PlaceholderS3AccessKeyID,
	} {
		if strings.Contains(cfgMap, token) {
			t.Errorf("placeholder %s not resolved:\n%s", token, cfgMap)
		}
	}
	for _, want := range []string{
		"postgres://", "redis://", "acme-prov-backend-staging",
		"https://s3.example.com", s3KeyID,
	} {
		if !strings.Contains(cfgMap, want) {
			t.Errorf("value %q not injected:\n%s", want, cfgMap)
		}
	}
}

// dsnHost extracts host[:port] from a postgres DSN.
func dsnHost(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		t.Fatalf("parse DSN %q: %v", dsn, err)
	}
	return u.Host
}
