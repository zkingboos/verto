package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InstantSample is one result from a PromQL instant query (/api/v1/query).
type InstantSample struct {
	Metric map[string]string
	Time   float64
	Value  float64
}

type promInstantResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// QueryInstant runs a Prometheus/VictoriaMetrics instant query (/api/v1/query).
func (c *Client) QueryInstant(ctx context.Context, query string, at time.Time) ([]InstantSample, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("metrics endpoint is not configured")
	}
	q := url.Values{}
	q.Set("query", query)
	if !at.IsZero() {
		q.Set("time", strconv.FormatFloat(float64(at.UnixNano())/1e9, 'f', 3, 64))
	}
	u := c.BaseURL + "/api/v1/query?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if c.AuthHeader != "" {
		req.Header.Set("Authorization", c.AuthHeader)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("metrics query: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out promInstantResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("metrics query: decode: %w", err)
	}
	if out.Status != "success" {
		return nil, fmt.Errorf("metrics query: %s", out.Error)
	}
	samples := make([]InstantSample, 0, len(out.Data.Result))
	for _, item := range out.Data.Result {
		if len(item.Value) != 2 {
			continue
		}
		ts, ok1 := item.Value[0].(float64)
		valStr, ok2 := item.Value[1].(string)
		if !ok1 || !ok2 {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		samples = append(samples, InstantSample{Metric: item.Metric, Time: ts, Value: v})
	}
	return samples, nil
}

// LogsClient queries a Loki- or VictoriaLogs-compatible endpoint via
// /loki/api/v1/query_range.
type LogsClient struct {
	BaseURL    string
	AuthHeader string
	http       *http.Client
}

// NewLogsClient constructs a Loki/VictoriaLogs client.
func NewLogsClient(baseURL, authHeader string) *LogsClient {
	return &LogsClient{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		AuthHeader: strings.TrimSpace(authHeader),
		http:       &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *LogsClient) Enabled() bool { return c != nil && c.BaseURL != "" }

// LogEntry is one log line returned by /loki/api/v1/query_range.
type LogEntry struct {
	Timestamp time.Time         `json:"timestamp"`
	Line      string            `json:"line"`
	Labels    map[string]string `json:"labels"`
}

type lokiRangeResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Stream map[string]string `json:"stream"`
			Values [][]string        `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// QueryRange queries log entries matching a LogQL expression from a Loki or
// VictoriaLogs endpoint.
func (c *LogsClient) QueryRange(ctx context.Context, logQL string, start, end time.Time, limit int) ([]LogEntry, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("logs endpoint is not configured")
	}
	if limit <= 0 {
		limit = 200
	}
	q := url.Values{}
	q.Set("query", logQL)
	q.Set("start", strconv.FormatInt(start.UnixNano(), 10))
	q.Set("end", strconv.FormatInt(end.UnixNano(), 10))
	q.Set("limit", strconv.Itoa(limit))
	u := c.BaseURL + "/loki/api/v1/query_range?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if c.AuthHeader != "" {
		req.Header.Set("Authorization", c.AuthHeader)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("loki logs: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out lokiRangeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("loki logs: decode: %w", err)
	}
	if out.Status != "" && out.Status != "success" {
		return nil, fmt.Errorf("loki logs: %s", out.Error)
	}
	var entries []LogEntry
	for _, stream := range out.Data.Result {
		for _, pair := range stream.Values {
			if len(pair) != 2 {
				continue
			}
			ns, err := strconv.ParseInt(pair[0], 10, 64)
			if err != nil {
				continue
			}
			entries = append(entries, LogEntry{
				Timestamp: time.Unix(0, ns).UTC(),
				Line:      pair[1],
				Labels:    stream.Stream,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp.Before(entries[j].Timestamp)
	})
	return entries, nil
}
