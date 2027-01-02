package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/store"
)

func TestBranchBindingOIDCAutoResolveUIDeployAndActions(t *testing.T) {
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

	// Seed workspace, agent, and app.
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme", Cluster: "cluster-branch", BaseDomain: "acme.example.com",
	})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	ver := "v1.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "cluster-branch", AgentTokenHash: deploy.HashToken("vt_agent_branch"), Version: &ver,
	}); err != nil {
		t.Fatalf("upsert agent: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "api", Repo: "acme/api",
		RecipePath: "deploy.yaml", Image: "registry.acme.example.com/acme/api:default",
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}

	// Setup JWKS + OIDC verifier.
	k1 := newRSATestKey(t, "k-branch")
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encodeTestJWKS(k1))
	}))
	defer jwksSrv.Close()

	const expectedAud = "https://verto.acme.example.com"
	cfg := config.Config{
		Addr:         ":0",
		DatabaseURL:  connStr,
		RecipeRoot:   testRecipeRoot,
		PublicURL:    expectedAud,
		OIDCIssuer:   oidc.DefaultIssuer,
		OIDCJWKSURL:  jwksSrv.URL,
		OIDCAudience: expectedAud,
		PollHold:     2 * time.Second,
	}
	svc := deploy.NewService(q)
	srv := NewServer(cfg, svc, q, deploy.FileSource{Root: cfg.RecipeRoot})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 1. Create staging environment with refs/heads/staging (normalized to "staging") and image_template.
	resp, err := noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments", url.Values{
		"name":           {"staging"},
		"mode":           {"auto"},
		"namespace":      {"acme-api-staging"},
		"branch":         {"refs/heads/staging"},
		"image_template": {"registry.acme.example.com/acme/api:{{branch}}-{{short_sha}}"},
	})
	if err != nil {
		t.Fatalf("create staging env: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create staging status = %d, want 303", resp.StatusCode)
	}

	// Creating another environment bound to the same branch (case-insensitive) must fail with 400.
	resp, err = noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments", url.Values{
		"name":      {"qa"},
		"mode":      {"auto"},
		"namespace": {"acme-api-qa"},
		"branch":    {"STAGING"},
	})
	if err != nil {
		t.Fatalf("create duplicate branch env: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate branch status = %d, want 400", resp.StatusCode)
	}

	// Create prod environment unbound, then update its binding via POST /binding.
	resp, err = noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments", url.Values{
		"name":      {"prod"},
		"mode":      {"auto"},
		"namespace": {"acme-api-prod"},
	})
	if err != nil {
		t.Fatalf("create prod env: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create prod status = %d, want 303", resp.StatusCode)
	}

	resp, err = noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments/prod/binding", url.Values{
		"branch":         {"refs/heads/main"},
		"image_template": {"registry.acme.example.com/acme/api:{{sha}}"},
	})
	if err != nil {
		t.Fatalf("update prod binding: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("update prod binding status = %d, want 303", resp.StatusCode)
	}

	// Verify OIDC trust policy for acme/api (all environments).
	if _, err := q.CreateOIDCTrustPolicy(ctx, store.CreateOIDCTrustPolicyParams{
		AppID:         app.ID,
		EnvironmentID: pgtype.UUID{},
		Repository:    "acme/api",
	}); err != nil {
		t.Fatalf("create oidc policy: %v", err)
	}

	postOIDC := func(claims map[string]any, body map[string]string) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/deploy", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+signTestOIDCJWT(t, k1, claims))
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/deploy: %v", err)
		}
		defer r.Body.Close()
		raw, _ := io.ReadAll(r.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return r.StatusCode, out
	}

	now := time.Now().UTC()
	baseClaims := func(ref, sha string) map[string]any {
		return map[string]any{
			"iss":        oidc.DefaultIssuer,
			"aud":        expectedAud,
			"exp":        now.Add(5 * time.Minute).Unix(),
			"nbf":        now.Add(-1 * time.Minute).Unix(),
			"repository": "acme/api",
			"ref":        ref,
			"sha":        sha,
			"actor":      "octocat",
			"run_id":     "555001",
		}
	}

	// 2. Zero-config OIDC deploy: omit app, env, sha, and image -> resolves api/staging + expands image_template!
	st, out := postOIDC(baseClaims("refs/heads/staging", "abcdef1234567890"), map[string]string{})
	if st != http.StatusAccepted {
		t.Fatalf("zero-config OIDC staging deploy: status=%d out=%v", st, out)
	}
	if out["app"] != "api" || out["env"] != "staging" {
		t.Fatalf("expected app=api env=staging, got %v", out)
	}
	depID := out["deploy_id"].(string)
	depUUID, _ := deploy.ParseUUID(depID)
	depRow, err := q.GetDeployDetail(ctx, depUUID)
	if err != nil {
		t.Fatalf("get deploy detail: %v", err)
	}
	wantImg := "registry.acme.example.com/acme/api:staging-abcdef1"
	if depRow.Image != wantImg {
		t.Errorf("expanded image = %q, want %q", depRow.Image, wantImg)
	}
	if depRow.Sha != "abcdef1234567890" {
		t.Errorf("sha from OIDC claims = %q, want abcdef1234567890", depRow.Sha)
	}

	// 3. Explicit override precedence: explicit env="prod" and explicit image override branch binding + template.
	st, out = postOIDC(baseClaims("refs/heads/staging", "1111222233334444"), map[string]string{
		"env":   "prod",
		"image": "registry.acme.example.com/acme/api:custom-override",
	})
	if st != http.StatusAccepted {
		t.Fatalf("explicit override deploy: status=%d out=%v", st, out)
	}
	if out["env"] != "prod" {
		t.Fatalf("explicit env override got %v, want prod", out["env"])
	}
	depUUID2, _ := deploy.ParseUUID(out["deploy_id"].(string))
	depRow2, _ := q.GetDeployDetail(ctx, depUUID2)
	if depRow2.Image != "registry.acme.example.com/acme/api:custom-override" {
		t.Errorf("explicit image override = %q", depRow2.Image)
	}

	// 4. Ambiguous app: add a second app trusting acme/api with a staging branch -> 400 without explicit app, 202 with app="api2".
	app2, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "api2", Repo: "acme/api",
		RecipePath: "deploy.yaml", Image: "registry.acme.example.com/acme/api2",
	})
	if err != nil {
		t.Fatalf("create app2: %v", err)
	}
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app2.ID, Name: "staging", Namespace: "acme-api2-staging", Mode: "auto", Branch: "staging",
	}); err != nil {
		t.Fatalf("create app2 staging: %v", err)
	}
	if _, err := q.CreateOIDCTrustPolicy(ctx, store.CreateOIDCTrustPolicyParams{
		AppID: app2.ID, EnvironmentID: pgtype.UUID{}, Repository: "acme/api",
	}); err != nil {
		t.Fatalf("create app2 oidc policy: %v", err)
	}
	st, _ = postOIDC(baseClaims("refs/heads/staging", "9999000011112222"), map[string]string{})
	if st != http.StatusBadRequest {
		t.Errorf("ambiguous app without explicit app status = %d, want 400", st)
	}
	st, out = postOIDC(baseClaims("refs/heads/staging", "9999000011112222"), map[string]string{"app": "api2"})
	if st != http.StatusAccepted || out["app"] != "api2" {
		t.Errorf("disambiguated app=api2 status=%d out=%v", st, out)
	}

	// 5. UI deploy trigger endpoint: defaults to bound branch ("staging") and redirects to /deploys/<id>.
	resp, err = noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments/staging/deploy", url.Values{})
	if err != nil {
		t.Fatalf("UI deploy trigger: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("UI deploy trigger status = %d, want 303", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/deploys/") {
		t.Fatalf("UI deploy trigger redirect = %q, want /deploys/<id>", loc)
	}
	uiDeployID := strings.TrimPrefix(loc, "/deploys/")
	_, uiEvents := getDeploy(t, ts.URL, uiDeployID)
	if !hasStage(uiEvents, "ui") {
		t.Errorf("UI deploy timeline missing 'ui' event: %+v", uiEvents)
	}
	checkUIPage(t, ts.URL, loc, "staging")

	// 6. GitHub Actions runs endpoint: graceful fallback when GitHub is not connected (FileSource).
	actResp, err := http.Get(ts.URL + "/workspaces/acme/apps/api/environments/staging/actions")
	if err != nil {
		t.Fatalf("GET actions (unconnected): %v", err)
	}
	var actPayload struct {
		Connected bool                 `json:"connected"`
		Branch    string               `json:"branch"`
		Runs      []deploy.WorkflowRun `json:"runs"`
	}
	if err := json.NewDecoder(actResp.Body).Decode(&actPayload); err != nil {
		t.Fatalf("decode actions payload: %v", err)
	}
	actResp.Body.Close()
	if actResp.StatusCode != http.StatusOK || actPayload.Connected || len(actPayload.Runs) != 0 || actPayload.Branch != "staging" {
		t.Fatalf("unexpected unconnected actions payload: status=%d %+v", actResp.StatusCode, actPayload)
	}

	// 7. GitHub Actions runs endpoint with a connected GitHubSource.
	ghAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/api/actions/runs" && r.URL.Query().Get("branch") == "staging" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":77,"name":"Build and Deploy","status":"completed","conclusion":"success","head_branch":"staging","head_sha":"fedcba9876543210","html_url":"https://github.com/acme/api/actions/runs/77","created_at":"2026-01-02T12:00:00Z","actor":{"login":"octocat"}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ghAPI.Close()

	ghSrv := NewServer(cfg, svc, q, deploy.NewGitHubSource(ghAPI.URL, deploy.StaticTokenSource{TokenValue: "ghs_test"}))
	ghTS := httptest.NewServer(ghSrv.Routes())
	defer ghTS.Close()

	ghActResp, err := http.Get(ghTS.URL + "/workspaces/acme/apps/api/environments/staging/actions")
	if err != nil {
		t.Fatalf("GET actions (connected): %v", err)
	}
	var ghActPayload struct {
		Connected bool                 `json:"connected"`
		Runs      []deploy.WorkflowRun `json:"runs"`
	}
	if err := json.NewDecoder(ghActResp.Body).Decode(&ghActPayload); err != nil {
		t.Fatalf("decode connected actions payload: %v", err)
	}
	ghActResp.Body.Close()
	if !ghActPayload.Connected || len(ghActPayload.Runs) != 1 || ghActPayload.Runs[0].Name != "Build and Deploy" {
		t.Fatalf("unexpected connected actions payload: %+v", ghActPayload)
	}

	// 8. Clusters -> Add in-cluster service shortcut pre-selects scope=in_cluster and cluster.
	checkUIPage(t, ts.URL, "/clusters", "cluster-branch")
	checkUIPage(t, ts.URL, "/settings/services?scope=in_cluster&cluster=cluster-branch&add=1", `"initialScope":"in_cluster"`)
	checkUIPage(t, ts.URL, "/settings/services?scope=in_cluster&cluster=cluster-branch&add=1", `"initialCluster":"cluster-branch"`)
}
