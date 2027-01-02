package api

import (
	"context"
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
	"github.com/zkingboos/verto/internal/agent"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(b)
}

// domainIDByHost finds a registered base domain id by host.
func domainIDByHost(ctx context.Context, q *store.Queries, host string) (pgtype.UUID, error) {
	d, err := q.GetManagedDomainByHost(ctx, host)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return d.ID, nil
}

// TestOnboardingFlowEndToEnd proves the whole onboarding path through the UI
// forms only — no psql/fixture seeding: create workspace -> app -> environment
// -> agent registration (token shown once) -> deploy token -> POST /api/deploy
// with the UI-generated token -> agent claims and finishes the deploy.
func TestOnboardingFlowEndToEnd(t *testing.T) {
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
		t.Fatalf("start postgres (testcontainers): %v", err)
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

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "onboard-cluster",
		DryRun:      true,
		RecipeRoot:  testRecipeRoot,
		PollHold:    2 * time.Second,
	}
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	cfg.CentralURL = ts.URL

	// 1. prerequisites first — workspaces can only use pre-registered values:
	// register the cluster's agent and the base domains (DNS/Cloudflare →
	// cluster ingress) through the UI. Domains are not bound to a cluster.
	postForm(t, ts.URL, "/clusters/preview", url.Values{"cluster": {"onboard-cluster"}}, "Confirm")
	agentSecret := postForm(t, ts.URL, "/clusters", url.Values{"cluster": {"onboard-cluster"}}, "vt_")
	agentToken := extractSecret(t, agentSecret)
	cfg.AgentToken = agentToken
	checkUIPage(t, ts.URL, "/clusters", "onboard-cluster")
	postForm(t, ts.URL, "/settings/domains", url.Values{
		"host": {"*.ui.example.com"}, "provider": {"cloudflare"},
	}, "")
	checkUIPage(t, ts.URL, "/settings/domains", "*.ui.example.com")

	// the workspace form offers only registered clusters/domains as drop-downs.
	formResp, err := http.Get(ts.URL + "/workspaces/new")
	if err != nil {
		t.Fatalf("GET /workspaces/new: %v", err)
	}
	formBody := readAll(t, formResp)
	form := requirePage(t, formBody, "NewWorkspaceForm")
	if clusters := decodeProp[[]string](t, form, "clusters"); len(clusters) != 1 || clusters[0] != "onboard-cluster" {
		t.Errorf("workspace form clusters = %v, want [onboard-cluster]", clusters)
	}
	if domains := decodeProp[[]string](t, form, "domains"); len(domains) != 1 || domains[0] != "*.ui.example.com" {
		t.Errorf("workspace form domains = %v, want [*.ui.example.com]", domains)
	}

	// a domain is shared across clusters: a second registered cluster can pick
	// the same base domain (the automatic hostname carries the cluster).
	postForm(t, ts.URL, "/clusters", url.Values{"cluster": {"second-cluster"}}, "vt_")
	postForm(t, ts.URL, "/workspaces/preview", url.Values{
		"name": {"acme-second"}, "cluster": {"second-cluster"}, "base_domain": {"*.ui.example.com"},
	}, "ConfirmWorkspace")

	// unregistered domain / unknown cluster are rejected with a hint.
	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	postNegative := func(form url.Values, want string) {
		t.Helper()
		resp, err := noRedirect.Post(ts.URL+"/workspaces/preview", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("POST /workspaces/preview: %v", err)
		}
		defer resp.Body.Close()
		body := readAll(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, want) {
			t.Errorf("workspace preview: status %d body %s, want 400 %q", resp.StatusCode, body, want)
		}
	}
	postNegative(url.Values{
		"name": {"acme-ui"}, "cluster": {"onboard-cluster"}, "base_domain": {"*.other.example.com"},
	}, "not registered")
	postNegative(url.Values{
		"name": {"acme-ui"}, "cluster": {"ghost-cluster"}, "base_domain": {"*.ui.example.com"},
	}, "no registered agent")

	// 2. workspace: form -> preview/confirm -> create (registered values only).
	postForm(t, ts.URL, "/workspaces/preview", url.Values{
		"name": {"acme-ui"}, "cluster": {"onboard-cluster"}, "base_domain": {"*.ui.example.com"},
	}, "ConfirmWorkspace")
	postForm(t, ts.URL, "/workspaces", url.Values{
		"name": {"acme-ui"}, "cluster": {"onboard-cluster"}, "base_domain": {"*.ui.example.com"},
	}, "")
	checkUIPage(t, ts.URL, "/workspaces/acme-ui", "onboard-cluster")

	// domains registry round-trip: register a second domain, switch the
	// workspace's default domain to it, then remove a third entry.
	postForm(t, ts.URL, "/settings/domains", url.Values{
		"host": {"*.alt.example.com"},
	}, "")
	checkUIPage(t, ts.URL, "/settings/domains", "*.alt.example.com")
	// the workspace page lists both registry domains and marks the current one.
	pageResp, err := http.Get(ts.URL + "/workspaces/acme-ui")
	if err != nil {
		t.Fatalf("GET /workspaces/acme-ui: %v", err)
	}
	pageBody := readAll(t, pageResp)
	wsPage := requirePage(t, pageBody, "WorkspacePage")
	type wsView struct {
		Name       string
		Cluster    string
		BaseDomain string
	}
	if ws := decodeProp[wsView](t, wsPage, "ws"); ws.BaseDomain != "*.ui.example.com" || ws.Name != "acme-ui" {
		t.Errorf("workspace view = %+v", ws)
	}
	domainOpts := decodeProp[[]string](t, wsPage, "domainOptions")
	if len(domainOpts) != 2 || domainOpts[0] != "*.ui.example.com" || domainOpts[1] != "*.alt.example.com" {
		t.Errorf("workspace domainOptions = %v, want [*.ui.example.com *.alt.example.com]", domainOpts)
	}
	// switching the default domain rewrites automatic hostnames on next deploys.
	postForm(t, ts.URL, "/workspaces/acme-ui/domain", url.Values{"base_domain": {"*.alt.example.com"}}, "")
	checkUIPage(t, ts.URL, "/workspaces/acme-ui", "*.alt.example.com")
	// switching to an unregistered host is rejected.
	negResp, negErr := noRedirect.Post(ts.URL+"/workspaces/acme-ui/domain", "application/x-www-form-urlencoded", strings.NewReader(url.Values{"base_domain": {"*.ghost.example.com"}}.Encode()))
	if negErr != nil {
		t.Fatalf("POST /workspaces/acme-ui/domain: %v", negErr)
	}
	negBody := readAll(t, negResp)
	if negResp.StatusCode != http.StatusBadRequest || !strings.Contains(negBody, "not registered") {
		t.Errorf("domain switch: status %d body %s, want 400 not registered", negResp.StatusCode, negBody)
	}

	postForm(t, ts.URL, "/settings/domains", url.Values{
		"host": {"*.old.example.com"},
	}, "")
	checkUIPage(t, ts.URL, "/settings/domains", "*.old.example.com")
	oldID, err := domainIDByHost(ctx, q, "*.old.example.com")
	if err != nil {
		t.Fatalf("find registered domain: %v", err)
	}
	postForm(t, ts.URL, "/settings/domains/delete", url.Values{"id": {deploy.UUIDString(oldID)}}, "")
	pageResp, err = http.Get(ts.URL + "/settings/domains")
	if err != nil {
		t.Fatalf("GET /settings/domains: %v", err)
	}
	pageBody = readAll(t, pageResp)
	if strings.Contains(pageBody, "*.old.example.com") {
		t.Error("removed domain still listed in the registry")
	}

	// 2. app
	postForm(t, ts.URL, "/workspaces/acme-ui/apps/preview", url.Values{
		"name": {"backend"}, "repo": {"acme/backend"}, "recipe_path": {"deploy.yaml"},
		"image": {"registry.example.com/acme/backend"},
	}, "ConfirmApp")
	postForm(t, ts.URL, "/workspaces/acme-ui/apps", url.Values{
		"name": {"backend"}, "repo": {"acme/backend"}, "recipe_path": {"deploy.yaml"},
		"image": {"registry.example.com/acme/backend"},
	}, "")
	checkUIPage(t, ts.URL, "/workspaces/acme-ui/apps/backend", "acme/backend")

	// 3. environment (namespace defaults to <workspace>-<name>)
	postForm(t, ts.URL, "/workspaces/acme-ui/apps/backend/environments/preview", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "ConfirmEnvironment")
	postForm(t, ts.URL, "/workspaces/acme-ui/apps/backend/environments", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "")
	checkUIPage(t, ts.URL, "/workspaces/acme-ui/apps/backend", "acme-ui-staging")

	// 4. deploy token scoped to all environments — shown once
	deploySecret := postForm(t, ts.URL, "/workspaces/acme-ui/apps/backend/tokens", url.Values{
		"environment_id": {""},
	}, "vt_")
	deployToken := extractSecret(t, deploySecret)

	// 6. the UI-generated deploy token must work on POST /api/deploy
	deployID := postDeploy(t, ts.URL, deployToken, "staging", "uishao001")

	// start the real agent (dry-run) with the UI-registered token
	agentCtx, cancelAgent := context.WithCancel(ctx)
	defer cancelAgent()
	go func() { _ = agent.New(cfg).Run(agentCtx) }()

	state, events := waitForState(t, ts.URL, deployID, 30*time.Second)
	if state != deploy.StateDone {
		t.Fatalf("deploy did not reach done: state=%q events=%v", state, events)
	}
	if !hasStage(events, deploy.StateDone) {
		t.Errorf("timeline missing stage %q", deploy.StateDone)
	}

	// 7. the token page lists it as active; revoking makes POST fail with 401
	tokensBody := getPage(t, ts.URL+"/workspaces/acme-ui/apps/backend/tokens")
	tokensPage := requirePage(t, tokensBody, "TokensPage")
	type tokenProp struct {
		ID      string
		Revoked bool
	}
	tokens := decodeProp[[]tokenProp](t, tokensPage, "tokens")
	if len(tokens) == 0 || tokens[0].Revoked {
		t.Fatalf("tokens before revoke = %+v, want at least one active", tokens)
	}
	tokenID := extractTokenID(t, ts.URL, q, ctx)
	postForm(t, ts.URL, "/workspaces/acme-ui/apps/backend/tokens/"+tokenID+"/revoke", url.Values{}, "")

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/deploy",
		strings.NewReader(`{"env":"staging","sha":"uishao002"}`))
	req.Header.Set("Authorization", "Bearer "+deployToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST with revoked token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST with revoked token: status %d, expected 401", resp.StatusCode)
	}
	tokensBody = getPage(t, ts.URL+"/workspaces/acme-ui/apps/backend/tokens")
	tokensPage = requirePage(t, tokensBody, "TokensPage")
	tokens = decodeProp[[]tokenProp](t, tokensPage, "tokens")
	if len(tokens) == 0 || !tokens[0].Revoked {
		t.Errorf("tokens after revoke = %+v, want revoked", tokens)
	}
}

