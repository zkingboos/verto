// Package metrics queries VictoriaMetrics through its Prometheus-compatible
// HTTP API (/api/v1/query_range) for the environment metrics panel.
package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client queries a Prometheus- or VictoriaMetrics-compatible HTTP endpoint
// (/api/v1/query and /api/v1/query_range).
type Client struct {
	BaseURL    string
	AuthHeader string
	http       *http.Client
}

func noRedirectHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

const maxErrorSnippetBytes = 256

// sanitizeErrorBody strips control characters/newlines and caps upstream error
// snippets to <= 256 bytes so raw multi-megabyte upstream responses are never
// reflected to callers or the UI.
func sanitizeErrorBody(body []byte) string {
	var b strings.Builder
	b.Grow(min(len(body), maxErrorSnippetBytes))
	for _, r := range strings.TrimSpace(string(body)) {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if r < 0x20 || r == 0x7f {
			continue
		}
		if b.Len()+len(string(r)) > maxErrorSnippetBytes {
			return strings.TrimSpace(b.String()) + "…"
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func New(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    noRedirectHTTPClient(),
	}
}

// NewWithAuth builds a PromQL client with an optional Authorization header
// (e.g. "Bearer <token>" or "Basic <base64>").
func NewWithAuth(baseURL, authHeader string) *Client {
	c := New(baseURL)
	c.AuthHeader = strings.TrimSpace(authHeader)
	return c
}

func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" }

// Point is one sample of a time series.
type Point struct {
	Time  float64
	Value float64
}

// Series is a single metric's samples, ordered in time.
type Series struct {
	Metric map[string]string
	Points []Point
}

// Query describes one metric card on the environment panel.
type Query struct {
	Key    string
	Title  string
	Unit   string
	PromQL string // may contain %s for the environment namespace (already quoted)
}

// DefaultQueries returns the built-in per-environment PromQL queries.
func DefaultQueries(namespace string) []Query {
	ns := strconv.Quote(namespace)
	return []Query{
		{
			Key:    "cpu",
			Title:  "CPU cores",
			Unit:   "cores",
			PromQL: fmt.Sprintf(`sum(rate(container_cpu_usage_seconds_total{namespace=%s,container!=""}[5m]))`, ns),
		},
		{
			Key:    "memory",
			Title:  "Memory working set",
			Unit:   "bytes",
			PromQL: fmt.Sprintf(`sum(container_memory_working_set_bytes{namespace=%s,container!=""})`, ns),
		},
		{
			Key:    "http_requests",
			Title:  "HTTP requests/s",
			Unit:   "req/s",
			PromQL: fmt.Sprintf(`sum(rate(http_requests_total{namespace=%s}[5m]))`, ns),
		},
	}
}

type promResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][]any           `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// QueryRange runs an instant range query and returns the first series (empty
// points when there is no data).
func (c *Client) QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) (Series, error) {
	if !c.Enabled() {
		return Series{}, fmt.Errorf("victoria metrics is not configured")
	}
	q := url.Values{}
	q.Set("query", query)
	q.Set("start", strconv.FormatFloat(float64(start.UnixNano())/1e9, 'f', 3, 64))
	q.Set("end", strconv.FormatFloat(float64(end.UnixNano())/1e9, 'f', 3, 64))
	q.Set("step", strconv.FormatFloat(step.Seconds(), 'f', 0, 64))
	u := c.BaseURL + "/api/v1/query_range?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Series{}, err
	}
	if c.AuthHeader != "" {
		req.Header.Set("Authorization", c.AuthHeader)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Series{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return Series{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Series{}, fmt.Errorf("victoria metrics: HTTP %d: %s", resp.StatusCode, sanitizeErrorBody(body))
	}
	var out promResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return Series{}, fmt.Errorf("victoria metrics: decode: %w", err)
	}
	if out.Status != "success" {
		return Series{}, fmt.Errorf("victoria metrics: %s", out.Error)
	}
	if len(out.Data.Result) == 0 {
		return Series{}, nil
	}
	first := out.Data.Result[0]
	s := Series{Metric: first.Metric}
	for _, pair := range first.Values {
		if len(pair) != 2 {
			continue
		}
		ts, ok1 := pair[0].(float64)
		valStr, ok2 := pair[1].(string)
		if !ok1 || !ok2 {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		s.Points = append(s.Points, Point{Time: ts, Value: v})
	}
	return s, nil
}

// Sparkline renders the series as an SVG polyline points string scaled into a
// width x height viewBox, plus the latest formatted value.
func Sparkline(points []Point, width, height float64) (string, string) {
	if len(points) == 0 {
		return "", "—"
	}
	minV, maxV := points[0].Value, points[0].Value
	for _, p := range points {
		if p.Value < minV {
			minV = p.Value
		}
		if p.Value > maxV {
			maxV = p.Value
		}
	}
	span := maxV - minV
	var b strings.Builder
	for i, p := range points {
		x := 0.0
		if len(points) > 1 {
			x = float64(i) / float64(len(points)-1) * width
		}
		y := height / 2
		if span > 0 {
			y = height - (p.Value-minV)/span*height
		}
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
	}
	latest := points[len(points)-1].Value
	return b.String(), FormatValue(latest)
}

// FormatValue formats a metric value compactly.
func FormatValue(v float64) string {
	abs := math.Abs(v)
	switch {
	case abs >= 1e9:
		return fmt.Sprintf("%.1fG", v/1e9)
	case abs >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case abs >= 1e3:
		return fmt.Sprintf("%.1fk", v/1e3)
	case abs >= 10:
		return fmt.Sprintf("%.0f", v)
	case abs >= 1:
		return fmt.Sprintf("%.2f", v)
	case abs == 0:
		return "0"
	default:
		return fmt.Sprintf("%.3f", v)
	}
}

// Range is one selectable time range for the expanded metric chart.
type Range struct {
	Key      string
	Label    string
	Duration time.Duration
	Step     time.Duration
}

// Ranges returns the supported detail chart ranges (short to long).
func Ranges() []Range {
	return []Range{
		{Key: "30m", Label: "30m", Duration: 30 * time.Minute, Step: 15 * time.Second},
		{Key: "1h", Label: "1h", Duration: time.Hour, Step: 30 * time.Second},
		{Key: "6h", Label: "6h", Duration: 6 * time.Hour, Step: 2 * time.Minute},
		{Key: "24h", Label: "24h", Duration: 24 * time.Hour, Step: 5 * time.Minute},
	}
}

// ParseRange resolves a range key ("30m", "1h", "6h", "24h").
func ParseRange(key string) (Range, bool) {
	for _, r := range Ranges() {
		if r.Key == key {
			return r, true
		}
	}
	return Range{}, false
}

// FindQuery looks up a built-in metric query by its key.
func FindQuery(queries []Query, key string) (Query, bool) {
	for _, q := range queries {
		if q.Key == key {
			return q, true
		}
	}
	return Query{}, false
}

// Chart is the rendered expanded chart plus its summary stats.
type Chart struct {
	Points  string
	Min     string
	Max     string
	Latest  string
	Avg     string
	Count   int
	HasData bool
}

// BuildChart renders a series as a large SVG polyline (width x height
// viewBox) with formatted min/max/latest/avg labels.
func BuildChart(points []Point, width, height float64) Chart {
	if len(points) == 0 {
		return Chart{}
	}
	pts, latest := Sparkline(points, width, height)
	minV, maxV, sum := points[0].Value, points[0].Value, 0.0
	for _, p := range points {
		if p.Value < minV {
			minV = p.Value
		}
		if p.Value > maxV {
			maxV = p.Value
		}
		sum += p.Value
	}
	return Chart{
		Points:  pts,
		Min:     FormatValue(minV),
		Max:     FormatValue(maxV),
		Latest:  latest,
		Avg:     FormatValue(sum / float64(len(points))),
		Count:   len(points),
		HasData: true,
	}
}
