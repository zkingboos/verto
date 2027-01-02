package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

func auditRows(t *testing.T, q *store.Queries) []store.AuditLog {
	t.Helper()
	rows, err := q.ListAuditLogs(context.Background(), store.ListAuditLogsParams{StatusMax: 999, PageLimit: 500})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestAuditTrailOverHTTP(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	root, dev := as(t, ts.URL, 1, "root"), as(t, ts.URL, 2, "dev")
	env := "/workspaces/acme/apps/web/environments/prod"

	// Ordinary reads leave no trace, allowed or not.
	root.get("/")
	root.get(env)
	root.get("/settings/audit")
	dev.get(env)
	root.get("/login")
	if rows := auditRows(t, q); len(rows) != 0 {
		t.Fatalf("GETs were audited: %+v", rows)
	}

	root.post(env+"/variables", url.Values{"key": {"PAYMENT_KEY"}, "value": {"raw-variable-value"}})
	dev.post(env+"/variables", url.Values{"key": {"X"}, "value": {"other-variable-value"}})
	root.post("/settings/integrations", url.Values{"integration": {"cloudflare"}, "cloudflare_api_token": {"raw-provider-token"}})
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		root.do(mustReq(t, method, ts.URL+env, nil))
	}
	// Machine callers.
	if _, err := q.CreateDeployToken(context.Background(), store.CreateDeployTokenParams{AppID: f.appX.ID, TokenHash: deploy.HashToken("vt_raw-deploy-token")}); err != nil {
		t.Fatal(err)
	}
	req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy", strings.NewReader(`{"env":"nope","sha":"abc1234","image":"img","password":"raw-json-value"}`))
	req.Header.Set("Authorization", "Bearer vt_raw-deploy-token")
	req.Header.Set("Content-Type", "application/json")
	newVisitor(t, ts.URL).do(req)
	// An idle agent polls all day long; only work it claims is worth a row.
	poll := mustReq(t, http.MethodPost, ts.URL+"/api/agent/poll", strings.NewReader(`{}`))
	newVisitor(t, ts.URL).do(poll)

	rows := auditRows(t, q)
	type seen struct {
		method, action, actorType, actor string
		status                           int32
	}
	got := map[seen]bool{}
	for _, r := range rows {
		got[seen{r.Method, r.Action, r.ActorType, r.ActorName, r.StatusCode}] = true
		b, _ := json.Marshal(r)
		for _, secret := range []string{"raw-variable-value", "other-variable-value", "raw-provider-token", "raw-deploy-token", "raw-json-value", "verto_session"} {
			if strings.Contains(string(b)+string(r.MetadataJson), secret) {
				t.Errorf("audit entry %s %s contains %q", r.Method, r.Path, secret)
			}
		}
	}
	for _, want := range []seen{
		{"POST", "variable.set", "user", "root", 303},
		{"POST", "variable.set", "user", "dev", 403},
		{"PUT", "", "user", "root", 405}, {"PATCH", "", "user", "root", 405}, {"DELETE", "", "user", "root", 405},
	} {
		if !got[want] {
			t.Errorf("missing audit entry %+v in %+v", want, got)
		}
	}
	var deployRow *store.AuditLog
	for i := range rows {
		if rows[i].Path == "/api/deploy" {
			deployRow = &rows[i]
		}
	}
	if deployRow == nil || deployRow.ActorType != "deploy_token" || deployRow.ActorName != "acme/web" {
		t.Errorf("deploy entry = %+v", deployRow)
	}
	for _, r := range rows {
		if r.Action == "variable.set" && r.StatusCode == 303 {
			if r.ResourceID != "acme/web/prod" || r.ResourceType == "" || r.Ip == "" || !strings.Contains(string(r.MetadataJson), "PAYMENT_KEY") {
				t.Errorf("entry lacks context: %+v %s", r, r.MetadataJson)
			}
		}
	}

	// The page: filters, permission and no raw values.
	list := func(query string) []map[string]any {
		t.Helper()
		page := requirePage(t, root.get("/settings/audit?"+query).body, "AuditPage")
		return decodeProp[[]map[string]any](t, page, "entries")
	}
	if n := len(list("actor=dev")); n != 1 {
		t.Errorf("actor filter = %d entries, want 1", n)
	}
	if n := len(list("method=delete")); n != 1 {
		t.Errorf("method filter = %d entries, want 1", n)
	}
	if n := len(list("status=403")); n != 1 {
		t.Errorf("status filter = %d entries, want 1", n)
	}
	if n := len(list("q=variable.set&status=3xx")); n != 1 {
		t.Errorf("action + status filter = %d entries, want 1", n)
	}
	if r := dev.get("/settings/audit"); r.status != http.StatusForbidden {
		t.Errorf("audit page without permission = %d", r.status)
	}
	if err := q.CreateGrant(context.Background(), store.CreateGrantParams{UserID: f.dev.ID, Permission: "settings:audit_read", Scope: "global"}); err != nil {
		t.Fatal(err)
	}
	if r := dev.get("/settings/audit"); r.status != http.StatusOK {
		t.Errorf("audit page with settings:audit_read = %d", r.status)
	}

	// Pagination.
	for range 60 {
		if err := q.CreateAuditLog(context.Background(), store.CreateAuditLogParams{ActorType: "system", Method: "POST", Path: "/bulk", StatusCode: 200, MetadataJson: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(list("q=/bulk")); n != 50 {
		t.Errorf("page 1 = %d entries, want 50", n)
	}
	if n := len(list("q=/bulk&page=2")); n != 10 {
		t.Errorf("page 2 = %d entries, want 10", n)
	}
	if n := len(list("q=/bulk&page=999999999999")); n == 0 {
		t.Error("an absurd page number must clamp, not fail")
	}
}

func TestAuditLimitsAndExpiresUnauthenticatedEntries(t *testing.T) {
	q, _ := governanceDB(t)
	seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	anon := newVisitor(t, ts.URL)
	for range 40 {
		req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy", strings.NewReader(`{"attacker_chosen_name":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		anon.do(req)
	}
	// Authenticated work is recorded regardless of the flood.
	as(t, ts.URL, 1, "root").post("/workspaces/acme/apps/web/environments/prod/variables", url.Values{"key": {"K"}, "value": {"v"}})
	rows := auditRows(t, q)
	if len(rows) != 11 || rows[0].ActorName != "root" || !rows[0].Verified {
		t.Fatalf("recorded %d entries, want 10 anonymous and root's: %+v", len(rows), rows[0])
	}
	for _, r := range rows[1:] {
		if r.Verified || string(r.MetadataJson) != "{}" {
			t.Errorf("anonymous entry = verified %v, %s", r.Verified, r.MetadataJson)
		}
	}

	count := func(days, age int) int {
		t.Helper()
		if err := audit.Prune(context.Background(), q, days, time.Now().AddDate(0, 0, age)); err != nil {
			t.Fatal(err)
		}
		return len(auditRows(t, q))
	}
	if n := count(180, 29); n != 11 {
		t.Errorf("after 29 days: %d entries, want all 11", n)
	}
	if n := count(180, 31); n != 1 {
		t.Errorf("after 31 days: %d entries, want only the verified one", n)
	}
	if n := count(0, 4000); n != 1 {
		t.Errorf("retention 0 must keep verified entries, got %d", n)
	}
	if n := count(180, 181); n != 0 {
		t.Errorf("after 181 days: %d entries, want none", n)
	}
}

const webHost = "web-prod-dev-a.apps.example.com"

func protect(t *testing.T, q *store.Queries, env store.Environment, provider, permission string) {
	t.Helper()
	if _, err := q.UpsertAccessPolicy(context.Background(), store.UpsertAccessPolicyParams{EnvironmentID: env.ID, Provider: provider, RequiredPermission: permission}); err != nil {
		t.Fatal(err)
	}
}

// verify plays the reverse proxy asking about a request to host.
func (v *visitor) verify(host, uri string, mutate ...func(*http.Request)) reply {
	v.t.Helper()
	req := mustReq(v.t, http.MethodGet, v.base+"/api/access/verify", nil)
	req.Header.Set("X-Forwarded-Host", host)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Uri", uri)
	for _, m := range mutate {
		m(req)
	}
	return v.do(req)
}

func withCookie(name, value string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: name, Value: value}) }
}

