// Package action tests the composite action entrypoint
// (scripts/action-deploy.sh) against fake central servers, so the
// uses: zkingboos/verto GitHub Action is covered by CI like any other code.
package action

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const scriptPath = "../../scripts/action-deploy.sh"

// runScript executes the entrypoint with env-based inputs and returns its
// exit code, combined output and the captured GITHUB_OUTPUT file.
func runScript(t *testing.T, env map[string]string) (int, string, string) {
	t.Helper()
	outputs := filepath.Join(t.TempDir(), "github_output")
	f, err := os.Create(outputs)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	cmd := exec.Command("bash", scriptPath)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GITHUB_OUTPUT=" + outputs}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, _ := cmd.CombinedOutput()
	data, _ := os.ReadFile(outputs)
	return cmd.ProcessState.ExitCode(), string(out), string(data)
}

func baseEnv(srvURL string) map[string]string {
	return map[string]string{
		"VERTO_CENTRAL":      srvURL,
		"VERTO_TOKEN":        "vt_action",
		"VERTO_ENVIRONMENT":  "staging",
		"VERTO_IMAGE":        "registry.example.com/acme/backend:abc123",
		"VERTO_SHA":          "abc123",
		"VERTO_ACTOR":        "ci",
		"VERTO_POLL_SECONDS": "1",
	}
}

func TestActionDeployWaitsUntilDone(t *testing.T) {
	var posted, polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/deploy" {
			if r.Header.Get("Authorization") != "Bearer vt_action" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			posted.Add(1)
			_, _ = w.Write([]byte(`{"app":"backend","deploy_id":"dep-1","env":"staging","state":"pending"}`))
			return
		}
		if r.URL.Path == "/api/deploy/dep-1" {
			state := "done"
			if polls.Add(1) == 1 {
				state = "running"
			}
			_, _ = w.Write([]byte(`{"deploy_id":"dep-1","state":"` + state + `"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	code, out, outputs := runScript(t, baseEnv(srv.URL))
	if code != 0 {
		t.Fatalf("exit %d, out: %s", code, out)
	}
	if got := posted.Load(); got != 1 {
		t.Errorf("POST /api/deploy called %d times, want 1", got)
	}
	if got := polls.Load(); got < 2 {
		t.Errorf("GET /api/deploy/dep-1 polled %d times, want at least 2", got)
	}
	for _, want := range []string{"deploy-id=dep-1", "state=done", "url=" + srv.URL + "/deploys/dep-1"} {
		if !strings.Contains(outputs, want) {
			t.Errorf("outputs missing %q:\n%s", want, outputs)
		}
	}
}

func TestActionDeployNoImageAndEnvironmentURL(t *testing.T) {
	var gotImage atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/deploy" {
			var body struct {
				Image string `json:"image"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotImage.Store(body.Image)
			_, _ = w.Write([]byte(`{"deploy_id":"dep-5","env":"staging","state":"pending","environment_url":"http://backend-staging.acme.example.com"}`))
			return
		}
		_, _ = w.Write([]byte(`{"deploy_id":"dep-5","state":"done"}`))
	}))
	defer srv.Close()

	env := baseEnv(srv.URL)
	env["VERTO_IMAGE"] = "" // manifests' own image wins
	code, out, outputs := runScript(t, env)
	if code != 0 {
		t.Fatalf("exit %d, out: %s", code, out)
	}
	if gotImage.Load().(string) != "" {
		t.Errorf("image should be omitted/empty when the input is empty, got %q", gotImage.Load())
	}
	for _, want := range []string{"environment-url=http://backend-staging.acme.example.com", "state=done"} {
		if !strings.Contains(outputs, want) {
			t.Errorf("outputs missing %q:\n%s", want, outputs)
		}
	}
}

func TestActionDeployFailedState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/deploy" {
			_, _ = w.Write([]byte(`{"deploy_id":"dep-2","state":"pending"}`))
			return
		}
		_, _ = w.Write([]byte(`{"deploy_id":"dep-2","state":"failed"}`))
	}))
	defer srv.Close()

	code, out, outputs := runScript(t, baseEnv(srv.URL))
	if code == 0 {
		t.Fatalf("failed deploy must exit non-zero, out: %s", out)
	}
	if !strings.Contains(out, "reached state failed") {
		t.Errorf("output missing failure reason: %s", out)
	}
	if !strings.Contains(outputs, "state=failed") {
		t.Errorf("outputs missing state=failed:\n%s", outputs)
	}
}

func TestActionDeployNoWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/deploy" {
			_, _ = w.Write([]byte(`{"deploy_id":"dep-3","state":"pending"}`))
			return
		}
		t.Error("status endpoint should not be polled when wait=false")
	}))
	defer srv.Close()

	env := baseEnv(srv.URL)
	env["VERTO_WAIT"] = "false"
	code, out, outputs := runScript(t, env)
	if code != 0 {
		t.Fatalf("exit %d, out: %s", code, out)
	}
	if !strings.Contains(outputs, "deploy-id=dep-3") || !strings.Contains(outputs, "state=pending") {
		t.Errorf("outputs wrong:\n%s", outputs)
	}
}

func TestActionDeployTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/deploy" {
			_, _ = w.Write([]byte(`{"deploy_id":"dep-4","state":"pending"}`))
			return
		}
		_, _ = w.Write([]byte(`{"deploy_id":"dep-4","state":"running"}`))
	}))
	defer srv.Close()

	env := baseEnv(srv.URL)
	env["VERTO_TIMEOUT_SECONDS"] = "2"
	code, out, _ := runScript(t, env)
	if code == 0 {
		t.Fatalf("timeout must exit non-zero, out: %s", out)
	}
	if !strings.Contains(out, "timed out") {
		t.Errorf("output missing timeout reason: %s", out)
	}
}

func TestActionDeployBadToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	code, out, _ := runScript(t, baseEnv(srv.URL))
	if code == 0 {
		t.Fatalf("bad token must exit non-zero, out: %s", out)
	}
	if !strings.Contains(out, "POST") {
		t.Errorf("output missing POST failure hint: %s", out)
	}
}
