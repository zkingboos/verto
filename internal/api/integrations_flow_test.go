package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

// fakeCloudflareAccess implements the subset of the Cloudflare Access API v4
// used by the integrations package.
type fakeCloudflareAccess struct {
	mu         sync.Mutex
	apps       map[string]bool
	policies   map[string]bool
	next       int
	appBody    map[string]any
	policyBody map[string]any
	created    int
	updated    int
	deleted    int
}

func newFakeCloudflareAccess() *fakeCloudflareAccess {
	return &fakeCloudflareAccess{apps: map[string]bool{}, policies: map[string]bool{}}
}

func (f *fakeCloudflareAccess) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer cf-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	write := func(result any) {
		b, _ := json.Marshal(map[string]any{"success": true, "errors": []any{}, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	path := strings.TrimPrefix(r.URL.Path, "/accounts/acct-1/access")
	switch {
	case path == "/apps" && r.Method == http.MethodPost:
		f.next++
		id := "app-" + string(rune('0'+f.next))
		f.created++
		f.appBody = body
		f.apps[id] = true
		write(map[string]any{"id": id, "aud": "aud-" + id})
	case path == "/apps" && r.Method == http.MethodGet:
		write([]any{})
	case strings.HasPrefix(path, "/apps/") && strings.Contains(path, "/policies"):
		parts := strings.Split(strings.TrimPrefix(path, "/apps/"), "/")
		appID := parts[0]
		if !f.apps[appID] {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1,"message":"app not found"}]}`))
			return
		}
		f.policyBody = body
		if len(parts) == 2 && parts[1] == "policies" && r.Method == http.MethodPost {
			f.next++
			pid := "pol-" + string(rune('0'+f.next))
			f.created++
			f.policies[pid] = true
			write(map[string]any{"id": pid})
			return
		}
		if len(parts) == 3 && r.Method == http.MethodPut {
			pid := parts[2]
			if !f.policies[pid] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.updated++
			write(map[string]any{"id": pid})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case strings.HasPrefix(path, "/apps/"):
		appID := strings.TrimPrefix(path, "/apps/")
		if !f.apps[appID] {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1,"message":"not found"}]}`))
			return
		}
		switch r.Method {
		case http.MethodPut:
			f.updated++
			f.appBody = body
			write(map[string]any{"id": appID, "aud": "aud-" + appID})
		case http.MethodDelete:
			delete(f.apps, appID)
			f.deleted++
			write(map[string]any{"id": appID})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestIntegrationFlowEndToEnd boots Postgres (testcontainers) plus fake
// Cloudflare Access, GlitchTip and VictoriaMetrics servers, then walks the UI:
// environment creation provisions the GlitchTip project, the environment page
// shows DSN + metrics + public access, the access form/preview/confirm flow
// updates Cloudflare Access and the stored policy, and the deploy job carries
// the SENTRY_DSN secret and resolved %VERTO_SENTRY_DSN% placeholder.
func TestIntegrationFlowEndToEnd(t *testing.T) {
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

	// recipe with the Sentry DSN placeholder.
	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeRoot, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy", "deployment.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  SENTRY_DSN: "+provision.PlaceholderSentryDSN+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// fakes
	cf := newFakeCloudflareAccess()
	cfSrv := httptest.NewServer(cf)
	t.Cleanup(cfSrv.Close)

	const dsn = "https://publickey@glitchtip.example.com/99"
	var gtCreated, gtKeys atomic.Int32
	gtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gt-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/0/teams/acme/verto/projects/":
			gtCreated.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"99","slug":"acme-int-backend-staging"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/0/projects/acme/acme-int-backend-staging/keys/":
			gtKeys.Add(1)
			_, _ = w.Write([]byte(`[{"id":"k1","dsn":"` + dsn + `"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gtSrv.Close)

	vmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"namespace":"acme-int-staging"},"values":[[1700000000,"1"],[1700000030,"2"]]}]}}`))
	}))
	t.Cleanup(vmSrv.Close)

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "int-cluster",
		DryRun:      true,
		RecipeRoot:  recipeRoot,
		PollHold:    2 * time.Second,

		CloudflareAccountID: "acct-1",
		CloudflareAPIToken:  "cf-token",
		CloudflareAPIURL:    cfSrv.URL,
		CloudflareIDPGitHub: "idp-gh",
		CloudflareIDPGoogle: "idp-google",

		GlitchTipURL:   gtSrv.URL,
		GlitchTipToken: "gt-token",
		GlitchTipOrg:   "acme",
		GlitchTipTeam:  "verto",

		VictoriaMetricsURL: vmSrv.URL,
	}

	// seed workspace/app/token through the store (fixture in this test).
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-int", Cluster: "int-cluster", BaseDomain: "*.int.example.com",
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
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken("vt_int_deploy"),
	}); err != nil {
		t.Fatalf("seed deploy token: %v", err)
	}

	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// create the environment through the UI form (preview + confirm) so the
	// GlitchTip project is provisioned on creation.
	postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments/preview", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "ConfirmEnvironment")
	postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "")
	if gtCreated.Load() != 1 || gtKeys.Load() != 1 {
		t.Fatalf("glitchtip provisioning calls created=%d keys=%d, want 1/1", gtCreated.Load(), gtKeys.Load())
	}

	// environment page: access (public), integrations (DSN) and metrics.
	page := getPage(t, ts.URL+"/workspaces/acme-int/apps/backend/environments/staging")
	envPage := requirePage(t, page, "EnvironmentPage")
	if got := propJSON(t, envPage, "access"); !strings.Contains(got, "backend-staging-int-cluster.int.example.com") ||
		!strings.Contains(got, `"Provider":"public"`) {
		t.Errorf("environment access prop = %s", got)
	}
	if got := propJSON(t, envPage, "integrations"); !strings.Contains(got, dsn) ||
		!strings.Contains(got, "acme-int-backend-staging") || !strings.Contains(got, `"Kind":"glitchtip"`) {
		t.Errorf("environment integrations prop = %s", got)
	}
	if got := propJSON(t, envPage, "metricViews"); !strings.Contains(got, "CPU cores") ||
		!strings.Contains(got, "2.00") || !strings.Contains(got, `"HasData":true`) {
		t.Errorf("environment metricViews prop = %s", got)
	}
	if got := propJSON(t, envPage, "secrets"); !strings.Contains(got, "SENTRY_DSN") {
		t.Errorf("environment secrets prop missing SENTRY_DSN: %s", got)
	}

	// access form renders current state.
	formPageBody := getPage(t, ts.URL+"/workspaces/acme-int/apps/backend/environments/staging/access")
	formPage := requirePage(t, formPageBody, "AccessForm")
	if got := propJSON(t, formPage, "cur"); !strings.Contains(got, "backend-staging-int-cluster.int.example.com") ||
		!strings.Contains(got, `"Provider":"public"`) {
		t.Errorf("access form cur prop = %s", got)
	}

	// access preview requires provider-specific fields: non-public without
	// emails is rejected before the preview page.
	resp, err := http.PostForm(ts.URL+"/workspaces/acme-int/apps/backend/environments/staging/access/preview",
		url.Values{"provider": {"otp"}, "allowed_emails": {""}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("otp without emails status = %d, want 400", resp.StatusCode)
	}
	// invalid provider rejected.
	resp, err = http.PostForm(ts.URL+"/workspaces/acme-int/apps/backend/environments/staging/access/preview",
		url.Values{"provider": {"saml"}, "allowed_emails": {"alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid provider status = %d, want 400", resp.StatusCode)
	}

	// preview -> confirm page shows canonical allow list and hostname.
	previewPage := postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments/staging/access/preview", url.Values{
		"provider": {"github"}, "allowed_emails": {" Alice@Example.com , @Example.org "},
	}, "ConfirmAccess")
	confirmAccess := parseInertiaPage(t, previewPage)
	if confirmAccess.Props["allowedEmails"] != "alice@example.com, @example.org" ||
		confirmAccess.Props["provider"] != "github" ||
		confirmAccess.Props["hostname"] != "backend-staging-int-cluster.int.example.com" {
		t.Errorf("confirm access props = %+v", confirmAccess.Props)
	}

	// apply -> Cloudflare app/policy created with GitHub IdP, row persisted.
	postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments/staging/access", url.Values{
		"provider": {"github"}, "allowed_emails": {"alice@example.com, @example.org"},
	}, "")
	cf.mu.Lock()
	appBody := cf.appBody
	policyBody := cf.policyBody
	created := cf.created
	cf.mu.Unlock()
	idps, _ := appBody["allowed_idps"].([]any)
	if len(idps) != 1 || idps[0] != "idp-gh" {
		t.Errorf("cloudflare allowed_idps = %v, want [idp-gh]", appBody["allowed_idps"])
	}
	includes, _ := policyBody["include"].([]any)
	if len(includes) != 2 {
		t.Errorf("policy include = %v, want 2 rules", policyBody["include"])
	}
	if created != 2 {
		t.Errorf("cloudflare created = %d, want 2", created)
	}

	env, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: app.ID, Name: "staging"})
	if err != nil {
		t.Fatalf("environment lookup: %v", err)
	}
	pol, err := q.GetAccessPolicyForEnvironment(ctx, env.ID)
	if err != nil {
		t.Fatalf("access policy lookup: %v", err)
	}
	if pol.Provider != "github" || pol.AllowedEmails != "alice@example.com, @example.org" || pol.AppID == "" || pol.Aud == "" || pol.PolicyID == "" {
		t.Errorf("stored access policy = %+v", pol)
	}

	// environment page reflects the stored policy.
	page = getPage(t, ts.URL+"/workspaces/acme-int/apps/backend/environments/staging")
	envPage = requirePage(t, page, "EnvironmentPage")
	accessJSON := propJSON(t, envPage, "access")
	for _, want := range []string{"github", "alice@example.com, @example.org", pol.AppID} {
		if !strings.Contains(accessJSON, want) {
			t.Errorf("environment access prop after update missing %q: %s", want, accessJSON)
		}
	}

	// update existing policy in place (OTP, new email list).
	postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments/staging/access", url.Values{
		"provider": {"otp"}, "allowed_emails": {"bob@example.com"},
	}, "")
	cf.mu.Lock()
	updated := cf.updated
	cf.mu.Unlock()
	if updated != 2 {
		t.Errorf("cloudflare updated = %d, want 2 (app + policy)", updated)
	}
	pol, err = q.GetAccessPolicyForEnvironment(ctx, env.ID)
	if err != nil {
		t.Fatalf("access policy lookup after update: %v", err)
	}
	if pol.Provider != "otp" || pol.AllowedEmails != "bob@example.com" || pol.AppID == "" {
		t.Errorf("updated access policy = %+v", pol)
	}

	// switching back to public deletes the Cloudflare app.
	postForm(t, ts.URL, "/workspaces/acme-int/apps/backend/environments/staging/access", url.Values{
		"provider": {"public"}, "allowed_emails": {""},
	}, "")
	cf.mu.Lock()
	deleted := cf.deleted
	cf.mu.Unlock()
	if deleted != 1 {
		t.Errorf("cloudflare deleted = %d, want 1", deleted)
	}
	pol, err = q.GetAccessPolicyForEnvironment(ctx, env.ID)
	if err != nil {
		t.Fatalf("access policy lookup after public: %v", err)
	}
	if pol.Provider != "public" || pol.AllowedEmails != "" {
		t.Errorf("public access policy = %+v", pol)
	}

	// deploy job: managed Secret carries SENTRY_DSN and the placeholder is
	// resolved in the recipe manifest.
	body := `{"env":"staging","sha":"intsha001","image":"registry.example.com/acme/backend","actor":"test"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/deploy", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer vt_int_deploy")
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST deploy: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST deploy: status %d", resp.StatusCode)
	}

	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "int-cluster", AgentTokenHash: deploy.HashToken("vt_int_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	pollReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/agent/poll",
		strings.NewReader(`{"cluster":"int-cluster"}`))
	pollReq.Header.Set("Authorization", "Bearer vt_int_agent")
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatalf("agent poll: %v", err)
	}
	defer pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusOK {
		t.Fatalf("agent poll: status %d", pollResp.StatusCode)
	}
	var job deploy.Job
	if err := json.NewDecoder(pollResp.Body).Decode(&job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if len(job.Manifests) < 2 {
		t.Fatalf("job manifests = %d, want secret + deployment", len(job.Manifests))
	}
	secret := job.Manifests[0]
	if secret.Name != "verto-managed-secret.yaml" || !strings.Contains(secret.Content, "SENTRY_DSN: "+dsn) {
		t.Errorf("managed secret missing SENTRY_DSN:\n%s", secret.Content)
	}
	var cfgMap string
	for _, m := range job.Manifests {
		if m.Name == "deployment.yaml" {
			cfgMap = m.Content
		}
	}
	if strings.Contains(cfgMap, provision.PlaceholderSentryDSN) {
		t.Errorf("Sentry placeholder not resolved:\n%s", cfgMap)
	}
	if !strings.Contains(cfgMap, "SENTRY_DSN: "+dsn) {
		t.Errorf("SENTRY_DSN not injected in deployment:\n%s", cfgMap)
	}
}

func getPage(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return string(b)
}

// TestInteractiveIntegrationsSettings proves the Integrations page configures
// GlitchTip interactively: with NO bootstrap env vars, saving the settings
// through the UI form makes the next environment creation provision the
// GlitchTip project against the configured server — no restart.
func TestInteractiveIntegrationsSettings(t *testing.T) {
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

	const dsn = "https://pk@glitchtip.example.com/77"
	var created atomic.Int32
	gtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gt-interactive" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/0/teams/acme/verto/projects/"):
			created.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"77","slug":"gt-int-backend-staging"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/0/projects/acme/gt-int-backend-staging/keys/"):
			_, _ = w.Write([]byte(`[{"id":"k1","dsn":"` + dsn + `"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gtSrv.Close)

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "gt-int-cluster",
		DryRun:      true,
		RecipeRoot:  testRecipeRoot,
		PollHold:    2 * time.Second,
		// no Cloudflare/GlitchTip/VM configuration at all
	}
	svc := deploy.NewService(q)
	srv := NewServer(cfg, svc, q, deploy.FileSource{Root: cfg.RecipeRoot})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// 1. the page starts with everything unset.
	page := getPage(t, ts.URL+"/settings/integrations")
	integrationsPage := requirePage(t, page, "IntegrationsPage")
	type settingProp struct {
		Key    string
		Secret bool
		Value  string
		Set    bool
	}
	settings := decodeProp[[]settingProp](t, integrationsPage, "settings")
	if len(settings) == 0 {
		t.Fatal("integrations page has no settings")
	}
	for _, s := range settings {
		if s.Set || s.Value != "" {
			t.Errorf("integration setting %s should start unset: %+v", s.Key, s)
		}
	}

	// 2. save the GlitchTip settings interactively.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Post(ts.URL+"/settings/integrations", "application/x-www-form-urlencoded",
		strings.NewReader(url.Values{
			"glitchtip_url":   {gtSrv.URL},
			"glitchtip_token": {"gt-interactive"},
			"glitchtip_org":   {"acme"},
			"glitchtip_team":  {"verto"},
		}.Encode()))
	if err != nil {
		t.Fatalf("POST settings: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save settings: status %d", resp.StatusCode)
	}

	// 3. the page shows the saved state; the secret is masked (never echoed).
	page = getPage(t, ts.URL+"/settings/integrations")
	integrationsPage = requirePage(t, page, "IntegrationsPage")
	settings = decodeProp[[]settingProp](t, integrationsPage, "settings")
	byKey := map[string]settingProp{}
	for _, s := range settings {
		byKey[s.Key] = s
	}
	if s := byKey["glitchtip_url"]; !s.Set || s.Value != gtSrv.URL {
		t.Errorf("glitchtip_url setting = %+v", s)
	}
	if s := byKey["glitchtip_token"]; !s.Set || s.Value != "" {
		t.Errorf("glitchtip_token setting should be set and masked: %+v", s)
	}
	if strings.Contains(page, "gt-interactive") {
		t.Error("secret token echoed back on the page")
	}

	// 4. onboarding prerequisites (agent + domain) then project + environment.
	postForm(t, ts.URL, "/clusters", url.Values{"cluster": {"gt-int-cluster"}}, "vt_")
	postForm(t, ts.URL, "/settings/domains", url.Values{
		"host": {"*.gt-int.example.com"},
	}, "")
	postForm(t, ts.URL, "/workspaces", url.Values{
		"name": {"gt-int"}, "cluster": {"gt-int-cluster"}, "base_domain": {"*.gt-int.example.com"},
	}, "")
	postForm(t, ts.URL, "/workspaces/gt-int/apps", url.Values{
		"name": {"backend"}, "repo": {"acme/backend"}, "recipe_path": {"deploy.yaml"},
		"image": {"registry.example.com/acme/backend"},
	}, "")
	postForm(t, ts.URL, "/workspaces/gt-int/apps/backend/environments", url.Values{
		"name": {"staging"}, "mode": {"auto"}, "namespace": {""},
	}, "")
	if created.Load() != 1 {
		t.Fatalf("glitchtip project created %d times, want 1 (interactive settings must reach the service)", created.Load())
	}

	// 5. the DSN from the interactively-configured server lands on the page.
	page = getPage(t, ts.URL+"/workspaces/gt-int/apps/backend/environments/staging")
	if !strings.Contains(page, dsn) {
		t.Error("environment page missing the DSN from the interactively-configured GlitchTip")
	}

	// 6. integrationMeta and origin props reflect live state, and disabling
	// clears the saved DB keys cleanly.
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/settings/integrations", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-Proto", "https")
	metaResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET integrations with forwarded proto: %v", err)
	}
	metaBody, _ := io.ReadAll(metaResp.Body)
	metaResp.Body.Close()
	if metaResp.StatusCode != http.StatusOK {
		t.Fatalf("GET integrations status = %d", metaResp.StatusCode)
	}
	metaPage := requirePage(t, string(metaBody), "IntegrationsPage")
	if got, _ := metaPage.Props["origin"].(string); !strings.HasPrefix(got, "https://") {
		t.Errorf("origin prop = %q, want https:// prefix from X-Forwarded-Proto", got)
	}
	type metaProp struct {
		ID           string `json:"id"`
		Active       bool   `json:"active"`
		DBConfigured bool   `json:"dbConfigured"`
	}
	metas := decodeProp[[]metaProp](t, metaPage, "integrationMeta")
	metaMap := map[string]metaProp{}
	for _, m := range metas {
		metaMap[m.ID] = m
	}
	if m := metaMap["glitchtip"]; !m.Active || !m.DBConfigured {
		t.Errorf("glitchtip meta = %+v, want active and dbConfigured", m)
	}
	if m := metaMap["cloudflare"]; m.Active || m.DBConfigured {
		t.Errorf("cloudflare meta = %+v, want inactive", m)
	}

	// unknown integration rejected.
	badResp, err := client.Post(ts.URL+"/settings/integrations/disable", "application/x-www-form-urlencoded",
		strings.NewReader(url.Values{"integration": {"unknown"}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Errorf("disable unknown status = %d, want 400", badResp.StatusCode)
	}

	// disable glitchtip clears its DB keys.
	disResp, err := client.Post(ts.URL+"/settings/integrations/disable", "application/x-www-form-urlencoded",
		strings.NewReader(url.Values{"integration": {"glitchtip"}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	disResp.Body.Close()
	if disResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("disable glitchtip status = %d, want 303", disResp.StatusCode)
	}
	page = getPage(t, ts.URL+"/settings/integrations")
	integrationsPage = requirePage(t, page, "IntegrationsPage")
	metas = decodeProp[[]metaProp](t, integrationsPage, "integrationMeta")
	for _, m := range metas {
		if m.ID == "glitchtip" && (m.Active || m.DBConfigured) {
			t.Errorf("glitchtip meta after disable = %+v, want inactive and not dbConfigured", m)
		}
	}
}
