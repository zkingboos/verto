package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// TestMetricDetailExpandableChart drives the per-metric expandable chart:
// environment metric cards link to /metrics/{key}, the detail page queries
// VictoriaMetrics with the selected range/step, renders a large SVG chart with
// min/max/latest/avg labels and offers 30m/1h/6h/24h range buttons.
func TestMetricDetailExpandableChart(t *testing.T) {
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

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-metrics", Cluster: "metrics-cluster", BaseDomain: "*.metrics.example.com",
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
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-metrics-staging", Mode: "auto",
	}); err != nil {
		t.Fatalf("seed environment: %v", err)
	}

	var mu sync.Mutex
	var lastQuery, lastStep string
	vm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		lastQuery = r.URL.Query().Get("query")
		lastStep = r.URL.Query().Get("step")
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"namespace":"acme-metrics-staging"},"values":[[1700000000,"100"],[1700000030,"200"],[1700000060,"300"]]}]}}`))
	}))
	t.Cleanup(vm.Close)

	cfg := config.Config{
		Addr: ":0", DatabaseURL: connStr, Cluster: "metrics-cluster", DryRun: true,
		VictoriaMetricsURL: vm.URL,
	}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: t.TempDir()})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	envBase := "/workspaces/acme-metrics/apps/backend/environments/staging"
	envPage := getPage(t, ts.URL+envBase)
	for _, want := range []string{
		envBase + "/metrics/cpu",
		envBase + "/metrics/memory",
		"Expand chart ›",
		"CPU cores",
	} {
		if !strings.Contains(envPage, want) {
			t.Errorf("environment page missing %q", want)
		}
	}

	// Default range (30m) detail page.
	page := getPage(t, ts.URL+envBase+"/metrics/cpu")
	for _, want := range []string{
		"CPU cores",
		"min <b>100</b>", "max <b>300</b>", "avg <b>200</b>", "latest <b>300</b>",
		"<polyline", "min 100", "max 300",
		"30m", "1h", "6h", "24h",
		"?range=1h", "?range=24h",
		"PromQL", "container_cpu_usage_seconds_total",
		"acme-metrics-staging",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("metric detail missing %q:\n%s", want, page)
		}
	}
	mu.Lock()
	step30 := lastStep
	query := lastQuery
	mu.Unlock()
	if step30 != "15" {
		t.Errorf("30m step = %q, want 15", step30)
	}
	if !strings.Contains(query, `namespace="acme-metrics-staging"`) {
		t.Errorf("VM query = %q", query)
	}

	// 1h range uses its own step and marks the 1h button active.
	mu.Lock()
	lastStep = ""
	mu.Unlock()
	hourPage := getPage(t, ts.URL+envBase+"/metrics/cpu?range=1h")
	if !strings.Contains(hourPage, `class="btn sm primary"`) || !strings.Contains(hourPage, "min <b>100</b>") {
		t.Errorf("1h page missing active range or chart data:\n%s", hourPage)
	}
	mu.Lock()
	stepHour := lastStep
	mu.Unlock()
	if stepHour != "30" {
		t.Errorf("1h step = %q, want 30", stepHour)
	}

	// Invalid range falls back to 30m; unknown metric key is 404.
	fallback := getPage(t, ts.URL+envBase+"/metrics/memory?range=bogus")
	if !strings.Contains(fallback, "Memory working set") || !strings.Contains(fallback, `<b>100</b>`) {
		t.Errorf("fallback range page unexpected:\n%s", fallback)
	}
	resp, err := http.Get(ts.URL + envBase + "/metrics/nope")
	if err != nil {
		t.Fatalf("GET unknown metric: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown metric status = %d, want 404", resp.StatusCode)
	}
}
