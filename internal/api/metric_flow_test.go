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
	envPageBody := getPage(t, ts.URL+envBase)
	envPage := requirePage(t, envPageBody, "EnvironmentPage")
	metricViews := propJSON(t, envPage, "metricViews")
	for _, want := range []string{
		envBase + "/metrics/cpu",
		envBase + "/metrics/memory",
		"CPU cores",
	} {
		if !strings.Contains(metricViews, want) {
			t.Errorf("environment metricViews prop missing %q: %s", want, metricViews)
		}
	}

	type metricRangeProp struct {
		Key    string
		Label  string
		URL    string
		Active bool
	}
	type metricDetailProp struct {
		Title      string
		Unit       string
		PromQL     string
		RangeKey   string
		RangeLabel string
		Ranges     []metricRangeProp
		Points     string
		Min        string
		Max        string
		Latest     string
		Avg        string
		Count      int
		HasData    bool
		NoData     bool
		Error      string
	}

	// Default range (30m) detail page.
	pageBody := getPage(t, ts.URL+envBase+"/metrics/cpu")
	detailPage := requirePage(t, pageBody, "MetricDetailPage")
	detail := decodeProp[metricDetailProp](t, detailPage, "v")
	if detail.Title != "CPU cores" || detail.Min != "100" || detail.Max != "300" ||
		detail.Avg != "200" || detail.Latest != "300" || !detail.HasData || detail.Points == "" {
		t.Errorf("metric detail props = %+v", detail)
	}
	if detail.RangeKey != "30m" || len(detail.Ranges) != 4 {
		t.Errorf("metric ranges = %+v", detail.Ranges)
	}
	for _, rg := range detail.Ranges {
		switch rg.Key {
		case "30m":
			if !rg.Active {
				t.Errorf("default range 30m should be active: %+v", rg)
			}
		case "1h", "6h", "24h":
			if rg.Active {
				t.Errorf("range %s should not be active on default page: %+v", rg.Key, rg)
			}
		default:
			t.Errorf("unexpected range button %+v", rg)
		}
		if rg.Key == "1h" && !strings.Contains(rg.URL, "?range=1h") {
			t.Errorf("1h range URL = %q", rg.URL)
		}
		if rg.Key == "24h" && !strings.Contains(rg.URL, "?range=24h") {
			t.Errorf("24h range URL = %q", rg.URL)
		}
	}
	if !strings.Contains(detail.PromQL, "container_cpu_usage_seconds_total") ||
		!strings.Contains(detail.PromQL, `namespace="acme-metrics-staging"`) {
		t.Errorf("metric PromQL = %q", detail.PromQL)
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
	hourPageBody := getPage(t, ts.URL+envBase+"/metrics/cpu?range=1h")
	hourPage := requirePage(t, hourPageBody, "MetricDetailPage")
	hour := decodeProp[metricDetailProp](t, hourPage, "v")
	if hour.Min != "100" || !hour.HasData || hour.RangeKey != "1h" {
		t.Errorf("1h metric props = %+v", hour)
	}
	for _, rg := range hour.Ranges {
		if rg.Active != (rg.Key == "1h") {
			t.Errorf("1h page range active mismatch: %+v", rg)
		}
	}
	mu.Lock()
	stepHour := lastStep
	mu.Unlock()
	if stepHour != "30" {
		t.Errorf("1h step = %q, want 30", stepHour)
	}

	// Invalid range falls back to 30m; unknown metric key is 404.
	fallbackBody := getPage(t, ts.URL+envBase+"/metrics/memory?range=bogus")
	fallbackPage := requirePage(t, fallbackBody, "MetricDetailPage")
	fallback := decodeProp[metricDetailProp](t, fallbackPage, "v")
	if fallback.Title != "Memory working set" || fallback.Min != "100" || fallback.RangeKey != "30m" {
		t.Errorf("fallback range props = %+v", fallback)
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
