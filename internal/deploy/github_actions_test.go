package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchWorkflowRunsSuccessAndSanitization(t *testing.T) {
	var gotBranch, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/api/actions/runs" {
			http.NotFound(w, r)
			return
		}
		gotBranch = r.URL.Query().Get("branch")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"workflow_runs": [
				{
					"id": 101,
					"name": "CI & Deploy",
					"status": "completed",
					"conclusion": "success",
					"head_branch": "staging",
					"head_sha": "1234567890abcdef",
					"html_url": "https://github.com/acme/api/actions/runs/101",
					"created_at": "2026-01-02T12:00:00Z",
					"updated_at": "2026-01-02T12:01:00Z",
					"actor": {"login": "octocat"}
				},
				{
					"id": 102,
					"name": "Bad URL",
					"status": "in_progress",
					"conclusion": "",
					"head_branch": "staging",
					"head_sha": "deadbeef",
					"html_url": "javascript:alert(1)",
					"created_at": "2026-01-02T12:02:00Z",
					"updated_at": "2026-01-02T12:02:00Z",
					"actor": {"login": "bot"}
				}
			]
		}`))
	}))
	defer srv.Close()

	src := NewGitHubSource(srv.URL, StaticTokenSource{TokenValue: "ghs_secret_token_do_not_leak"})
	runs, err := src.ListWorkflowRuns(context.Background(), "acme/api", "refs/heads/staging", 5)
	if err != nil {
		t.Fatalf("ListWorkflowRuns: %v", err)
	}
	if gotBranch != "staging" {
		t.Errorf("branch query = %q, want staging", gotBranch)
	}
	if gotAuth != "Bearer ghs_secret_token_do_not_leak" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if len(runs) != 2 {
		t.Fatalf("len(runs) = %d, want 2", len(runs))
	}
	if runs[0].ShortSHA != "1234567" || runs[0].Actor != "octocat" || runs[0].Conclusion != "success" {
		t.Errorf("unexpected run[0]: %+v", runs[0])
	}
	if runs[1].HTMLURL != "" {
		t.Errorf("expected non-http(s) html_url to be stripped, got %q", runs[1].HTMLURL)
	}
}

func TestFetchWorkflowRunsDoesNotLeakTokenOnError(t *testing.T) {
	const secret = "ghs_super_secret_token_value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"bad credentials for ` + secret + `"}`))
	}))
	defer srv.Close()

	_, err := FetchWorkflowRuns(context.Background(), srv.Client(), srv.URL, secret, "acme/api", "main", 5)
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked secret token: %v", err)
	}
}

func TestFetchWorkflowRunsRejectsTraversalRepos(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to upstream for invalid repo: %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	for _, badRepo := range []string{".", "..", "../evil", "acme/..", "acme/.", "a..b/repo", "acme/api?x=1", "acme/api#frag", "acme/api/extra"} {
		if _, err := FetchWorkflowRuns(context.Background(), srv.Client(), srv.URL, "tok", badRepo, "main", 5); err == nil {
			t.Errorf("FetchWorkflowRuns(%q) expected error, got nil", badRepo)
		}
	}
}
