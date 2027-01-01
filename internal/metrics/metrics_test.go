package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQueryRangeParsesMatrix(t *testing.T) {
	var gotQuery, gotStart, gotEnd, gotStep string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			t.Errorf("path = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("query")
		gotStart = r.URL.Query().Get("start")
		gotEnd = r.URL.Query().Get("end")
		gotStep = r.URL.Query().Get("step")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"namespace":"acme-staging"},"values":[[1700000000,"1.5"],[1700000030,"2.5"],[1700000060,"NaN"],[1700000090,"4"]]}]}}`))
	}))
	defer srv.Close()

	c := New(srv.URL + "/")
	if !c.Enabled() {
		t.Fatal("client with URL should be enabled")
	}
	end := time.Unix(1700000090, 0)
	series, err := c.QueryRange(context.Background(), `up{namespace="acme-staging"}`, end.Add(-90*time.Second), end, 30*time.Second)
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if gotQuery != `up{namespace="acme-staging"}` {
		t.Errorf("query = %q", gotQuery)
	}
	if gotStart != "1700000000.000" || gotEnd != "1700000090.000" || gotStep != "30" {
		t.Errorf("range params start=%q end=%q step=%q", gotStart, gotEnd, gotStep)
	}
	if series.Metric["namespace"] != "acme-staging" {
		t.Errorf("metric = %v", series.Metric)
	}
	if len(series.Points) != 3 {
		t.Fatalf("points = %+v, want 3 (NaN skipped)", series.Points)
	}
	if series.Points[0].Value != 1.5 || series.Points[2].Value != 4 {
		t.Errorf("points = %+v", series.Points)
	}
}

func TestQueryRangeEmptyAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("query") {
		case "empty":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
		case "error":
			_, _ = w.Write([]byte(`{"status":"error","error":"bad query"}`))
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		default:
			_, _ = w.Write([]byte(`not-json`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL)
	now := time.Now()
	series, err := c.QueryRange(context.Background(), "empty", now, now, time.Minute)
	if err != nil || len(series.Points) != 0 {
		t.Errorf("empty = %+v, %v", series, err)
	}
	if _, err := c.QueryRange(context.Background(), "error", now, now, time.Minute); err == nil || !strings.Contains(err.Error(), "bad query") {
		t.Errorf("status error = %v", err)
	}
	if _, err := c.QueryRange(context.Background(), "http500", now, now, time.Minute); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("http error = %v", err)
	}
	if _, err := c.QueryRange(context.Background(), "garbage", now, now, time.Minute); err == nil {
		t.Error("garbage response accepted")
	}
	if _, err := New("").QueryRange(context.Background(), "x", now, now, time.Minute); err == nil {
		t.Error("disabled client query succeeded")
	}
}

func TestDefaultQueries(t *testing.T) {
	qs := DefaultQueries("acme-staging")
	if len(qs) != 3 {
		t.Fatalf("queries = %d, want 3", len(qs))
	}
	for _, q := range qs {
		if !strings.Contains(q.PromQL, `namespace="acme-staging"`) {
			t.Errorf("query %s does not scope to namespace: %s", q.Key, q.PromQL)
		}
		if q.Title == "" || q.Unit == "" || q.Key == "" {
			t.Errorf("incomplete query: %+v", q)
		}
	}
}

func TestSparkline(t *testing.T) {
	points := []Point{{Time: 0, Value: 0}, {Time: 1, Value: 5}, {Time: 2, Value: 10}}
	pts, latest := Sparkline(points, 240, 60)
	if pts != "0.0,60.0 120.0,30.0 240.0,0.0" {
		t.Errorf("sparkline = %q", pts)
	}
	if latest != "10" {
		t.Errorf("latest = %q, want 10", latest)
	}
	// flat series renders mid-height without division by zero
	pts, _ = Sparkline([]Point{{Value: 2}, {Value: 2}}, 100, 20)
	if pts != "0.0,10.0 100.0,10.0" {
		t.Errorf("flat sparkline = %q", pts)
	}
	if pts, latest := Sparkline(nil, 100, 20); pts != "" || latest != "—" {
		t.Errorf("empty sparkline = %q %q", pts, latest)
	}
}

func TestFormatValue(t *testing.T) {
	cases := map[float64]string{
		0:          "0",
		0.25:       "0.250",
		2.5:        "2.50",
		42:         "42",
		1500:       "1.5k",
		2500000:    "2.5M",
		3000000000: "3.0G",
	}
	for in, want := range cases {
		if got := FormatValue(in); got != want {
			t.Errorf("FormatValue(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestRangesAndFindQuery(t *testing.T) {
	ranges := Ranges()
	if len(ranges) != 4 {
		t.Fatalf("ranges = %d, want 4", len(ranges))
	}
	r, ok := ParseRange("1h")
	if !ok || r.Duration != time.Hour || r.Step != 30*time.Second {
		t.Errorf("ParseRange(1h) = %+v, %v", r, ok)
	}
	if _, ok := ParseRange("bogus"); ok {
		t.Error("ParseRange accepted bogus range")
	}
	q, ok := FindQuery(DefaultQueries("acme-staging"), "memory")
	if !ok || q.Title != "Memory working set" {
		t.Errorf("FindQuery(memory) = %+v, %v", q, ok)
	}
	if _, ok := FindQuery(DefaultQueries("acme-staging"), "nope"); ok {
		t.Error("FindQuery accepted unknown key")
	}
}

func TestBuildChart(t *testing.T) {
	ch := BuildChart([]Point{{Time: 0, Value: 100}, {Time: 1, Value: 200}, {Time: 2, Value: 300}}, 720, 220)
	if !ch.HasData || ch.Count != 3 {
		t.Fatalf("chart = %+v", ch)
	}
	if ch.Min != "100" || ch.Max != "300" || ch.Latest != "300" || ch.Avg != "200" {
		t.Errorf("stats min=%q max=%q latest=%q avg=%q", ch.Min, ch.Max, ch.Latest, ch.Avg)
	}
	if ch.Points == "" || ch.Points != "0.0,220.0 360.0,110.0 720.0,0.0" {
		t.Errorf("points = %q", ch.Points)
	}
	if empty := BuildChart(nil, 720, 220); empty.HasData {
		t.Errorf("empty chart = %+v", empty)
	}
}
