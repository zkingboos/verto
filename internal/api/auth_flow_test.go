package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// fakeGitHub serves the OAuth token exchange and the user/orgs API used by
// the login flow. orgs can be switched between allowed and disallowed to
// exercise the org allow list.
type fakeRepo struct {
	FullName      string `json:"full_name"`
	Name          string `json:"name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Owner         struct {
		Login string `json:"login"`
	} `json:"owner"`
}

type fakeGitHub struct {
	mu            sync.Mutex
	orgs          []string
	repos         []fakeRepo
	userID        int64
	login         string
	lastTokenForm url.Values
	exchanges     int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/login/oauth/access_token":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		f.lastTokenForm = r.PostForm
		f.exchanges++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"gho_test_token","token_type":"bearer","scope":"read:user,read:org"}`))
	case "/user":
		if r.Header.Get("Authorization") != "Bearer gho_test_token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.userID, "login": f.login})
	case "/user/orgs":
		if r.Header.Get("Authorization") != "Bearer gho_test_token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		type org struct {
			Login string `json:"login"`
		}
		out := make([]org, 0, len(f.orgs))
		for _, o := range f.orgs {
			out = append(out, org{Login: o})
		}
		_ = json.NewEncoder(w).Encode(out)
	case "/user/repos":
		if r.Header.Get("Authorization") != "Bearer gho_test_token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("per_page") != "100" ||
			!strings.Contains(r.URL.RawQuery, "affiliation=owner,collaborator,organization_member") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.repos)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestAuthFlowEndToEnd boots Postgres (testcontainers) and a fake GitHub OAuth
