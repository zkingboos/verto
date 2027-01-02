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

func TestGlitchTipEnabledOnlyURLAndToken(t *testing.T) {
	gt := NewGlitchTip("https://sentry.acme.example.com", "master-token", "", "")
	if !gt.Enabled() {
		t.Error("expected Enabled() == true when only BaseURL and Token are set")
	}
	if NewGlitchTip("https://sentry.acme.example.com", "", "org", "team").Enabled() {
		t.Error("expected Enabled() == false when Token is empty")
	}
	if NewGlitchTip("", "master-token", "org", "team").Enabled() {
		t.Error("expected Enabled() == false when BaseURL is empty")
	}
}

func TestGlitchTipAutoCreateOrgAndTeam(t *testing.T) {
	var orgCreated, teamCreated, projCreated atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/":
			orgCreated.Add(1)
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"slug":"acme-prod"`) {
				t.Errorf("org body = %s, want slug acme-prod", b)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"slug":"acme-prod"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/acme-prod/teams/":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/acme-prod/teams/":
			teamCreated.Add(1)
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"slug":"verto"`) {
				t.Errorf("team body = %s, want slug verto", b)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"slug":"verto"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme-prod/verto/projects/":
			projCreated.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"101","slug":"acme-prod-api-staging"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme-prod/acme-prod-api-staging/keys/":
			_, _ = w.Write([]byte(`[{"dsn":"https://pk@sentry.acme.example.com/101"}]`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	proj, err := gt.EnsureProjectForWorkspace(context.Background(), "Acme Prod", "acme-prod-api-staging")
	if err != nil {
		t.Fatalf("EnsureProjectForWorkspace: %v", err)
	}
	if orgCreated.Load() != 1 || teamCreated.Load() != 1 || projCreated.Load() != 1 {
		t.Errorf("created counts org=%d team=%d proj=%d, want 1/1/1", orgCreated.Load(), teamCreated.Load(), projCreated.Load())
	}
	if proj.Org != "acme-prod" || proj.Team != "verto" || proj.DSN != "https://pk@sentry.acme.example.com/101" {
		t.Errorf("project = %+v", proj)
	}
}

func TestGlitchTipAutoCreateOrgAndTeamIdempotent(t *testing.T) {
	var orgPost, teamPost atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/":
			_, _ = w.Write([]byte(`[{"slug":"acme"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/":
			orgPost.Add(1)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/acme/teams/":
			_, _ = w.Write([]byte(`[{"slug":"verto"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/acme/teams/":
			teamPost.Add(1)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme/verto/projects/":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"12","slug":"acme-api-prod"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme/acme-api-prod/keys/":
			_, _ = w.Write([]byte(`[{"dsn":"https://pk@sentry.acme.example.com/12"}]`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	proj, err := gt.EnsureProjectForWorkspace(context.Background(), "acme", "acme-api-prod")
	if err != nil {
		t.Fatalf("EnsureProjectForWorkspace idempotent: %v", err)
	}
	if orgPost.Load() != 0 || teamPost.Load() != 0 {
		t.Errorf("expected zero POSTs for existing org/team, got org=%d team=%d", orgPost.Load(), teamPost.Load())
	}
	if proj.DSN != "https://pk@sentry.acme.example.com/12" {
		t.Errorf("DSN = %q", proj.DSN)
	}
}

func TestGlitchTipAutoCreateOrgConflictRace(t *testing.T) {
	var orgListCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/":
			if orgListCalls.Add(1) == 1 {
				_, _ = w.Write([]byte(`[]`))
			} else {
				_, _ = w.Write([]byte(`[{"slug":"acme"}]`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"detail":"already exists"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	slug, err := gt.EnsureOrganization(context.Background(), "acme")
	if err != nil {
		t.Fatalf("EnsureOrganization conflict race: %v", err)
	}
	if slug != "acme" {
		t.Errorf("slug = %q, want acme", slug)
	}
}

func TestGlitchTipOrgCreationDisabledError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/organizations/":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":"Organization creation is disabled"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	_, err := gt.EnsureOrganization(context.Background(), "acme")
	if err == nil {
		t.Fatal("expected error when org creation is disabled")
	}
	if !strings.Contains(err.Error(), "ENABLE_ORGANIZATION_CREATION") {
		t.Errorf("err = %q, want hint about ENABLE_ORGANIZATION_CREATION", err.Error())
	}
}

func TestGlitchTipOptionalOverridesSkipAutoCreate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/custom-org/custom-team/projects/":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"55","slug":"ws-app-prod"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/custom-org/ws-app-prod/keys/":
			_, _ = w.Write([]byte(`[{"dsn":"https://pk@sentry.acme.example.com/55"}]`))
		default:
			t.Errorf("unexpected %s %s (override should skip org/team API calls)", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "custom-org", "custom-team")
	proj, err := gt.EnsureProjectForWorkspace(context.Background(), "ws", "ws-app-prod")
	if err != nil {
		t.Fatalf("EnsureProjectForWorkspace override: %v", err)
	}
	if proj.Org != "custom-org" || proj.Team != "custom-team" {
		t.Errorf("project = %+v", proj)
	}
}

func TestGlitchTipRejectsPathTraversalSlugs(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		t.Errorf("unexpected outbound request %s %s for invalid slug", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	bad := []string{"../admin", "org/sub", `org\sub`, "org?x=1", "org#frag", "org%2fsub", "foo..bar"}
	for _, s := range bad {
		gt := NewGlitchTip(srv.URL, "master-token", s, "verto")
		if _, err := gt.EnsureProjectForWorkspace(context.Background(), "ws", "proj"); err == nil {
			t.Errorf("EnsureProjectForWorkspace with org=%q: expected error", s)
		}
		gtTeam := NewGlitchTip(srv.URL, "master-token", "acme", s)
		if _, err := gtTeam.EnsureProjectForWorkspace(context.Background(), "ws", "proj"); err == nil {
			t.Errorf("EnsureProjectForWorkspace with team=%q: expected error", s)
		}
		gtDel := NewGlitchTip(srv.URL, "master-token", "acme", "verto")
		if err := gtDel.DeleteProject(context.Background(), s); err == nil {
			t.Errorf("DeleteProject with slug=%q: expected error", s)
		}
		if err := gtDel.DeleteProjectIn(context.Background(), s, "proj"); err == nil {
			t.Errorf("DeleteProjectIn with org=%q: expected error", s)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("expected 0 outbound HTTP calls for invalid slugs, got %d", hits.Load())
	}
}

func TestGlitchTipDeleteProjectAutoProvisionMode(t *testing.T) {
	var deleted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/":
			_, _ = w.Write([]byte(`[{"slug":"other-org"},{"slug":"acme-ws"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/other-org/projects/":
			_, _ = w.Write([]byte(`[{"slug":"unrelated"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/organizations/acme-ws/projects/":
			_, _ = w.Write([]byte(`[{"slug":"acme-ws-api-staging"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/0/projects/acme-ws/acme-ws-api-staging/":
			deleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Empty Org simulates auto-provision mode.
	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	if err := gt.DeleteProject(context.Background(), "acme-ws-api-staging"); err != nil {
		t.Fatalf("DeleteProject in auto-provision mode: %v", err)
	}
	if deleted.Load() != 1 {
		t.Errorf("deleted = %d, want 1", deleted.Load())
	}
}

func TestGlitchTipDeleteProjectInExplicitOrg(t *testing.T) {
	var deleted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && r.URL.Path == "/api/0/projects/acme-ws/acme-ws-api-prod/" {
			deleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	gt := NewGlitchTip(srv.URL, "master-token", "", "")
	if err := gt.DeleteProjectIn(context.Background(), "acme-ws", "acme-ws-api-prod"); err != nil {
		t.Fatalf("DeleteProjectIn: %v", err)
	}
	if deleted.Load() != 1 {
		t.Errorf("deleted = %d, want 1", deleted.Load())
	}
}
