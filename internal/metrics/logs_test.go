package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQueryInstantPromQLAndAuth(t *testing.T) {
	var gotAuth, gotQuery, gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"namespace":"acme-prod"},"value":[1700000000,"0.42"]}]}}`))
	}))
	defer ts.Close()

	client := NewWithAuth(ts.URL, "Bearer test-metrics-token")
	samples, err := client.QueryInstant(context.Background(), `up{namespace="acme-prod"}`, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("QueryInstant: %v", err)
	}
	if gotPath != "/api/v1/query" {
		t.Fatalf("path = %q, want /api/v1/query", gotPath)
	}
	if gotAuth != "Bearer test-metrics-token" {
		t.Fatalf("Authorization = %q, want Bearer test-metrics-token", gotAuth)
	}
	if gotQuery != `up{namespace="acme-prod"}` {
		t.Fatalf("query = %q", gotQuery)
	}
	if len(samples) != 1 || samples[0].Value != 0.42 || samples[0].Metric["namespace"] != "acme-prod" {
		t.Fatalf("unexpected samples: %+v", samples)
	}
}

func TestLogsClientLokiVictoriaLogsCompat(t *testing.T) {
	var gotAuth, gotPath, gotQuery string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status": "success",
			"data": {
				"resultType": "streams",
				"result": [{
					"stream": {"namespace": "acme-prod", "app": "api"},
					"values": [
						["1700000002000000000", "second log line"],
						["1700000001000000000", "first log line"]
					]
				}]
			}
		}`))
	}))
	defer ts.Close()

	lc := NewLogsClient(ts.URL, "Bearer test-logs-token")
	entries, err := lc.QueryRange(context.Background(), `{namespace="acme-prod"}`, time.Unix(1700000000, 0), time.Unix(1700000010, 0), 50)
	if err != nil {
		t.Fatalf("LogsClient.QueryRange: %v", err)
	}
	if gotPath != "/loki/api/v1/query_range" {
		t.Fatalf("path = %q, want /loki/api/v1/query_range", gotPath)
	}
	if gotAuth != "Bearer test-logs-token" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotQuery != `{namespace="acme-prod"}` {
		t.Fatalf("query = %q", gotQuery)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[0].Line != "first log line" || entries[1].Line != "second log line" {
		t.Fatalf("entries not sorted chronologically: %+v", entries)
	}
}

func TestMonitoringClientsBlockRedirectsAndCapErrors(t *testing.T) {
	redirectFollowed := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectFollowed = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret-metadata", http.StatusFound)
	}))
	defer redirector.Close()

	mc := New(redirector.URL)
	if _, err := mc.QueryRange(context.Background(), "up", time.Now().Add(-time.Minute), time.Now(), 15*time.Second); err == nil {
		t.Fatal("expected QueryRange to fail on redirect")
	}
	if _, err := mc.QueryInstant(context.Background(), "up", time.Now()); err == nil {
		t.Fatal("expected QueryInstant to fail on redirect")
	}
	lc := NewLogsClient(redirector.URL, "")
	if _, err := lc.QueryRange(context.Background(), `{app="api"}`, time.Now().Add(-time.Minute), time.Now(), 10); err == nil {
		t.Fatal("expected LogsClient.QueryRange to fail on redirect")
	}
	if redirectFollowed {
		t.Fatal("monitoring HTTP client followed a redirect; redirects must be blocked")
	}

	// Upstream error body must be sanitized and capped (never reflect multi-KB raw bodies).
	hugeErrServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("line1\nline2\t" + strings.Repeat("X", 4096)))
	}))
	defer hugeErrServer.Close()

	_, err := New(hugeErrServer.URL).QueryInstant(context.Background(), "up", time.Now())
	if err == nil {
		t.Fatal("expected error from 502 server")
	}
	if len(err.Error()) > 320 {
		t.Fatalf("error message too long (%d bytes): %q", len(err.Error()), err.Error())
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("error message contains unsanitized newline: %q", err.Error())
	}

	_, err = NewLogsClient(hugeErrServer.URL, "").QueryRange(context.Background(), `{app="api"}`, time.Now().Add(-time.Minute), time.Now(), 10)
	if err == nil {
		t.Fatal("expected error from 502 logs server")
	}
	if len(err.Error()) > 320 {
		t.Fatalf("logs error message too long (%d bytes): %q", len(err.Error()), err.Error())
	}
}
