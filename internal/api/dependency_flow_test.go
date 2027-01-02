package api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestWorkspaceHealthDependencyMap drives the tenant Health page: the
// dependency map combines explicit recipe depends_on (pwa -> api) with shared
// services inferred from manifest placeholders (api -> PostgreSQL) and
// environment variable values (api -> S3, pwa -> Redis), and the page lists
// deployments and events for the workspace only.
func TestWorkspaceHealthDependencyMap(t *testing.T) {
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

	root := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("pwa/deploy.yaml", "app: pwa\nimage: registry.example.com/acme/pwa\nmanifests: manifests\ndepends_on:\n  - api\n")
	writeFile("pwa/manifests/deployment.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: pwa-cfg\ndata:\n  REDIS_URL: \"%VERTO_REDIS%\"\n")
	writeFile("api/deploy.yaml", "app: api\nimage: registry.example.com/acme/api\nmanifests: manifests\n")
	writeFile("api/manifests/deployment.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: api-cfg\ndata:\n  DATABASE_URL: \"%VERTO_DATABASE%\"\n")

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-deps", Cluster: "deps-cluster", BaseDomain: "*.deps.example.com",
	})
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	pwa, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "pwa", Repo: "example/pwa", RecipePath: "pwa/deploy.yaml", Image: "registry.example.com/acme/pwa",
	})
	if err != nil {
		t.Fatalf("seed pwa app: %v", err)
	}
	apiApp, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "api", Repo: "example/api", RecipePath: "api/deploy.yaml", Image: "registry.example.com/acme/api",
	})
	if err != nil {
		t.Fatalf("seed api app: %v", err)
	}
	pwaEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: pwa.ID, Name: "staging", Namespace: "acme-deps-pwa-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed pwa env: %v", err)
	}
	apiEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: apiApp.ID, Name: "staging", Namespace: "acme-deps-api-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed api env: %v", err)
	}
	if _, err := q.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
		EnvironmentID: apiEnv.ID, Key: "ASSET_BUCKET", Value: "%VERTO_S3_BUCKET%",
	}); err != nil {
		t.Fatalf("seed api var: %v", err)
	}
	actor := "ci"
	runURL := "https://github.com/example/api/actions/runs/1"
	dep, err := q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID: apiApp.ID, EnvironmentID: apiEnv.ID, Sha: "abcdef1234567890", Image: "registry.example.com/acme/api:abcdef",
		RunUrl: &runURL, Actor: &actor,
	})
	if err != nil {
		t.Fatalf("seed deploy: %v", err)
	}
	detail := "rollout started"
	if err := q.AddDeployEvent(ctx, store.AddDeployEventParams{DeployID: dep.ID, Stage: "rollout", Detail: &detail}); err != nil {
		t.Fatalf("seed deploy event: %v", err)
	}
	_ = pwaEnv

	// Another workspace's app must not appear in this tenant's health page.
	otherWs, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "other-ws", Cluster: "other-cluster", BaseDomain: "*.other.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: otherWs.ID, Name: "secret-app", Repo: "example/secret", RecipePath: "secret/deploy.yaml", Image: "registry.example.com/other/secret",
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{Addr: ":0", DatabaseURL: connStr, Cluster: "deps-cluster", DryRun: true}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: root})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	wsPage := getPage(t, ts.URL+"/workspaces/acme-deps")
	wsView := requirePage(t, wsPage, "WorkspacePage")
	if !strings.Contains(propJSON(t, wsView, "ws"), "acme-deps") {
		t.Errorf("workspace page missing acme-deps: %s", propJSON(t, wsView, "ws"))
	}
	healthBody := getPage(t, ts.URL+"/workspaces/acme-deps/health")
	healthPage := requirePage(t, healthBody, "WorkspaceHealthPage")
	health := propJSON(t, healthPage, "view")
	for _, want := range []string{
		"pwa → api",
		"pwa → Redis",
		"api → PostgreSQL",
		"api → S3",
		"abcdef1",
		"rollout",
		"rollout started",
		deploy.UUIDString(dep.ID),
	} {
		if !strings.Contains(health, want) {
			t.Errorf("health view prop missing %q:\n%s", want, health)
		}
	}
	decodeGraph := decodeProp[struct {
		Graph struct {
			HasData bool
			Nodes   []map[string]any
			Edges   []map[string]any
		}
	}](t, healthPage, "view")
	if !decodeGraph.Graph.HasData || len(decodeGraph.Graph.Nodes) == 0 || len(decodeGraph.Graph.Edges) == 0 {
		t.Errorf("health dependency graph empty: %+v", decodeGraph.Graph)
	}
	if strings.Contains(healthBody, "secret-app") || strings.Contains(healthBody, "example/secret") {
		t.Errorf("health page leaked another workspace's app")
	}
}
