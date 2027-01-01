package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProjectName(t *testing.T) {
	cases := map[string]string{
		ProjectName("Acme", "Backend API", "staging"): "acme-backend-api-staging",
		ProjectName("Company-A", "app", "prod"):       "company-a-app-prod",
		ProjectName("", "", ""):                       "verto",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("ProjectName = %q, want %q", got, want)
		}
	}
	long := ProjectName(strings.Repeat("a", 40), strings.Repeat("b", 40), "staging")
	if len(long) > 63 {
		t.Errorf("ProjectName too long: %d (%q)", len(long), long)
	}
}

func TestGlitchTipEnsureProject(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer gt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme/verto/projects/":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"name":"acme-backend-staging"`) {
				t.Errorf("create body = %s", b)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"42","slug":"acme-backend-staging"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme/acme-backend-staging/keys/":
			_, _ = w.Write([]byte(`[{"id":"k1","dsn":"https://publickey@glitchtip.example.com/42"}]`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "gt-token", "acme", "verto")
	proj, err := gt.EnsureProject(context.Background(), "acme-backend-staging")
	if err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	if proj.ID != "42" || proj.Slug != "acme-backend-staging" || proj.DSN != "https://publickey@glitchtip.example.com/42" {
		t.Errorf("project = %+v", proj)
	}
	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2", calls.Load())
	}
}

func TestGlitchTipEnsureProjectDuplicateAndObjectDSN(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme/verto/projects/":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"name":["project with this name already exists"]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/acme/projects/":
			_, _ = w.Write([]byte(`[{"id":"7","slug":"other"},{"id":"9","slug":"acme-backend-staging","name":"acme-backend-staging"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme/acme-backend-staging/keys/":
			_, _ = w.Write([]byte(`[{"id":"k1","dsn":{"secret":"https://secret@glitchtip.example.com/9","public":"https://pub@glitchtip.example.com/9"}}]`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "gt-token", "acme", "verto")
	proj, err := gt.EnsureProject(context.Background(), "acme-backend-staging")
	if err != nil {
		t.Fatalf("EnsureProject duplicate: %v", err)
	}
	if proj.Slug != "acme-backend-staging" {
		t.Errorf("slug = %q", proj.Slug)
	}
	if proj.DSN != "https://pub@glitchtip.example.com/9" {
		t.Errorf("DSN = %q, want the public DSN", proj.DSN)
	}
}

func TestGlitchTipEnsureProjectNoDSN(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"slug":"app"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	gt := NewGlitchTip(srv.URL, "gt-token", "acme", "verto")
	if _, err := gt.EnsureProject(context.Background(), "app"); err == nil || !strings.Contains(err.Error(), "no DSN") {
		t.Errorf("err = %v, want no DSN", err)
	}
}

func TestGlitchTipNotConfigured(t *testing.T) {
	gt := NewGlitchTip("", "", "", "")
	if gt.Enabled() {
		t.Error("empty glitchtip should be disabled")
	}
	if _, err := gt.EnsureProject(context.Background(), "app"); !errors.Is(err, ErrGlitchTipNotConfigured) {
		t.Errorf("err = %v, want ErrGlitchTipNotConfigured", err)
	}
}

func TestExtractDSNVariants(t *testing.T) {
	parse := func(raw string) []json.RawMessage {
		var keys []json.RawMessage
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			t.Fatalf("unmarshal keys: %v", err)
		}
		return keys
	}
	if got := extractDSN(parse(`[{"dsn":"plain"},{"dsn":{"public":"https://k@host/1"}}]`)); got != "plain" {
		t.Errorf("string dsn = %q", got)
	}
	if got := extractDSN(parse(`[{"dsn":{"secret":"https://s@host/1","public":"https://p@host/1"}}]`)); got != "https://p@host/1" {
		t.Errorf("object dsn = %q", got)
	}
	if got := extractDSN(parse(`[{"dsn":""}]`)); got != "" {
		t.Errorf("empty dsn = %q", got)
	}
}
