package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// Governance tests share one Postgres container; every test gets its own
// database cloned from a migrated template.
var governancePG struct {
	once    sync.Once
	connStr string
	err     error
	n       int
	mu      sync.Mutex
}

func governanceDB(t *testing.T) (*store.Queries, string) {
	t.Helper()
	ctx := context.Background()
	g := &governancePG
	g.once.Do(func() {
		// Left to testcontainers' reaper: it outlives the individual tests.
		pg, err := postgres.Run(ctx, "postgres:16-alpine",
			postgres.WithDatabase("template"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
			testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(90*time.Second)))
		if err != nil {
			g.err = err
			return
		}
		if g.connStr, g.err = pg.ConnectionString(ctx, "sslmode=disable"); g.err == nil {
			g.err = Migrate(ctx, g.connStr)
		}
	})
	if g.err != nil {
		t.Fatalf("governance postgres: %v", g.err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	name := fmt.Sprintf("gov%d", g.n)
	u, err := url.Parse(g.connStr)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/postgres"
	admin, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template"); err != nil {
		t.Fatalf("clone database: %v", err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return store.New(pool), u.String()
}

// multiGitHub is a fake GitHub where the OAuth code selects the account
// ("code-alice" signs alice in).
func multiGitHub(t *testing.T, ids map[string]int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := func(login string) {
			login = strings.ToLower(login) // like GitHub
			id, ok := ids[login]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "login": login,
				"avatar_url": "https://avatars.githubusercontent.com/u/" + fmt.Sprint(id)})
		}
		login := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer gho_")
		switch {
		case r.URL.Path == "/login/oauth/access_token":
			_ = r.ParseForm()
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "gho_" + strings.TrimPrefix(r.PostForm.Get("code"), "code-")})
		case r.URL.Path == "/user":
			user(login)
		case r.URL.Path == "/user/orgs":
			_, _ = w.Write([]byte("[]"))
		case strings.HasPrefix(r.URL.Path, "/users/"):
			user(strings.TrimPrefix(r.URL.Path, "/users/"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func governanceServer(t *testing.T, q *store.Queries, cfg config.Config) (*Server, *httptest.Server) {
	t.Helper()
	cfg.RecipeRoot = testRecipeRoot
	cfg.PollHold = 10 * time.Millisecond
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: cfg.RecipeRoot})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	return srv, ts
}

const govAuthSecret = "governance-test-key"

func envAuthConfig(gh *httptest.Server) config.Config {
	return config.Config{
		AuthMode: config.AuthModeAuto, PublicURL: "https://verto.example.com",
		GitHubOAuthClientID: "cid", GitHubOAuthClientSecret: "csecret", AuthSecret: govAuthSecret,
		GitHubOAuthURL: gh.URL, GitHubAPIURL: gh.URL,
	}
}

// visitor is a browser with its own cookie jar that does not follow redirects.
type visitor struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newVisitor(t *testing.T, base string) *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{t: t, base: base, c: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type reply struct {
	status   int
	location string
	body     string
	header   http.Header
}

func (v *visitor) do(req *http.Request) reply {
	v.t.Helper()
	resp, err := v.c.Do(req)
	if err != nil {
		v.t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header.Get("Location"), string(b), resp.Header}
}

func (v *visitor) get(path string) reply {
	v.t.Helper()
	return v.do(mustReq(v.t, http.MethodGet, v.base+path, nil))
}

func (v *visitor) post(path string, form url.Values) reply {
	v.t.Helper()
	req := mustReq(v.t, http.MethodPost, v.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return v.do(req)
}

// login walks the OAuth flow as the given GitHub account.
func (v *visitor) login(login, next string) reply {
	v.t.Helper()
	start := v.get("/auth/github?next=" + url.QueryEscape(next))
	if start.status != http.StatusFound {
		v.t.Fatalf("start login: %d %s", start.status, start.body)
	}
	loc, err := url.Parse(start.location)
	if err != nil {
		v.t.Fatal(err)
	}
	return v.get("/oauth/callback?code=code-" + login + "&state=" + url.QueryEscape(loc.Query().Get("state")))
}

// as signs a session for an existing user without the OAuth round trip.
func as(t *testing.T, base string, githubID int64, login string) *visitor {
	t.Helper()
	a := auth.NewService(auth.Config{ClientID: "cid", ClientSecret: "csecret", Secret: govAuthSecret})
	v := newVisitor(t, base)
	u, _ := url.Parse(base)
	v.c.Jar.SetCookies(u, []*http.Cookie{{Name: auth.SessionCookie, Path: "/",
		Value: a.SignSession(auth.User{GitHubID: githubID, Login: login}, time.Now())}})
	return v
}

type fixture struct {
	ws, otherWS      store.Workspace
	appX, appY       store.App
	envX, envY       store.Environment
	admin, dev       store.User
	deployX, deployY string
}

// seedGovernance creates workspace acme with projects web (X) and api (Y),
// a second workspace, a super admin and a user without any grant.
func seedGovernance(t *testing.T, q *store.Queries) fixture {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var f fixture
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "dev-a", BaseDomain: "*.apps.example.com"})
	must(err)
	other, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "globex", Cluster: "dev-a", BaseDomain: "*.apps.example.com"})
	must(err)
	f.ws, f.otherWS = ws, other
	newApp := func(name string) (app store.App, env store.Environment, deployID string) {
		app, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: name, Repo: "acme/" + name, RecipePath: "deploy.yaml", Image: "img"})
		must(err)
		env, err = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "prod", Namespace: "acme-" + name, Mode: "auto"})
		must(err)
		_, err = q.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{EnvironmentID: env.ID, Key: "API_KEY", Value: "env-secret-" + name})
		must(err)
		d, err := q.CreateDeploy(ctx, store.CreateDeployParams{AppID: app.ID, EnvironmentID: env.ID, Sha: "feedc0de" + name, Image: "img"})
		must(err)
		return app, env, deploy.UUIDString(d.ID)
	}
	f.appX, f.envX, f.deployX = newApp("web")
	f.appY, f.envY, f.deployY = newApp("api")
	f.admin, err = q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 1, Login: "root"})
	must(err)
	must(q.SetUserSuperAdmin(ctx, store.SetUserSuperAdminParams{ID: f.admin.ID, IsSuperAdmin: true}))
	must(q.UpsertSetting(ctx, store.UpsertSettingParams{Key: "setup_completed", Value: "true"}))
	f.dev, err = q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 2, Login: "dev"})
	must(err)
	return f
}

func grantProject(t *testing.T, q *store.Queries, user, app pgtype.UUID, permissions ...string) {
	t.Helper()
	for _, p := range permissions {
		if err := q.CreateGrant(context.Background(), store.CreateGrantParams{UserID: user, Permission: p, Scope: "project", AppID: app}); err != nil {
			t.Fatal(err)
		}
	}
}

func uuidString(id pgtype.UUID) string { return deploy.UUIDString(id) }

func uuidOf(app store.App) string { return uuidString(app.ID) }

func newTestServer(t *testing.T, srv *Server) string {
	t.Helper()
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	return ts.URL
}

// unlockSetup enters the setup token the way an operator reading the log does.
func (v *visitor) unlockSetup(q *store.Queries) *visitor {
	v.t.Helper()
	v.get("/onboarding") // creates the token on first use
	token, err := q.GetSetting(context.Background(), "setup_token")
	if err != nil {
		v.t.Fatalf("setup token: %v", err)
	}
	if r := v.post("/onboarding/unlock", url.Values{"setup_token": {token}}); r.status != http.StatusSeeOther {
		v.t.Fatalf("unlock = %d %s", r.status, r.body)
	}
	return v
}