func TestAccessVerify(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	anon := newVisitor(t, ts.URL)

	// Public by default, unknown hosts are refused.
	if r := anon.verify(webHost, "/"); r.status != http.StatusOK || r.header.Get("X-Verto-User") != "" {
		t.Errorf("public environment = %d", r.status)
	}
	for _, h := range []string{"evil.example.net", "", "a b", webHost + ",evil.example.net", webHost + "@evil.example.net"} {
		if r := anon.verify(h, "/"); r.status != http.StatusForbidden {
			t.Errorf("host %q = %d, want 403", h, r.status)
		}
	}
	// Cloudflare enforces its own policies at the edge.
	protect(t, q, f.envX, "otp", "project:read")
	if r := anon.verify(webHost, "/"); r.status != http.StatusOK {
		t.Errorf("cloudflare environment = %d", r.status)
	}

	protect(t, q, f.envX, access.ProviderVerto, "project:read")
	r := anon.verify(webHost, "/app?tab=1")
	wantLogin := "https://verto.example.com/login?return_to=" + url.QueryEscape("https://"+webHost+"/app?tab=1")
	if r.status != http.StatusFound || r.location != wantLogin {
		t.Errorf("unauthenticated = %d %q, want %q", r.status, r.location, wantLogin)
	}
	off := func(req *http.Request) { req.URL.RawQuery = "redirect=off" }
	if r := anon.verify(webHost, "/app?tab=1", off); r.status != http.StatusUnauthorized || r.header.Get("X-Verto-Login-Url") != wantLogin {
		t.Errorf("auth_request = %d %q", r.status, r.header.Get("X-Verto-Login-Url"))
	}
	if r := anon.verify(webHost, "/api", func(req *http.Request) { req.Header.Set("X-Forwarded-Method", "POST") }); r.status != http.StatusUnauthorized {
		t.Errorf("unauthenticated POST = %d, want 401", r.status)
	}
	// A forged forwarded URI cannot steer the login elsewhere.
	for _, uri := range []string{"//evil.example.net/", "https://evil.example.net/", "@evil.example.net/"} {
		r := anon.verify(webHost, uri)
		if loc, err := url.Parse(r.location); r.status == http.StatusFound {
			back, _ := url.Parse(loc.Query().Get("return_to"))
			if err != nil || loc.Host != "verto.example.com" || back.Host != webHost {
				t.Errorf("uri %q redirects to %q", uri, r.location)
			}
		}
	}

	// Full handshake. dev has no grant yet.
	dev := as(t, ts.URL, 2, "dev")
	authorize := "/access/authorize?return_to=" + url.QueryEscape("https://"+webHost+"/app?tab=1")
	if r := dev.get(authorize); r.status != http.StatusForbidden {
		t.Errorf("authorize without permission = %d, want 403", r.status)
	}
	grantProject(t, q, f.dev.ID, f.appX.ID, "project:read")
	if r := dev.get("/login?return_to=" + url.QueryEscape("https://"+webHost+"/app?tab=1")); r.location != authorize {
		t.Errorf("signed-in login = %d %q, want %q", r.status, r.location, authorize)
	}
	r = dev.get(authorize)
	callback, err := url.Parse(r.location)
	if err != nil || callback.Host != webHost || callback.Path != access.CallbackPath {
		t.Fatalf("authorize = %d %q", r.status, r.location)
	}
	r = anon.verify(webHost, callback.RequestURI())
	if r.status != http.StatusFound || r.location != "https://"+webHost+"/app?tab=1" {
		t.Fatalf("callback = %d %q %s", r.status, r.location, r.body)
	}
	cookie := (&http.Response{Header: r.header}).Cookies()
	if again := anon.verify(webHost, callback.RequestURI()); again.status != http.StatusForbidden || again.header.Get("Set-Cookie") != "" {
		t.Errorf("redeemed ticket worked again: %d", again.status)
	}
	if len(cookie) != 1 || cookie[0].Name != auth.AccessCookie || !cookie[0].HttpOnly || !cookie[0].Secure || cookie[0].Domain != "" {
		t.Fatalf("cookies = %+v", cookie)
	}
	pass := withCookie(auth.AccessCookie, cookie[0].Value)
	if r := anon.verify(webHost, "/app", pass); r.status != http.StatusOK || r.header.Get("X-Verto-User") != "dev" {
		t.Errorf("authorized = %d user %q", r.status, r.header.Get("X-Verto-User"))
	}

	// Ticket and cookie are bound to their hostname and purpose.
	protect(t, q, f.envY, access.ProviderVerto, "project:read")
	apiHost := "api-prod-dev-a.apps.example.com"
	if r := anon.verify(apiHost, "/", pass); r.status != http.StatusFound {
		t.Errorf("cookie replayed on another host = %d, want login", r.status)
	}
	if r := anon.verify(apiHost, callback.RequestURI()); r.status != http.StatusForbidden {
		t.Errorf("ticket replayed on another host = %d, want 403", r.status)
	}
	if r := anon.verify(webHost, "/", withCookie(auth.AccessCookie, callback.Query().Get("ticket"))); r.status != http.StatusFound {
		t.Errorf("ticket used as cookie = %d, want login", r.status)
	}
	if r := anon.verify(webHost, access.CallbackPath+"?ticket=forged"); r.status != http.StatusForbidden {
		t.Errorf("forged ticket = %d, want 403", r.status)
	}
	if r := anon.get("/onboarding"); r.status == http.StatusOK {
		t.Error("access cookie must not open the UI")
	}

	// The stored permission and the account are re-checked on every request.
	protect(t, q, f.envX, access.ProviderVerto, "project:env_vars_read")
	if r := anon.verify(webHost, "/", pass); r.status != http.StatusForbidden {
		t.Errorf("missing required permission = %d, want 403", r.status)
	}
	protect(t, q, f.envX, access.ProviderVerto, "project:read")
	if err := q.SetUserStatus(context.Background(), store.SetUserStatusParams{ID: f.dev.ID, Status: "disabled"}); err != nil {
		t.Fatal(err)
	}
	if r := anon.verify(webHost, "/", pass); r.status != http.StatusForbidden {
		t.Errorf("disabled user = %d, want 403", r.status)
	}
}

