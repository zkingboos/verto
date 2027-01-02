package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/store"
)

func TestOnboardingWizard(t *testing.T) {
	q, _ := governanceDB(t)
	gh := multiGitHub(t, map[string]int64{"alice": 10, "bob": 11})
	_, ts := governanceServer(t, q, config.Config{AuthMode: config.AuthModeAuto, GitHubOAuthURL: gh.URL, GitHubAPIURL: gh.URL})
	v := newVisitor(t, ts.URL)

	// Everything leads to the wizard, and nothing can be skipped.
	for _, p := range []string{"/", "/workspaces/new", "/clusters", "/login", "/auth/github", "/settings/users"} {
		if r := v.get(p); r.status != http.StatusSeeOther || r.location != "/onboarding" {
			t.Errorf("GET %s = %d %q, want /onboarding", p, r.status, r.location)
		}
	}
	page := requirePage(t, v.get("/onboarding").body, "OnboardingPage")
	if page.Props["step"] != "welcome" || !strings.Contains(propJSON(t, page, "restore"), `"available":false`) {
		t.Errorf("step = %v, restore = %s", page.Props["step"], propJSON(t, page, "restore"))
	}
	if page := requirePage(t, v.get("/onboarding?step=admin").body, "OnboardingPage"); page.Props["step"] != "github" {
		t.Errorf("admin step without credentials shows %v", page.Props["step"])
	}
	if r := v.post("/onboarding/policy", url.Values{"registration_mode": {"open"}}); r.location != "/onboarding?step=admin" {
		t.Errorf("policy before an admin exists = %d %q", r.status, r.location)
	}
	if r := v.post("/onboarding/restore", nil); r.status != http.StatusNotImplemented {
		t.Errorf("restore without an engine = %d, want 501", r.status)
	}

	// Step 2: invalid input is explained without echoing the secret.
	form := url.Values{"public_url": {"https://verto.example.com/path"}, "client_id": {"cid"}, "client_secret": {"very-hidden-value"}}
	r := v.post("/onboarding/github", form)
	if r.status != http.StatusBadRequest || strings.Contains(r.body, "very-hidden-value") {
		t.Errorf("invalid public URL = %d (echoes secret: %v)", r.status, strings.Contains(r.body, "very-hidden-value"))
	}
	form.Set("public_url", "https://Verto.example.com/")
	if r := v.post("/onboarding/github", form); r.status != http.StatusSeeOther || r.location != "/onboarding?step=admin" {
		t.Fatalf("save = %d %q %s", r.status, r.location, r.body)
	}
	r = v.get("/onboarding?step=github")
	if strings.Contains(r.body, "very-hidden-value") {
		t.Error("client secret reached the page")
	}
	page = requirePage(t, r.body, "OnboardingPage")
	if g := propJSON(t, page, "github"); !strings.Contains(g, `"clientSecretSet":true`) || !strings.Contains(g, `"publicURL":"https://verto.example.com"`) {
		t.Errorf("github = %s", g)
	}

	// Step 3: the first GitHub account becomes the administrator.
	start := v.get("/auth/github?next=/onboarding")
	if loc, _ := url.Parse(start.location); loc.Query().Get("redirect_uri") != "https://verto.example.com/oauth/callback" {
		t.Errorf("redirect_uri = %q", loc.Query().Get("redirect_uri"))
	}
	// The session cookie is Secure because the public URL is https; the
	// tests talk plain http, so they carry it by hand.
	if r := v.login("alice", "/onboarding"); r.location != "/onboarding" {
		t.Fatalf("first login = %d %q %s", r.status, r.location, r.body)
	}
	alice, err := q.GetUserByGitHubID(context.Background(), 10)
	if err != nil || !alice.IsSuperAdmin {
		t.Fatalf("alice = %+v, %v; want super admin", alice, err)
	}
	if done, _ := q.GetSetting(context.Background(), "setup_completed"); done != "true" {
		t.Errorf("setup_completed = %q", done)
	}

	// The anonymous window closes at once.
	stranger := newVisitor(t, ts.URL)
	if r := stranger.post("/onboarding/github", form); r.location != "/login" && !strings.HasPrefix(r.location, "/login") {
		t.Errorf("anonymous settings change after setup = %d %q", r.status, r.location)
	}
	// Invite-only is the default.
	if r := stranger.login("bob", "/"); r.location != "/login?error=not_invited" {
		t.Errorf("uninvited login = %q", r.location)
	}

	// Step 4.
	page = requirePage(t, v.get("/onboarding").body, "OnboardingPage")
	if page.Props["step"] != "policy" || page.Props["registrationMode"] != "invite_only" {
		t.Errorf("step = %v, mode = %v", page.Props["step"], page.Props["registrationMode"])
	}
	if r := v.post("/onboarding/policy", url.Values{"registration_mode": {"open"}}); r.location != "/" {
		t.Errorf("save policy = %d %q", r.status, r.location)
	}
	if r := stranger.login("bob", "/"); r.location != "/" {
		t.Errorf("open registration login = %q", r.location)
	}
	bob, err := q.GetUserByGitHubID(context.Background(), 11)
	if err != nil || bob.IsSuperAdmin {
		t.Errorf("bob = %+v, %v; want a plain user", bob, err)
	}
	if r := stranger.get("/clusters"); r.status != http.StatusForbidden {
		t.Errorf("self-registered user on /clusters = %d, want 403", r.status)
	}
	if r := stranger.get("/onboarding"); r.status != http.StatusForbidden {
		t.Errorf("plain user on /onboarding = %d, want 403", r.status)
	}
}

