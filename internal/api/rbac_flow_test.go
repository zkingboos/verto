package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// A frontend developer granted project:read + project:pod_logs_read on
// project web reads its pod logs and gets 403 everywhere else.
func TestFrontendDevReadsOnlyPodLogs(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	gh := multiGitHub(t, nil)
	_, ts := governanceServer(t, q, envAuthConfig(gh))
	ctx := context.Background()
	grantProject(t, q, f.dev.ID, f.appX.ID, "project:read", "project:pod_logs_read")

	// a health snapshot with data only pods_read may see
	cmds := agentrpc.New(q)
	row, err := cmds.Enqueue(ctx, "dev-a", agentrpc.KindHealth, agentrpc.HealthPayload{Namespace: f.envX.Namespace})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmds.Claim(ctx, "dev-a"); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.Marshal(agentrpc.HealthResult{Pods: []agentrpc.PodInfo{{Name: "web-1", Node: "secret-node", IP: "10.9.8.7", Containers: []string{"app"}}}})
	if _, err := cmds.Complete(ctx, row.ID, snapshot, ""); err != nil {
		t.Fatal(err)
	}

	dev := as(t, ts.URL, 2, "dev")
	envX := "/workspaces/acme/apps/web/environments/prod"
	envY := "/workspaces/acme/apps/api/environments/prod"

	for _, p := range []string{"/", "/workspaces/acme", "/workspaces/acme/apps/web", envX, envX + "/pods/web-1"} {
		if r := dev.get(p); r.status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, r.status)
		}
	}
	denied := []string{
		// same project, other permissions
		envX + "/metrics/cpu", envX + "/browse/postgres", envX + "/browse/redis", envX + "/browse/s3",
		envX + "/access", envX + "/domains/new", envX + "/delete", envX + "/actions",
		"/workspaces/acme/apps/web/tokens", "/workspaces/acme/apps/web/tokens/new", "/workspaces/acme/apps/web/environments/new",
		"/deploys/" + f.deployX, "/deploys/" + f.deployY,
		// other projects and workspaces; unknown names look the same
		"/workspaces/acme/apps/api", envY, envY + "/pods/api-1", "/workspaces/globex", "/workspaces/nope", "/workspaces/acme/apps/nope",
		"/workspaces/acme/health", "/workspaces/acme/shared", "/workspaces/acme/apps/new", "/workspaces/new",
		// instance
		"/clusters", "/clusters/new", "/settings/users", "/settings/audit", "/settings/domains", "/settings/integrations",
		"/settings/services", "/api/services/providers", "/onboarding",
		// percent-encoding must not slip past the table
		"/workspaces/acme/apps/%61pi", "/settings%2Fusers",
	}
	for _, p := range denied {
		if r := dev.get(p); r.status != http.StatusForbidden && r.status != http.StatusNotFound || r.status == http.StatusNotFound && !strings.Contains(p, "%2F") {
			t.Errorf("GET %s = %d, want 403", p, r.status)
		}
	}
	form := url.Values{"key": {"X"}, "value": {"y"}, "confirm": {"prod"}, "cluster": {"c"}, "name": {"n"}}
	for _, p := range []string{
		envX + "/deploy", envX + "/binding", envX + "/variables", envX + "/variables/delete", envX + "/health/refresh", envX + "/secrets/refresh",
		envX + "/domains", envX + "/access", envX + "/delete", envX + "/browse/postgres",
		"/workspaces/acme/apps/web/tokens", "/workspaces/acme/apps/web/oidc", "/workspaces/acme/apps/web/environments",
		"/workspaces/acme/apps", "/workspaces/acme/domain", "/workspaces/acme/avatar", "/workspaces",
		"/clusters", "/clusters/dev-a/sync", "/settings/domains", "/settings/integrations", "/settings/services",
		"/settings/users/policy", "/settings/users/invitations", "/settings/users/" + deploy.UUIDString(f.dev.ID) + "/grants",
		"/settings/users/" + deploy.UUIDString(f.dev.ID) + "/super-admin", "/onboarding/policy", "/onboarding/github",
	} {
		if r := dev.post(p, form); r.status != http.StatusForbidden {
			t.Errorf("POST %s = %d, want 403", p, r.status)
		}
	}
	if _, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: f.appX.ID, Name: "prod"}); err != nil {
		t.Fatalf("environment was removed by a forbidden request: %v", err)
	}

	// The environment page must not carry data of the sections it hides.
	body := dev.get(envX).body
	for _, secret := range []string{"env-secret-web", "API_KEY", "feedc0de", "secret-node", "10.9.8.7"} {
		if strings.Contains(body, secret) {
			t.Errorf("environment page leaks %q to a log reader", secret)
		}
	}
	page := requirePage(t, body, "EnvironmentPage")
	if !strings.Contains(propJSON(t, page, "health"), "web-1") {
		t.Error("log reader needs the pod name to open its logs")
	}
	held := decodeProp[map[string]bool](t, page, "can")
	if len(held) != 2 || !held["project:read"] || !held["project:pod_logs_read"] {
		t.Errorf("can = %v", held)
	}
	if logs := dev.get(envX + "/pods/web-1").body; strings.Contains(logs, "10.9.8.7") {
		t.Error("pod page leaks pod details to a log reader")
	}
	home := dev.get("/").body
	if strings.Contains(home, "globex") || !strings.Contains(home, "acme") {
		t.Error("workspace list must only show workspaces with a grant")
	}
	if ws := dev.get("/workspaces/acme").body; strings.Contains(ws, "acme/api") {
		t.Error("workspace page lists a foreign project")
	}

	// The same pages are complete for the super admin.
	if body := as(t, ts.URL, 1, "root").get(envX).body; !strings.Contains(body, "env-secret-web") || !strings.Contains(body, "secret-node") {
		t.Error("super admin lost access to the full environment page")
	}
}