// server, then verifies: unauthenticated UI redirects to /login while API and
// assets remain reachable, the authorization redirect carries client_id/state/
// redirect_uri/scope, the callback exchanges the code, enforces the org allow
// list, upserts the user and sets a signed session cookie, the UI shows the
// logged-in user, tampered cookies are rejected, logout clears the session,
// and disallowed accounts never get a session.
func TestAuthFlowEndToEnd(t *testing.T) {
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

	gh := &fakeGitHub{orgs: []string{"acme"}, userID: 123, login: "alice"}
	var backendRepo fakeRepo
	backendRepo.FullName = "acme/backend"
	backendRepo.Name = "backend"
	backendRepo.DefaultBranch = "main"
	backendRepo.Owner.Login = "acme"
	var frontendRepo fakeRepo
	frontendRepo.FullName = "acme/web"
	frontendRepo.Name = "web"
	frontendRepo.Private = true
	frontendRepo.DefaultBranch = "develop"
	frontendRepo.Owner.Login = "acme"
	gh.repos = []fakeRepo{backendRepo, frontendRepo}
	ghSrv := httptest.NewServer(gh)
	t.Cleanup(ghSrv.Close)

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "auth-cluster",
		DryRun:      true,
		RecipeRoot:  testRecipeRoot,
		PollHold:    2 * time.Second,

		GitHubOAuthClientID:     "client-id",
		GitHubOAuthClientSecret: "client-secret",
		GitHubOAuthURL:          ghSrv.URL,
		GitHubAPIURL:            ghSrv.URL,
		AuthSecret:              "auth-secret",
		GitHubAllowedOrgs:       "acme",
	}
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// seed the workspace we will redirect to after login (fixture in test).
	if _, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-auth", Cluster: "auth-cluster", BaseDomain: "*.auth.example.com",
	}); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	do := func(req *http.Request) *http.Response {
		t.Helper()
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", req.Method, req.URL, err)
		}
		return resp
	}

	// 1. unauthenticated UI redirects to /login; assets, healthz and API stay open.
	resp := do(mustReq(t, http.MethodGet, ts.URL+"/", nil))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Errorf("GET / unauthenticated: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
	resp = do(mustReq(t, http.MethodGet, ts.URL+"/workspaces/acme-auth", nil))
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=") {
		t.Errorf("GET protected page unauthenticated: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
	resp = do(mustReq(t, http.MethodGet, ts.URL+"/assets/app.css", nil))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /assets/app.css status = %d, want 200 without auth", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do(mustReq(t, http.MethodGet, ts.URL+"/favicon.svg", nil))
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Errorf("GET /favicon.svg status = %d ct = %q, want 200 image/svg+xml without auth", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp.Body.Close()
	resp = do(mustReq(t, http.MethodGet, ts.URL+"/healthz", nil))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /healthz status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
	req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy", strings.NewReader(`{"env":"x","sha":"y"}`))
	resp = do(req)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Errorf("POST /api/deploy unauthenticated: status %d ct %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp.Body.Close()

	// 2. login page renders the GitHub button with the next target.
	resp = do(mustReq(t, http.MethodGet, ts.URL+"/login?next="+url.QueryEscape("/workspaces/acme-auth"), nil))
	loginBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /login: status %d body:\n%s", resp.StatusCode, loginBody)
	} else {
		login := requirePage(t, loginBody, "LoginPage")
		if login.Props["authURL"] != "/auth/github?next=%2Fworkspaces%2Facme-auth" {
			t.Errorf("GET /login: authURL = %v", login.Props["authURL"])
		}
	}
	// The embedded React bundle carries the static UI chrome and actions.
	bundle := getPage(t, ts.URL+"/assets/app.js")
	for _, want := range []string{"Sign in with GitHub", "signed in as", "/logout", "From GitHub", "/github/repos"} {
		if !strings.Contains(bundle, want) {
			t.Errorf("app.js bundle missing %q", want)
		}
	}

	// 3. start OAuth: redirect to GitHub authorize with signed state cookie.
	startAuth := func(next string) (*url.URL, *http.Cookie) {
		t.Helper()
		resp := do(mustReq(t, http.MethodGet, ts.URL+"/auth/github?next="+url.QueryEscape(next), nil))
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("GET /auth/github status = %d, want 302", resp.StatusCode)
		}
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("parse authorize location: %v", err)
		}
		var stateCookie *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == auth.StateCookie {
				stateCookie = c
			}
		}
		if stateCookie == nil {
			t.Fatalf("no %s cookie set", auth.StateCookie)
		}
		return loc, stateCookie
	}
	authURL, stateCookie := startAuth("/workspaces/acme-auth")
	if authURL.Path != "/login/oauth/authorize" {
		t.Errorf("authorize path = %q", authURL.Path)
	}
	aq := authURL.Query()
	if aq.Get("client_id") != "client-id" || aq.Get("state") == "" || aq.Get("redirect_uri") == "" ||
		!strings.Contains(aq.Get("scope"), "read:org") {
		t.Errorf("authorize query = %v", aq)
	}
	if !stateCookie.HttpOnly || stateCookie.Value != aq.Get("state") {
		t.Errorf("state cookie = %+v, want matching HttpOnly cookie", stateCookie)
	}
	if !strings.HasSuffix(aq.Get("redirect_uri"), "/oauth/callback") {
		t.Errorf("redirect_uri = %q", aq.Get("redirect_uri"))
	}

	// 4. callback with a mismatched state is rejected (CSRF protection).
	badReq := mustReq(t, http.MethodGet, ts.URL+"/oauth/callback?code=abc&state=wrong", nil)
	badReq.AddCookie(stateCookie)
	resp = do(badReq)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("callback with wrong state status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// 5. valid callback: token exchange, user fetch, org check, upsert, session.
	cbReq := mustReq(t, http.MethodGet, ts.URL+"/oauth/callback?code=good-code&state="+url.QueryEscape(stateCookie.Value), nil)
	cbReq.AddCookie(stateCookie)
	resp = do(cbReq)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback status = %d, want 303; body=%s", resp.StatusCode, readAll(t, resp))
	}
	if loc := resp.Header.Get("Location"); loc != "/workspaces/acme-auth" {
		t.Errorf("callback redirect = %q, want /workspaces/acme-auth", loc)
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookie {
			sessionCookie = c
		}
	}
	resp.Body.Close()
	if sessionCookie == nil || sessionCookie.Value == "" || !sessionCookie.HttpOnly {
		t.Fatalf("session cookie missing or not HttpOnly: %+v", sessionCookie)
	}
	gh.mu.Lock()
	form := gh.lastTokenForm
	exchanges := gh.exchanges
	gh.mu.Unlock()
	if exchanges != 1 || form.Get("code") != "good-code" || form.Get("client_id") != "client-id" ||
		form.Get("client_secret") != "client-secret" || !strings.HasSuffix(form.Get("redirect_uri"), "/oauth/callback") {
		t.Errorf("token exchange form = %v (exchanges=%d)", form, exchanges)
	}
	user, err := q.GetUserByGitHubID(ctx, 123)
	if err != nil {
		t.Fatalf("user not persisted: %v", err)
	}
	if user.Login != "alice" {
		t.Errorf("persisted user login = %q", user.Login)
	}

	// 6. authenticated UI page renders with the user's login and logout control.
	pageReq := mustReq(t, http.MethodGet, ts.URL+"/workspaces/acme-auth", nil)
	pageReq.AddCookie(sessionCookie)
	resp = do(pageReq)
	page := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated workspace page status = %d", resp.StatusCode)
	}
	wsPage := requirePage(t, page, "WorkspacePage")
	if !strings.Contains(propJSON(t, wsPage, "ws"), "acme-auth") {
		t.Error("authenticated workspace page missing acme-auth")
	}
	chrome := propJSON(t, wsPage, "chrome")
	for _, want := range []string{`"AuthEnabled":true`, `"User":"alice"`} {
		if !strings.Contains(chrome, want) {
			t.Errorf("authenticated page chrome missing %q: %s", want, chrome)
		}
	}

	// 6.5 GitHub-driven onboarding: the session carries the operator's token,
	// which lists their realms (login + orgs) and repositories for the
	// workspace/app creation forms.
	repoReq := mustReq(t, http.MethodGet, ts.URL+"/github/repos", nil)
	repoReq.AddCookie(sessionCookie)
	resp = do(repoReq)
	reposBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /github/repos: status %d body %s", resp.StatusCode, reposBody)
	}
	for _, want := range []string{`"full_name":"acme/backend"`, `"owner":"acme"`, `"default_branch":"main"`, `"private":true`} {
		if !strings.Contains(reposBody, want) {
			t.Errorf("/github/repos body missing %q: %s", want, reposBody)
		}
	}
	ownersReq := mustReq(t, http.MethodGet, ts.URL+"/github/owners", nil)
	ownersReq.AddCookie(sessionCookie)
	resp = do(ownersReq)
	ownersBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /github/owners: status %d body %s", resp.StatusCode, ownersBody)
	}
	for _, want := range []string{`"login":"alice"`, `"type":"user"`, `"login":"acme"`, `"type":"org"`} {
		if !strings.Contains(ownersBody, want) {
			t.Errorf("/github/owners body missing %q: %s", want, ownersBody)
		}
	}
	// the app creation form carries the GitHub picker section.
	appFormReq := mustReq(t, http.MethodGet, ts.URL+"/workspaces/acme-auth/apps/new", nil)
	appFormReq.AddCookie(sessionCookie)
	resp = do(appFormReq)
	formBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("app form: status %d", resp.StatusCode)
	} else {
		form := requirePage(t, formBody, "NewAppForm")
		if form.Props["wsName"] != "acme-auth" {
			t.Errorf("app form wsName = %v, want acme-auth", form.Props["wsName"])
		}
	}
	// a valid session without a stored token gets a 401 JSON (not a redirect).
	tokenless := auth.NewService(auth.Config{
		ClientID: "client-id", ClientSecret: "client-secret", Secret: "auth-secret",
	})
	sessionNoToken := tokenless.SignSession(auth.User{GitHubID: 123, Login: "alice"}, time.Now())
	resp = do(func() *http.Request {
		req := mustReq(t, http.MethodGet, ts.URL+"/github/repos", nil)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: sessionNoToken})
		return req
	}())
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /github/repos with tokenless session: status %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. tampered session cookie is rejected and redirected to /login.
	tampered := *sessionCookie
	tampered.Value = sessionCookie.Value + "x"
	badReq = mustReq(t, http.MethodGet, ts.URL+"/workspaces/acme-auth", nil)
	badReq.AddCookie(&tampered)
	resp = do(badReq)
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/login") {
		t.Errorf("tampered cookie: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()

	// 8. logout clears the session.
	logoutReq := mustReq(t, http.MethodPost, ts.URL+"/logout", nil)
	logoutReq.AddCookie(sessionCookie)
	resp = do(logoutReq)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Errorf("logout: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	resp.Body.Close()
	if !cleared {
		t.Error("logout did not clear the session cookie")
	}

	// 9. open redirect targets fall back to "/".
	authURL, stateCookie = startAuth("//evil.example.com")
	cbReq = mustReq(t, http.MethodGet, ts.URL+"/oauth/callback?code=good-code&state="+url.QueryEscape(stateCookie.Value), nil)
	cbReq.AddCookie(stateCookie)
	resp = do(cbReq)
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("callback with open redirect next: location %q, want /", loc)
	}
	resp.Body.Close()

	// 10. account outside the allowed orgs gets no session.
	gh.mu.Lock()
	gh.orgs = []string{"someone-else"}
	gh.mu.Unlock()
	authURL, stateCookie = startAuth("/")
	cbReq = mustReq(t, http.MethodGet, ts.URL+"/oauth/callback?code=good-code&state="+url.QueryEscape(stateCookie.Value), nil)
	cbReq.AddCookie(stateCookie)
	resp = do(cbReq)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?error=not_allowed" {
		t.Errorf("disallowed user callback: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookie && c.Value != "" {
			t.Errorf("disallowed user received session cookie")
		}
	}
	resp.Body.Close()

	// 11. provider error on callback redirects to the login error page.
	authURL, stateCookie = startAuth("/")
	_ = authURL
	cbReq = mustReq(t, http.MethodGet, ts.URL+"/oauth/callback?error=access_denied&state="+url.QueryEscape(stateCookie.Value), nil)
	cbReq.AddCookie(stateCookie)
	resp = do(cbReq)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?error=oauth_failed" {
		t.Errorf("oauth error callback: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()

	// 12. auth-disabled configuration leaves the UI open (dev mode).
	openCfg := cfg
	openCfg.GitHubOAuthClientID = ""
	openCfg.GitHubOAuthClientSecret = ""
	openCfg.AuthSecret = ""
	openSrv := NewServer(openCfg, svc, q, recipes)
	openTS := httptest.NewServer(openSrv.Routes())
	t.Cleanup(openTS.Close)
	resp, err = http.Get(openTS.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	openBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK || strings.Contains(openBody, "Log out") {
		t.Errorf("auth-disabled UI: status %d body contains Log out=%v", resp.StatusCode, strings.Contains(openBody, "Log out"))
	}
	resp, err = http.Get(openTS.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// http client follows the redirect to / and returns 200
		t.Errorf("auth-disabled /login final status = %d", resp.StatusCode)
	}
}

// TestSafeRedirect covers the post-login redirect sanitizer directly.
func TestSafeRedirect(t *testing.T) {
	cases := map[string]string{
		"":                      "/",
		"/":                     "/",
		"/workspaces/acme":      "/workspaces/acme",
		"https://evil.example/": "/",
		"//evil.example/":       "/",
		"/\\evil.example":       "/",
		"/login":                "/",
		"/login?next=/x":        "/",
		"/auth/github":          "/",
		"/oauth/callback":       "/",
		"/logout":               "/",
		"/workspaces/bad\npath": "/",
	}
	for in, want := range cases {
		if got := safeRedirect(in); got != want {
			t.Errorf("safeRedirect(%q) = %q, want %q", in, got, want)
		}
	}
}

func mustReq(t *testing.T, method, rawURL string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, rawURL, err)
	}
	return req
}
