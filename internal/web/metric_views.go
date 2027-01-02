package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/metrics"
)

// metricDetail renders the expanded per-metric chart page with a range
// selector (30m/1h/6h/24h), large SVG chart and min/max/avg/latest labels.
func (h *Handler) metricDetail(w http.ResponseWriter, r *http.Request) {
	wsName, appName, envName := chi.URLParam(r, "workspace"), chi.URLParam(r, "app"), chi.URLParam(r, "env")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if !h.requireNamespaceOwnership(w, r, env) {
		return
	}
	queries := metrics.DefaultQueries(env.Namespace)
	q, ok := metrics.FindQuery(queries, chi.URLParam(r, "key"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	rng, ok := metrics.ParseRange(r.URL.Query().Get("range"))
	if !ok {
		rng, _ = metrics.ParseRange("30m")
	}
	envBase := "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName
	metricBase := envBase + "/metrics/" + q.Key
	view := MetricDetailView{
		Workspace: wsName, App: appName, Env: envName,
		Key: q.Key, Title: q.Title, Unit: q.Unit, PromQL: q.PromQL,
		RangeKey: rng.Key, RangeLabel: rng.Label, BackURL: envBase,
		MinY: "210", MaxY: "16",
	}
	for _, rg := range metrics.Ranges() {
		view.Ranges = append(view.Ranges, MetricRangeView{
			Key: rg.Key, Label: rg.Label, URL: metricBase + "?range=" + rg.Key,
			Active: rg.Key == rng.Key,
		})
	}
	mc := h.metricClientForCluster(r.Context(), ws.Cluster)
	if mc == nil || !mc.Enabled() {
		view.Error = "metrics are not configured (set VERTO_VM_URL on the central to query VictoriaMetrics)"
	} else {
		end := time.Now()
		start := end.Add(-rng.Duration)
		series, err := mc.QueryRange(r.Context(), q.PromQL, start, end, rng.Step)
		if err != nil {
			view.Error = "metrics unavailable: " + err.Error()
		} else if len(series.Points) == 0 {
			view.NoData = true
		} else {
			chart := metrics.BuildChart(series.Points, 720, 220)
			view.Points = chart.Points
			view.Min = chart.Min
			view.Max = chart.Max
			view.Latest = chart.Latest
			view.Avg = chart.Avg
			view.Count = chart.Count
			view.HasData = true
		}
	}
	h.renderPage(r, w, "MetricDetailPage", view.Title+" · "+view.Env, "workspaces", false, httpx.Props{"v": view})
}