// postForm posts an form-urlencoded body and returns the response body,
// asserting the status is 2xx/3xx and (when want != "") that the body
// contains want. Redirects are followed by the http client.
func postForm(t *testing.T, baseURL, path string, form url.Values, want string) string {
	t.Helper()
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // do not follow; we assert on status
		},
	}
	resp, err := client.Post(baseURL+path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		t.Fatalf("POST %s: status %d", path, resp.StatusCode)
	}
	if resp.StatusCode >= 300 && want == "" {
		return "" // create endpoints redirect; nothing to assert on the body
	}
	body := readAll(t, resp)
	if want != "" && !strings.Contains(body, want) {
		t.Fatalf("POST %s: body does not contain %q (status %d)", path, want, resp.StatusCode)
	}
	return body
}

func extractSecret(t *testing.T, page string) string {
	t.Helper()
	secretPage := requirePage(t, page, "SecretPage")
	secret, _ := secretPage.Props["secret"].(string)
	if !strings.HasPrefix(secret, "vt_") {
		t.Fatalf("secret does not look like a token: %q", truncate(secret))
	}
	return secret
}

func extractTokenID(t *testing.T, baseURL string, q *store.Queries, ctx context.Context) string {
	t.Helper()
	// find the active token id straight from the store (the page only shows a hash prefix)
	rows, err := q.ListDeployTokensForApp(ctx, mustAppID(t, ctx, q))
	if err != nil || len(rows) == 0 {
		t.Fatalf("no tokens found for app: %v", err)
	}
	for _, r := range rows {
		if !r.RevokedAt.Valid {
			return deploy.UUIDString(r.ID)
		}
	}
	t.Fatal("no active token found")
	return ""
}

func mustAppID(t *testing.T, ctx context.Context, q *store.Queries) pgtype.UUID {
	t.Helper()
	ws, err := q.GetWorkspaceByName(ctx, "acme-ui")
	if err != nil {
		t.Fatalf("workspace lookup: %v", err)
	}
	app, err := q.GetAppByWorkspaceIDAndName(ctx, store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: "backend",
	})
	if err != nil {
		t.Fatalf("app lookup: %v", err)
	}
	return app.ID
}

func truncate(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}