func TestParentGrantCoversChildrenOnItsScope(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	grantProject(t, q, f.dev.ID, f.appX.ID, "project")
	dev := as(t, ts.URL, 2, "dev")
	for _, p := range []string{"/workspaces/acme/apps/web/tokens", "/deploys/" + f.deployX} {
		if r := dev.get(p); r.status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, r.status)
		}
	}
	if r := dev.post("/workspaces/acme/apps/web/environments/prod/variables", url.Values{"key": {"A"}, "value": {"b"}}); r.status != http.StatusSeeOther {
		t.Errorf("set variable = %d", r.status)
	}
	if r := dev.get("/workspaces/acme/apps/api/tokens"); r.status != http.StatusForbidden {
		t.Errorf("foreign project = %d, want 403", r.status)
	}

	// A token of a foreign project cannot be revoked through one's own.
	tok, err := q.CreateDeployToken(context.Background(), store.CreateDeployTokenParams{AppID: f.appY.ID, TokenHash: deploy.HashToken("vt_y")})
	if err != nil {
		t.Fatal(err)
	}
	dev.post("/workspaces/acme/apps/web/tokens/"+deploy.UUIDString(tok.ID)+"/revoke", nil)
	if _, err := q.GetDeployTokenByHash(context.Background(), deploy.HashToken("vt_y")); err != nil {
		t.Errorf("token of project api was revoked through project web: %v", err)
	}
	// Nor can a foreign hostname be claimed.
	if r := dev.post("/workspaces/acme/apps/web/environments/prod/domains", url.Values{"host": {"api-prod-dev-a.apps.example.com"}, "path": {"/x"}}); r.status != http.StatusBadRequest {
		t.Errorf("claiming a foreign hostname = %d, want 400", r.status)
	}

	// Disabling the account takes effect on the very next request.
	if err := q.SetUserStatus(context.Background(), store.SetUserStatusParams{ID: f.dev.ID, Status: "disabled"}); err != nil {
		t.Fatal(err)
	}
	if r := dev.get("/workspaces/acme/apps/web"); r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login") {
		t.Errorf("disabled user = %d %s, want login redirect", r.status, r.location)
	}
}