func TestAccessReturnToIsNotAnOpenRedirect(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	protect(t, q, f.envX, access.ProviderVerto, "project:read")
	root, anon := as(t, ts.URL, 1, "root"), newVisitor(t, ts.URL)
	for _, target := range []string{
		"https://evil.example.net/", "//evil.example.net/", "/\\evil.example.net", "javascript:alert(1)",
		"https://" + webHost + "@evil.example.net/", "https://" + webHost + ".evil.example.net/", "https://evil.example.net\\@" + webHost,
		"https://api-prod-dev-a.apps.example.com/", // registered but not behind Verto Access
		"", "https://",
	} {
		q := "?return_to=" + url.QueryEscape(target)
		if r := root.get("/access/authorize" + q); r.status != http.StatusBadRequest {
			t.Errorf("authorize %q = %d %q, want 400", target, r.status, r.location)
		}
		if target == "" {
			continue
		}
		if r := anon.get("/login" + q); r.status != http.StatusBadRequest {
			t.Errorf("login %q = %d %q, want 400", target, r.status, r.location)
		}
	}
}

func TestVertoAccessForm(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	root := as(t, ts.URL, 1, "root")
	path := "/workspaces/acme/apps/web/environments/prod/access"
	if r := root.post(path, url.Values{"provider": {"verto_access"}, "required_permission": {"settings:audit_read"}}); r.status != http.StatusBadRequest {
		t.Errorf("non-project permission = %d, want 400", r.status)
	}
	// Verto wires Traefik itself: with no agent to confirm it, nothing is saved
	// and the environment is not reported as protected. Mark the seeded pending
	// deploy finished so the offline-agent check runs instead of the in-flight guard.
	d, _ := deploy.ParseUUID(f.deployX)
	if err := q.UpdateDeployState(context.Background(), store.UpdateDeployStateParams{ID: d, State: "done"}); err != nil {
		t.Fatal(err)
	}
	if r := root.post(path, url.Values{"provider": {"verto_access"}, "required_permission": {"project:pod_logs_read"}}); r.status != http.StatusBadGateway || !strings.Contains(r.body, "nothing was changed") {
		t.Fatalf("auto without an agent = %d %s", r.status, r.body)
	}
	if p, err := q.GetAccessPolicyForEnvironment(context.Background(), f.envX.ID); err == nil {
		t.Fatalf("policy saved without the proxy being wired: %+v", p)
	}
	if r := root.post(path, url.Values{"provider": {"verto_access"}, "required_permission": {"project:pod_logs_read"}, "proxy_mode": {"manual"}}); r.status != http.StatusSeeOther {
		t.Fatalf("save = %d %s", r.status, r.body)
	}
	p, err := q.GetAccessPolicyForEnvironment(context.Background(), f.envX.ID)
	if err != nil || p.Provider != "verto_access" || p.RequiredPermission != "project:pod_logs_read" || p.ProxyMode != "manual" {
		t.Errorf("policy = %+v, %v", p, err)
	}
	body := root.get(path).body
	for _, want := range []string{"forwardAuth", "auth_request", "https://verto.example.com/api/access/verify", webHost} {
		if !strings.Contains(body, want) {
			t.Errorf("access page lacks %q", want)
		}
	}
}