func TestFirstAdminIsAtomic(t *testing.T) {
	q, _ := governanceDB(t)
	const n = 8
	ids := map[string]int64{}
	for i := range n {
		ids[fmt.Sprintf("user%d", i)] = int64(100 + i)
	}
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, ids)))
	var wg sync.WaitGroup
	locations := make([]string, n)
	for i := range n {
		v := newVisitor(t, ts.URL)
		wg.Go(func() { locations[i] = v.login(fmt.Sprintf("user%d", i), "/").location })
	}
	wg.Wait()
	winners, rejected := 0, 0
	for _, l := range locations {
		switch l {
		case "/":
			winners++
		case "/login?error=not_invited":
			rejected++
		}
	}
	users, err := q.ListUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if winners != 1 || rejected != n-1 || len(users) != 1 || !users[0].IsSuperAdmin {
		t.Errorf("winners = %d, rejected = %d, users = %+v; want exactly one administrator", winners, rejected, users)
	}
}

func TestOnboardingRestoreHook(t *testing.T) {
	q, _ := governanceDB(t)
	srv := NewServer(config.Config{AuthMode: config.AuthModeAuto, RecipeRoot: testRecipeRoot}, nil, q, nil)
	got := ""
	srv.OnboardingRestore = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.FormValue("passphrase")
		http.Redirect(w, r, "/onboarding?error=restore_failed", http.StatusSeeOther)
	})
	ts := newTestServer(t, srv)
	v := newVisitor(t, ts)
	if page := requirePage(t, v.get("/onboarding").body, "OnboardingPage"); !strings.Contains(propJSON(t, page, "restore"), `"available":true`) {
		t.Error("restore is not offered")
	}
	if r := v.post("/onboarding/restore", url.Values{"passphrase": {"p4ss"}}); r.status != http.StatusSeeOther || got != "p4ss" {
		t.Errorf("restore = %d, handler saw %q", r.status, got)
	}
	if page := requirePage(t, v.get("/onboarding?error=restore_failed").body, "OnboardingPage"); page.Props["errorMessage"] == "" {
		t.Error("restore failure is not explained")
	}
	// A claimed instance can never be overwritten through onboarding.
	got = ""
	seedGovernance(t, q)
	_, claimed := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	_ = claimed
	if r := v.post("/onboarding/restore", url.Values{"passphrase": {"p4ss"}}); got != "" {
		t.Errorf("restore ran on a claimed instance (%d)", r.status)
	}
}

func TestGatesWithoutCredentials(t *testing.T) {
	t.Run("existing data stays open until claimed", func(t *testing.T) {
		q, _ := governanceDB(t)
		if _, err := q.CreateWorkspace(context.Background(), store.CreateWorkspaceParams{Name: "legacy", Cluster: "c", BaseDomain: "*.apps.example.com"}); err != nil {
			t.Fatal(err)
		}
		_, ts := governanceServer(t, q, config.Config{AuthMode: config.AuthModeAuto})
		v := newVisitor(t, ts.URL)
		if r := v.get("/workspaces/legacy"); r.status != http.StatusOK {
			t.Errorf("legacy workspace = %d", r.status)
		}
		requirePage(t, v.get("/onboarding").body, "OnboardingPage")
	})
	t.Run("set up but credentials gone fails closed", func(t *testing.T) {
		q, _ := governanceDB(t)
		seedGovernance(t, q)
		_, ts := governanceServer(t, q, config.Config{AuthMode: config.AuthModeAuto})
		v := newVisitor(t, ts.URL)
		for _, p := range []string{"/", "/login", "/onboarding", "/workspaces/acme"} {
			if r := v.get(p); r.status != http.StatusServiceUnavailable {
				t.Errorf("GET %s = %d, want 503", p, r.status)
			}
		}
	})
	t.Run("open mode is the local operator", func(t *testing.T) {
		q, _ := governanceDB(t)
		_, ts := governanceServer(t, q, config.Config{AuthMode: config.AuthModeOpen})
		v := newVisitor(t, ts.URL)
		if r := v.get("/settings/audit"); r.status != http.StatusOK {
			t.Errorf("open mode audit page = %d", r.status)
		}
		if r := v.get("/onboarding"); r.location != "/" {
			t.Errorf("open mode onboarding = %q", r.location)
		}
	})
}

