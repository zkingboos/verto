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

// Client queries a VictoriaMetrics (or Prometheus-compatible) endpoint.
type Client struct {
	BaseURL string
	http    *http.Client
}

func New(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 10 * time.Second},
	}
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
		return Series{}, fmt.Errorf("victoria metrics: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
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
