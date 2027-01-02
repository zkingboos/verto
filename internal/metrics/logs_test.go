package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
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
