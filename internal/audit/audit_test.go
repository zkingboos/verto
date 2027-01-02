package audit

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/zkingboos/verto/internal/store"
)

type memSink struct{ rows []store.CreateAuditLogParams }

func (m *memSink) CreateAuditLog(_ context.Context, p store.CreateAuditLogParams) error {
	m.rows = append(m.rows, p)
	return nil
}

func newRouter(sink Sink, h http.HandlerFunc) http.Handler {
	r := chi.NewRouter()
	r.Use(Middleware(sink, func(method, pattern string) (string, string) { return method + " " + pattern, "thing" }))
	sub := chi.NewRouter()
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
		sub.MethodFunc(m, "/things/{id}", h)
	}
	r.Mount("/", sub)
	return r
}

func TestRecordsEveryMutationAndIgnoresReads(t *testing.T) {
	sink := &memSink{}
	h := newRouter(sink, func(w http.ResponseWriter, r *http.Request) {
		SetActor(r.Context(), ActorUser, "42", "alice")
		w.WriteHeader(http.StatusTeapot)
	})
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(m, "/things/7?token=abc", nil))
	}
	if len(sink.rows) != 4 {
		t.Fatalf("recorded %d rows, want 4: %+v", len(sink.rows), sink.rows)
	}
	for i, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		r := sink.rows[i]
		if r.Method != m || r.Path != "/things/7" || r.Action != m+" /things/{id}" || r.ResourceID != "7" ||
			r.StatusCode != http.StatusTeapot || r.ActorType != ActorUser || r.ActorID != "42" || r.ActorName != "alice" {
			t.Errorf("row %d = %+v", i, r)
		}
	}
}

func TestMarkedReadIsRecordedAndSkippedMutationIsNot(t *testing.T) {
	sink := &memSink{}
	newRouter(sink, func(_ http.ResponseWriter, r *http.Request) { Mark(r.Context(), "thing.export") }).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/things/7", nil))
	if len(sink.rows) != 1 || sink.rows[0].Action != "thing.export" || sink.rows[0].ActorName != "anonymous" {
		t.Fatalf("marked read: %+v", sink.rows)
	}
	newRouter(sink, func(_ http.ResponseWriter, r *http.Request) { Skip(r.Context()) }).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/things/7", nil))
	if len(sink.rows) != 1 {
		t.Fatalf("skipped request was recorded: %+v", sink.rows)
	}
}

func TestPanicIsRecordedAs500(t *testing.T) {
	sink := &memSink{}
	h := newRouter(sink, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	func() {
		defer func() { _ = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/things/7", nil))
	}()
	if len(sink.rows) != 1 || sink.rows[0].StatusCode != 500 {
		t.Fatalf("rows = %+v", sink.rows)
	}
}

func TestBodyIsSanitizedAndPreserved(t *testing.T) {
	sink := &memSink{}
	var seen string
	h := newRouter(sink, func(_ http.ResponseWriter, r *http.Request) {
		SetActor(r.Context(), ActorUser, "42", "alice")
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
	})
	secrets := []string{"hunter2", "s3cr3t-value", "vt_abcdefgh12345", "gho_abcdefgh12345", "pgpass"}
	form := "key=API_KEY&value=s3cr3t-value&password=hunter2&unknown_new_field=hunter2" +
		"&name=vt_abcdefgh12345&repo=https://x:pgpass@example.com/a&cluster=dev-a"
	json := `{"env":"staging","token":"gho_abcdefgh12345","image":"gho_abcdefgh12345","nested":{"password":"hunter2"}}`
	for ct, body := range map[string]string{"application/x-www-form-urlencoded": form, "application/json; charset=utf-8": json} {
		req := httptest.NewRequest("POST", "/things/7", strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		req.Header.Set("User-Agent", "cli token=hunter2")
		req.Header.Set("Cookie", "verto_session=s3cr3t-value")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if seen != body {
			t.Errorf("%s: handler read %q, want the original body", ct, seen)
		}
		row := sink.rows[len(sink.rows)-1]
		meta := string(row.MetadataJson)
		for _, s := range secrets {
			if strings.Contains(meta+row.Path+row.UserAgent, s) {
				t.Errorf("%s: %q leaked: %s / %s", ct, s, meta, row.UserAgent)
			}
		}
	}
	all := string(sink.rows[0].MetadataJson) + string(sink.rows[1].MetadataJson)
	for _, want := range []string{`"key":"API_KEY"`, `"cluster":"dev-a"`, `"env":"staging"`, `"value":"[redacted]"`} {
		if !strings.Contains(all, want) {
			t.Errorf("metadata lacks %s: %s", want, all)
		}
	}
}

func TestOversizedBodyIsNotInspectedButReachesHandler(t *testing.T) {
	sink := &memSink{}
	n := 0
	h := newRouter(sink, func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		n = len(b)
	})
	body := "name=" + strings.Repeat("a", maxBodyBytes*2)
	req := httptest.NewRequest("POST", "/things/7", strings.NewReader(body))
	req.ContentLength = -1 // chunked
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if n != len(body) || string(sink.rows[0].MetadataJson) != "{}" {
		t.Errorf("read %d of %d bytes, meta %s", n, len(body), sink.rows[0].MetadataJson)
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct{ remote, xff, want string }{
		{"203.0.113.9:1234", "", "203.0.113.9"},
		{"203.0.113.9:1234", "198.51.100.1", "203.0.113.9"}, // direct clients cannot spoof
		{"10.0.0.2:80", "1.1.1.1, 198.51.100.7", "198.51.100.7"},
		{"127.0.0.1:80", "garbage", "127.0.0.1"},
		{"[::1]:80", "", "::1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(r); got != c.want {
			t.Errorf("ClientIP(%s, %q) = %q, want %q", c.remote, c.xff, got, c.want)
		}
	}
}
