package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

// TestEnvVarsFlowEndToEnd boots Postgres (testcontainers), seeds a workspace,
// app, environment (provisioned against the same Postgres), deploy token and
// agent, then walks the UI: invalid/reserved keys are rejected, a variable and
// a placeholder-referencing variable are saved, the environment page shows
// them with the resolved preview, the deploy job's verto-managed Secret
// carries the variables with placeholders resolved, deleting a variable
// removes it from the page and the next deploy's Secret, and a NEXT_PUBLIC_*
// variable is additionally served as the generated env.js ConfigMap with the
// runtime badge on the page.
func TestEnvVarsFlowEndToEnd(t *testing.T) {
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeRoot, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy", "deployment.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  DB: "+provision.PlaceholderDatabase+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-vars", Cluster: "vars-cluster", BaseDomain: "*.vars.example.com",
	})
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "backend", Repo: "example/backend",
		RecipePath: "deploy.yaml", Image: "registry.example.com/acme/backend",
	})
	if err != nil {
		t.Fatalf("seed app: %v", err)
	}
	env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-vars-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken("vt_vars_test"),
	}); err != nil {
		t.Fatalf("seed deploy token: %v", err)
	}
	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "vars-cluster", AgentTokenHash: deploy.HashToken("vt_vars_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	// provision Postgres only (fresh role + database on the test container).
	prov := provision.NewManager(q, provision.Config{PGAdminDSN: connStr})
	resources, err := prov.Ensure(ctx, env.ID, "acme-vars", "backend", "staging")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if len(resources) != 1 {
		t.Fatalf("resources = %d, want 1 postgres", len(resources))
	}

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "vars-cluster",
		DryRun:      true,
		RecipeRoot:  recipeRoot,
		PollHold:    2 * time.Second,
		PGAdminDSN:  connStr,
	}
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	envPath := "/workspaces/acme-vars/apps/backend/environments/staging"
	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	postForm := func(path string, form url.Values) *http.Response {
		t.Helper()
		req := mustReq(t, http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}

	// 1. invalid and reserved keys are rejected.
	for _, tc := range []struct {
		key  string
		want string
	}{
		{"1BAD", "variable key must match"},
		{"bad-key", "variable key must match"},
		{"DATABASE_URL", "reserved"},
		{"VERTO_SOMETHING", "reserved"},
	} {
		resp := postForm(envPath+"/variables", url.Values{"key": {tc.key}, "value": {"x"}})
		body := readAll(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, tc.want) {
			t.Errorf("var key %q: status %d body %q, want 400 %q", tc.key, resp.StatusCode, body, tc.want)
		}
	}

	// 2. save a plain variable and one referencing a managed placeholder.
	resp := postForm(envPath+"/variables", url.Values{"key": {"LOG_LEVEL"}, "value": {"info"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save LOG_LEVEL: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()
	resp = postForm(envPath+"/variables", url.Values{"key": {"APP_DATABASE"}, "value": {provision.PlaceholderDatabase}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save APP_DATABASE: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()

	// 3. environment page lists variables with the resolved preview.
	page := readAll(t, mustDo(t, http.MethodGet, ts.URL+envPath, nil))
	envPage := requirePage(t, page, "EnvironmentPage")
	type variableProp struct {
		Key      string
		Value    string
		Resolved string
		Runtime  bool
	}
	variables := decodeProp[[]variableProp](t, envPage, "variables")
	byKey := map[string]variableProp{}
	for _, v := range variables {
		byKey[v.Key] = v
	}
	if v, ok := byKey["LOG_LEVEL"]; !ok || v.Value != "info" {
		t.Errorf("LOG_LEVEL variable prop = %+v, ok=%v", v, ok)
	}
	if v, ok := byKey["APP_DATABASE"]; !ok || v.Value != provision.PlaceholderDatabase ||
		!strings.Contains(v.Resolved, "postgres://") {
		t.Errorf("APP_DATABASE variable prop = %+v, ok=%v", v, ok)
	}

	// 4. deploy job Secret carries the variables with placeholders resolved.
	deployAndPoll := func(sha string) deploy.Job {
		t.Helper()
		req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy",
			strings.NewReader(`{"env":"staging","sha":"`+sha+`","image":"registry.example.com/acme/backend","actor":"test"}`))
		req.Header.Set("Authorization", "Bearer vt_vars_test")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST deploy: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST deploy: status %d", resp.StatusCode)
		}
		req = mustReq(t, http.MethodPost, ts.URL+"/api/agent/poll",
			strings.NewReader(`{"cluster":"vars-cluster"}`))
		req.Header.Set("Authorization", "Bearer vt_vars_agent")
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("agent poll: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("agent poll: status %d", resp.StatusCode)
		}
		var job deploy.Job
		if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
			t.Fatalf("decode job: %v", err)
		}
		return job
	}

	job := deployAndPoll("varsha001")
	var secret string
	for _, m := range job.Manifests {
		if m.Name == "verto-managed-secret.yaml" {
			secret = m.Content
		}
	}
	if secret == "" {
		t.Fatalf("job has no verto-managed Secret: %+v", job.Manifests)
	}
	for _, want := range []string{"LOG_LEVEL: info", `APP_DATABASE: postgres://`} {
		if !strings.Contains(secret, want) {
			t.Errorf("secret missing %q:\n%s", want, secret)
		}
	}
	if strings.Contains(secret, provision.PlaceholderDatabase) {
		t.Errorf("placeholder not resolved in variable:\n%s", secret)
	}

	// 5. deleting a variable removes it from the page and next Secret.
	resp = postForm(envPath+"/variables/delete", url.Values{"key": {"LOG_LEVEL"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete LOG_LEVEL: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()
	page = readAll(t, mustDo(t, http.MethodGet, ts.URL+envPath, nil))
	envPage = requirePage(t, page, "EnvironmentPage")
	varKeys := map[string]bool{}
	for _, v := range decodeProp[[]variableProp](t, envPage, "variables") {
		varKeys[v.Key] = true
	}
	if varKeys["LOG_LEVEL"] {
		t.Error("LOG_LEVEL still shown after delete")
	}
	if !varKeys["APP_DATABASE"] {
		t.Error("APP_DATABASE missing after deleting LOG_LEVEL")
	}
	job = deployAndPoll("varsha002")
	for _, m := range job.Manifests {
		if m.Name == "verto-managed-secret.yaml" && strings.Contains(m.Content, "LOG_LEVEL") {
			t.Errorf("deleted variable still in next secret:\n%s", m.Content)
		}
	}

	// 6. missing key delete is a 400.
	resp = postForm(envPath+"/variables/delete", url.Values{"key": {""}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("delete without key: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. NEXT_PUBLIC_* variables are additionally served as a generated
	// env.js ConfigMap (runtime, no rebuild); non-public keys are not.
	resp = postForm(envPath+"/variables", url.Values{"key": {"NEXT_PUBLIC_API_URL"}, "value": {"https://api.acme.example.com"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save NEXT_PUBLIC_API_URL: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()
	page = readAll(t, mustDo(t, http.MethodGet, ts.URL+envPath, nil))
	envPage = requirePage(t, page, "EnvironmentPage")
	foundRuntime := false
	for _, v := range decodeProp[[]variableProp](t, envPage, "variables") {
		if v.Key == "NEXT_PUBLIC_API_URL" && v.Runtime {
			foundRuntime = true
		}
	}
	if !foundRuntime {
		t.Errorf("environment page missing runtime variable: %s", propJSON(t, envPage, "variables"))
	}
	job = deployAndPoll("varsha003")
	var runtimeEnv string
	for _, m := range job.Manifests {
		if m.Name == "verto-runtime-env.yaml" {
			runtimeEnv = m.Content
		}
	}
	if runtimeEnv == "" {
		t.Fatalf("job has no verto-runtime-env ConfigMap: %+v", job.Manifests)
	}
	for _, want := range []string{
		"kind: ConfigMap",
		"name: verto-runtime-env",
		"env.js: |",
		`"NEXT_PUBLIC_API_URL":"https://api.acme.example.com"`,
	} {
		if !strings.Contains(runtimeEnv, want) {
			t.Errorf("runtime env manifest missing %q:\n%s", want, runtimeEnv)
		}
	}
	for _, banned := range []string{"APP_DATABASE", "LOG_LEVEL"} {
		if strings.Contains(runtimeEnv, banned) {
			t.Errorf("runtime env manifest should not contain %q:\n%s", banned, runtimeEnv)
		}
	}
}

func mustDo(t *testing.T, method, rawURL string, body *strings.Reader) *http.Response {
	t.Helper()
	var r *http.Request
	var err error
	if body == nil {
		r, err = http.NewRequest(method, rawURL, nil)
	} else {
		r, err = http.NewRequest(method, rawURL, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("%s %s: %v", method, rawURL, err)
	}
	return resp
}