func TestDeployStatusAPIAuthorization(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	for app, plain := range map[string]string{"web": "vt_web", "api": "vt_api"} {
		id := f.appX.ID
		if app == "api" {
			id = f.appY.ID
		}
		if _, err := q.CreateDeployToken(context.Background(), store.CreateDeployTokenParams{AppID: id, TokenHash: deploy.HashToken(plain)}); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/deploy/" + f.deployX
	anon := newVisitor(t, ts.URL).get(path)
	if anon.status != 200 || !strings.Contains(anon.body, `"state":"pending"`) || strings.Contains(anon.body, "feedc0de") {
		t.Errorf("anonymous poll = %d %s, want only the state", anon.status, anon.body)
	}
	withToken := func(tok string) reply {
		req := mustReq(t, http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		return newVisitor(t, ts.URL).do(req)
	}
	if r := withToken("vt_web"); r.status != 200 || !strings.Contains(r.body, "feedc0de") {
		t.Errorf("own token = %d %s", r.status, r.body)
	}
	if r := withToken("vt_api"); r.status != http.StatusForbidden {
		t.Errorf("foreign token = %d, want 403", r.status)
	}
	if r := as(t, ts.URL, 2, "dev").get(path); r.status != http.StatusForbidden {
		t.Errorf("session without permission = %d, want 403", r.status)
	}
}

func grantsJSON(entries ...[3]string) string {
	out := []map[string]string{}
	for _, e := range entries {
		out = append(out, map[string]string{"permission": e[0], "scope": e[1], "id": e[2]})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func TestUserManagementCannotEscalate(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	ctx := context.Background()
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	webID, apiID := deploy.UUIDString(f.appX.ID), deploy.UUIDString(f.appY.ID)
	devPath := "/settings/users/" + deploy.UUIDString(f.dev.ID)

	// mallory manages users and reads project web, nothing more.
	mallory, err := q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 3, Login: "mallory"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.CreateGrant(ctx, store.CreateGrantParams{UserID: mallory.ID, Permission: "settings:users_manage", Scope: "global"}); err != nil {
		t.Fatal(err)
	}
	grantProject(t, q, mallory.ID, f.appX.ID, "project:read")
	grantProject(t, q, f.dev.ID, f.appY.ID, "project:env_vars_read")
	m := as(t, ts.URL, 3, "mallory")
	self := "/settings/users/" + deploy.UUIDString(mallory.ID)

	for name, g := range map[string]string{
		"full access":     grantsJSON([3]string{"*", "global", ""}),
		"parent":          grantsJSON([3]string{"project", "project", webID}),
		"foreign project": grantsJSON([3]string{"project:read", "project", apiID}),
	} {
		if r := m.post(self+"/grants", url.Values{"grants": {g}}); r.status != http.StatusForbidden {
			t.Errorf("self-grant of %s = %d, want 403", name, r.status)
		}
		if r := m.post("/settings/users/invitations", url.Values{"login": {"friend"}, "grants": {g}}); r.status != http.StatusForbidden {
			t.Errorf("inviting with %s = %d, want 403", name, r.status)
		}
	}
	if r := m.post(self+"/super-admin", url.Values{"super_admin": {"true"}}); r.status != http.StatusForbidden {
		t.Errorf("self-promotion = %d, want 403", r.status)
	}
	if r := m.post("/settings/users/"+deploy.UUIDString(f.admin.ID)+"/status", url.Values{"status": {"disabled"}}); r.status != http.StatusForbidden {
		t.Errorf("disabling a super admin = %d, want 403", r.status)
	}
	for name, g := range map[string]string{
		"bad json":      "{",
		"unknown":       grantsJSON([3]string{"project:nope", "project", webID}),
		"wrong scope":   grantsJSON([3]string{"settings:audit_read", "project", webID}),
		"unknown scope": grantsJSON([3]string{"project:read", "project", deploy.UUIDString(f.dev.ID)}),
	} {
		if r := m.post(devPath+"/grants", url.Values{"grants": {g}}); r.status != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, r.status)
		}
	}

	// Granting what one holds works and keeps grants out of one's reach.
	if r := m.post(devPath+"/grants", url.Values{"grants": {grantsJSON([3]string{"project:read", "project", webID})}}); r.status != http.StatusSeeOther {
		t.Fatalf("grant = %d %s", r.status, r.body)
	}
	rows, err := q.ListGrantsForUser(ctx, f.dev.ID)
	if err != nil || len(rows) != 2 {
		t.Errorf("dev grants = %+v (%v), want the new one plus the untouched one", rows, err)
	}

	// The last active super admin stays.
	root := as(t, ts.URL, 1, "root")
	rootPath := "/settings/users/" + deploy.UUIDString(f.admin.ID)
	if r := root.post(rootPath+"/super-admin", url.Values{"super_admin": {"false"}}); r.status != http.StatusBadRequest {
		t.Errorf("demoting the last super admin = %d, want 400", r.status)
	}
	if r := root.post(rootPath+"/status", url.Values{"status": {"disabled"}}); r.status != http.StatusBadRequest {
		t.Errorf("disabling the last super admin = %d, want 400", r.status)
	}
	if r := root.post(devPath+"/super-admin", url.Values{"super_admin": {"true"}}); r.status != http.StatusSeeOther {
		t.Errorf("promote = %d", r.status)
	}
	if r := root.post(rootPath+"/super-admin", url.Values{"super_admin": {"false"}}); r.status != http.StatusSeeOther {
		t.Errorf("demoting with another admin left = %d", r.status)
	}
}

// Hosted apps live on sibling subdomains, whose requests carry Lax cookies.
func TestCrossOriginWritesAreRejected(t *testing.T) {
	q, _ := governanceDB(t)
	seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	root := as(t, ts.URL, 1, "root")
	req := mustReq(t, http.MethodPost, ts.URL+"/settings/users/policy", strings.NewReader("registration_mode=open"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-site")
	if r := root.do(req); r.status != http.StatusForbidden {
		t.Errorf("same-site cross-origin POST = %d, want 403", r.status)
	}
}