func TestInvitationsGrantOnFirstLogin(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	ids := map[string]int64{"root": 1, "carol": 30, "mallet": 31}
	cfg := envAuthConfig(multiGitHub(t, ids))
	cfg.PublicURL = "" // plain http cookies
	_, ts := governanceServer(t, q, cfg)
	root := newVisitor(t, ts.URL) // through OAuth: looking accounts up needs a GitHub token
	root.login("root", "/")
	grants := grantsJSON([3]string{"project:pod_logs_read", "project", uuidOf(f.appX)}, [3]string{"project:read", "project", uuidOf(f.appX)})

	if r := root.post("/settings/users/invitations", url.Values{"login": {"no/such"}, "grants": {"[]"}}); r.status != http.StatusBadRequest {
		t.Errorf("malformed login = %d, want 400", r.status)
	}
	if r := root.post("/settings/users/invitations", url.Values{"login": {"@Carol"}, "grants": {grants}}); r.status != http.StatusSeeOther {
		t.Fatalf("invite = %d %s", r.status, r.body)
	}
	if r := root.post("/settings/users/invitations", url.Values{"login": {"carol"}, "grants": {grants}}); r.status != http.StatusBadRequest {
		t.Fatalf("invite = %d %s", r.status, r.body)
	}
	if inv, _ := q.ListPendingInvitations(context.Background()); len(inv) != 1 || inv[0].GithubID == nil {
		t.Fatalf("invitations = %+v, want one pinned to the GitHub id", inv)
	}

	// Someone else who takes over the username does not match.
	ids["carol"] = 99
	if r := newVisitor(t, ts.URL).login("carol", "/"); r.location != "/login?error=not_invited" {
		t.Errorf("recycled username = %q", r.location)
	}
	ids["carol"] = 30
	carol := newVisitor(t, ts.URL)
	if r := carol.login("carol", "/workspaces/acme/apps/web"); r.location != "/workspaces/acme/apps/web" {
		t.Fatalf("invited login = %q", r.location)
	}
	if r := carol.get("/workspaces/acme/apps/web/environments/prod/pods/web-1"); r.status != http.StatusOK {
		t.Errorf("pod logs = %d", r.status)
	}
	if r := carol.get("/workspaces/acme/apps/web/tokens"); r.status != http.StatusForbidden {
		t.Errorf("tokens = %d, want 403", r.status)
	}

	// A revoked invitation no longer admits anyone.
	root.post("/settings/users/invitations", url.Values{"login": {"mallet"}, "grants": {"[]"}})
	inv, _ := q.ListPendingInvitations(context.Background())
	if len(inv) != 1 {
		t.Fatalf("pending = %+v", inv)
	}
	if r := root.post("/settings/users/invitations/"+uuidString(inv[0].ID)+"/revoke", nil); r.status != http.StatusSeeOther {
		t.Errorf("revoke = %d", r.status)
	}
	if r := newVisitor(t, ts.URL).login("mallet", "/"); r.location != "/login?error=not_invited" {
		t.Errorf("revoked invitation = %q", r.location)
	}
}

// Upgrading keeps the access existing operators had; rolling back works.
func TestMigration0017UpAndDown(t *testing.T) {
	_, connStr := governanceDB(t)
	db, err := sql.Open("pgx", connStr)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := goose.DownTo(db, ".", 16); err != nil {
		t.Fatalf("down: %v", err)
	}
	exec(`INSERT INTO users (github_id, login) VALUES (7, 'veteran')`)
	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("up: %v", err)
	}
	var admin bool
	var done string
	if err := db.QueryRow(`SELECT is_super_admin FROM users WHERE github_id = 7`).Scan(&admin); err != nil || !admin {
		t.Errorf("existing operator admin = %v, %v", admin, err)
	}
	if err := db.QueryRow(`SELECT value FROM central_settings WHERE key = 'setup_completed'`).Scan(&done); err != nil || done != "true" {
		t.Errorf("setup_completed = %q, %v", done, err)
	}
}
