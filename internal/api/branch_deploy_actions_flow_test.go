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

	// 9. Negative security checks:
	// 9a. Branch auto-resolve OIDC policy enforcement: unauthorized repo -> 403.
	badRepoClaims := baseClaims("refs/heads/staging", "abcdef1234567890")
	badRepoClaims["repository"] = "evil/api"
	if st, _ := postOIDC(badRepoClaims, map[string]string{}); st != http.StatusForbidden {
		t.Errorf("unauthorized repo with omitted env status = %d, want 403", st)
	}

	// 9b. Non-branch refs (tags / PR refs) with omitted env -> 400.
	if st, _ := postOIDC(baseClaims("refs/tags/v1.0.0", "abcdef1234567890"), map[string]string{"app": "api"}); st != http.StatusBadRequest {
		t.Errorf("tag ref with omitted env status = %d, want 400", st)
	}
	if st, _ := postOIDC(baseClaims("refs/pull/42/merge", "abcdef1234567890"), map[string]string{"app": "api"}); st != http.StatusBadRequest {
		t.Errorf("PR ref with omitted env status = %d, want 400", st)
	}

	// 9c. Slash branch ("feature/auth") OIDC auto-resolve sanitizes {{branch}} to valid OCI tag "feature-auth".
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID:         app.ID,
		Name:          "preview",
		Namespace:     "acme-api-preview",
		Mode:          "auto",
		Branch:        "feature/auth",
		ImageTemplate: "registry.acme.example.com/acme/api:{{branch}}-{{short_sha}}",
	}); err != nil {
		t.Fatalf("create preview env: %v", err)
	}
	st, out = postOIDC(baseClaims("refs/heads/feature/auth", "deadbeef12345678"), map[string]string{"app": "api"})
	if st != http.StatusAccepted || out["env"] != "preview" {
		t.Fatalf("slash branch OIDC deploy status=%d out=%v", st, out)
	}
	prevUUID, _ := deploy.ParseUUID(out["deploy_id"].(string))
	prevRow, err := q.GetDeployDetail(ctx, prevUUID)
	if err != nil {
		t.Fatalf("get preview deploy: %v", err)
	}
	if prevRow.Image != "registry.acme.example.com/acme/api:feature-auth-deadbee" {
		t.Errorf("slash branch sanitized image = %q, want registry.acme.example.com/acme/api:feature-auth-deadbee", prevRow.Image)
	}

	// 9d. OIDC policy ref_pattern and actor enforcement on branch auto-resolve.
	app3, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "restricted", Repo: "acme/restricted",
		RecipePath: "deploy.yaml", Image: "registry.acme.example.com/acme/restricted",
	})
	if err != nil {
		t.Fatalf("create restricted app: %v", err)
	}
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app3.ID, Name: "staging", Namespace: "acme-restricted-staging", Mode: "auto", Branch: "staging",
	}); err != nil {
		t.Fatalf("create restricted env: %v", err)
	}
	if _, err := q.CreateOIDCTrustPolicy(ctx, store.CreateOIDCTrustPolicyParams{
		AppID: app3.ID, Repository: "acme/restricted", RefPattern: "refs/heads/staging", Actor: "release-bot",
	}); err != nil {
		t.Fatalf("create restricted oidc policy: %v", err)
	}
	restrictedClaims := baseClaims("refs/heads/staging", "abcdef1234567890")
	restrictedClaims["repository"] = "acme/restricted"
	restrictedClaims["actor"] = "mallory"
	if st, _ := postOIDC(restrictedClaims, map[string]string{}); st != http.StatusForbidden {
		t.Errorf("actor mismatch on branch auto-resolve status = %d, want 403", st)
	}

	// 9e. Invalid ref and invalid image rejected on UI deploy and /api/deploy with 400.
	for _, badRef := range []string{"../etc/passwd", "main;id", "bad ref", "main\nid"} {
		r, err := noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments/staging/deploy", url.Values{"ref": {badRef}})
		if err != nil {
			t.Fatalf("post bad ref %q: %v", badRef, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("UI deploy bad ref %q status = %d, want 400", badRef, r.StatusCode)
		}
	}
	for _, badImg := range []string{"registry.acme.example.com/acme/api:tag;id", "registry.acme.example.com/../evil:v1", "bad image"} {
		r, err := noRedirect.PostForm(ts.URL+"/workspaces/acme/apps/api/environments/staging/deploy", url.Values{
			"ref":   {"staging"},
			"image": {badImg},
		})
		if err != nil {
			t.Fatalf("post bad image %q: %v", badImg, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("UI deploy bad image %q status = %d, want 400", badImg, r.StatusCode)
		}
	}

	// 9f. Recipe load failure on UI deploy returns 502 with sanitized error (no internal path leak).
	badRecipeCfg := cfg
	badRecipeCfg.RecipeRoot = "/nonexistent-secret-internal-path-xyz"
	badRecipeSrv := NewServer(badRecipeCfg, svc, q, deploy.FileSource{Root: badRecipeCfg.RecipeRoot})
	badRecipeTS := httptest.NewServer(badRecipeSrv.Routes())
	defer badRecipeTS.Close()

	r, err := noRedirect.PostForm(badRecipeTS.URL+"/workspaces/acme/apps/api/environments/staging/deploy", url.Values{"ref": {"staging"}})
	if err != nil {
		t.Fatalf("UI deploy missing recipe: %v", err)
	}
	errBodyBytes, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusBadGateway {
		t.Errorf("UI deploy missing recipe status = %d, want 502", r.StatusCode)
	}
	if strings.Contains(string(errBodyBytes), "nonexistent-secret-internal-path-xyz") {
		t.Errorf("502 response leaked internal filesystem path: %s", string(errBodyBytes))
	}

	// 9g. Auth-gated UI deploy and actions endpoints reject unauthenticated requests when GitHub OAuth is enabled.
	authCfg := cfg
	authCfg.GitHubOAuthClientID = "test-client-id"
	authCfg.GitHubOAuthClientSecret = "test-client-secret"
	authCfg.AuthSecret = "0123456789abcdef0123456789abcdef"
	authSrv := NewServer(authCfg, svc, q, deploy.FileSource{Root: authCfg.RecipeRoot})
	authTS := httptest.NewServer(authSrv.Routes())
	defer authTS.Close()

	unauthDeploy, err := noRedirect.PostForm(authTS.URL+"/workspaces/acme/apps/api/environments/staging/deploy", url.Values{"ref": {"staging"}})
	if err != nil {
		t.Fatalf("unauth UI deploy: %v", err)
	}
	unauthDeploy.Body.Close()
	if unauthDeploy.StatusCode != http.StatusSeeOther || !strings.HasPrefix(unauthDeploy.Header.Get("Location"), "/login") {
		t.Errorf("unauth UI deploy = (%d, %q), want 303 -> /login", unauthDeploy.StatusCode, unauthDeploy.Header.Get("Location"))
	}

	unauthActions, err := noRedirect.Get(authTS.URL + "/workspaces/acme/apps/api/environments/staging/actions")
	if err != nil {
		t.Fatalf("unauth actions: %v", err)
	}
	unauthActions.Body.Close()
	if unauthActions.StatusCode != http.StatusSeeOther || !strings.HasPrefix(unauthActions.Header.Get("Location"), "/login") {
		t.Errorf("unauth actions = (%d, %q), want 303 -> /login", unauthActions.StatusCode, unauthActions.Header.Get("Location"))
	}
}
