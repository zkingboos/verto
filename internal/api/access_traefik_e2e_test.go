package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agent"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// End to end: the real central, the real agent (kubectl) and a real Traefik
// in a throwaway cluster. Skipped unless pointed at one:
//
//	VERTO_E2E_KUBECONFIG  kubeconfig of a disposable cluster with Traefik (k3s)
//	VERTO_E2E_TRAEFIK     host:port where that Traefik's web entrypoint listens
//	VERTO_E2E_HOST_IP     address of this machine as the cluster sees it
//
// It never uses the default kubeconfig: the agent's kubectl runs with this one.
func TestVertoAccessThroughRealTraefik(t *testing.T) {
	kubeconfig, traefikAddr, hostIP := os.Getenv("VERTO_E2E_KUBECONFIG"), os.Getenv("VERTO_E2E_TRAEFIK"), os.Getenv("VERTO_E2E_HOST_IP")
	if kubeconfig == "" || traefikAddr == "" || hostIP == "" {
		t.Skip("set VERTO_E2E_KUBECONFIG, VERTO_E2E_TRAEFIK and VERTO_E2E_HOST_IP to run against a disposable Traefik cluster")
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	kubectl := func(args ...string) string {
		out, err := exec.Command("kubectl", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	q, _ := governanceDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Central, reachable from the cluster's pods (Traefik calls it).
	recipeRoot := t.TempDir()
	write := func(name, content string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(recipeRoot, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(recipeRoot, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const whoami = "traefik/whoami:v1.10.3"
	write("deploy.yaml", "app: web\nimage: "+whoami+"\nmanifests: deploy/\n")
	write("deploy/app.yaml", `apiVersion: apps/v1
kind: Deployment
metadata: {name: whoami}
spec:
  replicas: 1
  selector: {matchLabels: {app: whoami}}
  template:
    metadata: {labels: {app: whoami}}
    spec:
      containers:
      - {name: whoami, image: `+whoami+`, ports: [{containerPort: 80}]}
---
apiVersion: v1
kind: Service
metadata: {name: whoami}
spec:
  selector: {app: whoami}
  ports: [{port: 80, targetPort: 80}]
`)
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	central := "http://" + net.JoinHostPort(hostIP, port)
	cfg := envAuthConfig(multiGitHub(t, nil))
	cfg.PublicURL = central
	cfg.RecipeRoot = recipeRoot
	cfg.PollHold = 500 * time.Millisecond
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: recipeRoot})
	ts := httptest.NewUnstartedServer(srv.Routes())
	ts.Listener = ln
	ts.Start()
	defer ts.Close()

	// Workspace acme/web/prod on cluster dev-a, a super admin, a developer
	// with project:read and a user with nothing.
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "dev-a", BaseDomain: "*.apps.example.com"})
	must(t, err)
	app, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: "web", Repo: "acme/web", RecipePath: "deploy.yaml", Image: whoami})
	must(t, err)
	env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "prod", Namespace: "acme-web", Mode: "auto"})
	must(t, err)
	host := deploy.EnvHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	root, err := q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 1, Login: "root"})
	must(t, err)
	must(t, q.SetUserSuperAdmin(ctx, store.SetUserSuperAdminParams{ID: root.ID, IsSuperAdmin: true}))
	must(t, q.UpsertSetting(ctx, store.UpsertSettingParams{Key: "setup_completed", Value: "true"}))
	dev, err := q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 2, Login: "dev"})
	must(t, err)
	grantProject(t, q, dev.ID, app.ID, "project:read")
	_, err = q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 3, Login: "eve"})
	must(t, err)
	version := "v0"
	_, err = q.UpsertAgent(ctx, store.UpsertAgentParams{Cluster: "dev-a", AgentTokenHash: deploy.HashToken("vt_e2e_agent"), Version: &version})
	must(t, err)

	ag := agent.New(config.Config{Cluster: "dev-a", CentralURL: central, AgentToken: "vt_e2e_agent"})
	go func() { _ = ag.Run(ctx) }()
	t.Cleanup(func() { exec.Command("kubectl", "delete", "namespace", "acme-web", "--wait=false").Run() })

	// Everything under *.apps.example.com resolves to the throwaway Traefik.
	browser := func() *http.Client {
		return &http.Client{
			Transport: &http.Transport{DialContext: func(c context.Context, n, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(c, n, traefikAddr)
			}},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       10 * time.Second,
		}
	}
	type res struct {
		status int
		loc    string
		body   string
		cookie *http.Cookie
	}
	call := func(c *http.Client, method, rawurl string, hdr map[string]string) res {
		t.Helper()
		req := mustReq(t, method, rawurl, nil)
		for k, v := range hdr {
			if strings.EqualFold(k, "Host") {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, rawurl, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		out := res{status: resp.StatusCode, loc: resp.Header.Get("Location"), body: string(b)}
		for _, ck := range resp.Cookies() {
			if ck.Name == "verto_access" {
				out.cookie = ck
			}
		}
		return out
	}
	site := "http://" + host + "/"
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for i := 0; i < 90; i++ {
			if cond() {
				return
			}
			time.Sleep(2 * time.Second)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	post := func(provider, proxy string) reply {
		t.Helper()
		// The test's Traefik listens on plain http, like a load balancer that
		// ended TLS: force_https keeps the sign-in on https regardless.
		form := url.Values{"provider": {provider}, "required_permission": {"project:read"}, "force_https": {"1"}}
		if proxy != "" {
			form.Set("proxy_mode", proxy)
		}
		return as(t, ts.URL, 1, "root").post("/workspaces/acme/apps/web/environments/prod/access", form)
	}

	// 1. Verto Access is chosen before the first deploy: no Ingress exists, so
	//    the agent has nothing to wire yet and the policy is saved.
	if r := post("verto_access", ""); r.status != http.StatusSeeOther {
		t.Fatalf("enable before first deploy: %d %s", r.status, r.body)
	}

	// 2. The first deploy creates Middleware + annotated Ingress in one go.
	if _, err := q.CreateDeploy(ctx, store.CreateDeployParams{AppID: app.ID, EnvironmentID: env.ID, Sha: "e2e0001", Image: whoami}); err != nil {
		t.Fatal(err)
	}
	c := browser()
	waitFor("the protected route", func() bool {
		r := call(c, "GET", site, nil)
		return r.status == http.StatusFound
	})
	t.Log("ingress annotations:", strings.TrimSpace(kubectl("-n", "acme-web", "get", "ingress", "-o", `jsonpath={.items[0].metadata.annotations}`)))
	mwName := "verto-access-" + deploy.UUIDString(env.ID)
	kubectl("-n", "acme-web", "get", "middlewares.traefik.io", mwName)
	kubectl("-n", "acme-web", "rollout", "status", "deployment/whoami", "--timeout=240s")

	// 3. Anonymous visitors are sent to the central's login, with a return_to
	//    that names exactly this host. Spoofed identity and host headers change nothing.
	anon := call(c, "GET", site+"secret?x=1", nil)
	if anon.status != http.StatusFound || !strings.HasPrefix(anon.loc, central+"/login?return_to=") ||
		!strings.Contains(anon.loc, url.QueryEscape("https://"+host+"/secret?x=1")) {
		t.Fatalf("anonymous: %d %q", anon.status, anon.loc)
	}
	for name, hdr := range map[string]map[string]string{
		"spoofed user":           {"X-Verto-User": "root"},
		"spoofed forwarded host": {"X-Forwarded-Host": "example.org"},
		"spoofed forwarded uri":  {"X-Forwarded-Uri": access.CallbackPath + "?ticket=x"},
	} {
		if r := call(c, "GET", site, hdr); r.status != http.StatusFound || strings.Contains(r.body, "Hostname") {
			t.Errorf("%s got through: %d %q", name, r.status, r.body)
		}
	}
	if r := call(c, "GET", site, map[string]string{"Cookie": "verto_access=forged.value"}); r.status != http.StatusFound {
		t.Errorf("forged cookie: %d", r.status)
	}
	if r := call(c, "POST", site, map[string]string{"Sec-Fetch-Mode": "cors"}); r.status != http.StatusUnauthorized {
		t.Errorf("non-navigation request: %d, want 401 instead of a login redirect", r.status)
	}

	// 4. The central signs dev in, hands a ticket to exactly this host, and the
	//    callback (answered through Traefik) sets a cookie for this host only.
	devSession := as(t, ts.URL, 2, "dev")
	// TLS ends before this Traefik, so the sign-in stays on https even though
	// Traefik itself sees http; the test's Traefik only speaks http, so the
	// callback is fetched over http.
	auth := devSession.get("/access/authorize?return_to=" + url.QueryEscape("https://"+host+"/secret?x=1"))
	if auth.status != http.StatusSeeOther || !strings.HasPrefix(auth.location, "https://"+host+"/.verto/access/callback?ticket=") {
		t.Fatalf("authorize: %d %q %s", auth.status, auth.location, auth.body)
	}
	auth.location = "http://" + strings.TrimPrefix(auth.location, "https://")
	cb := call(c, "GET", auth.location, nil)
	if cb.status != http.StatusFound || cb.loc != "https://"+host+"/secret?x=1" || cb.cookie == nil || !cb.cookie.HttpOnly || !cb.cookie.Secure {
		t.Fatalf("callback: %+v", cb)
	}
	if cb.cookie.Domain != "" {
		t.Errorf("cookie must be host-only, got Domain=%q", cb.cookie.Domain)
	}
	cookie := cb.cookie.Name + "=" + cb.cookie.Value
	// The ticket is single-use per hostname but never valid for another one.
	if r := call(c, "GET", "http://other-prod-dev-a.apps.example.com/.verto/access/callback?ticket="+url.QueryEscape(strings.SplitN(auth.location, "ticket=", 2)[1]), nil); r.status == http.StatusFound && r.cookie != nil {
		t.Errorf("ticket accepted on another hostname: %+v", r)
	}
	var ok res
	waitFor("the backend behind Traefik", func() bool { // Traefik picks up new endpoints a moment later
		ok = call(c, "GET", site, map[string]string{"Cookie": cookie, "X-Verto-User": "root"})
		return ok.status != http.StatusServiceUnavailable
	})
	if ok.status != http.StatusOK || !strings.Contains(ok.body, "X-Verto-User: dev") || strings.Contains(ok.body, "X-Verto-User: root") {
		t.Fatalf("signed in: %d\n%s", ok.status, ok.body)
	}
	if strings.Contains(ok.body, "verto_session") {
		t.Error("the central's session cookie reached the app")
	}

	// 5. A user without the permission is stopped at the central, and her
	//    cookie cannot be minted.
	if r := as(t, ts.URL, 3, "eve").get("/access/authorize?return_to=" + url.QueryEscape(site)); r.status != http.StatusForbidden {
		t.Errorf("eve authorize: %d", r.status)
	}
	// Open redirect: only hostnames of protected environments are accepted.
	for _, bad := range []string{"http://evil.example.com/", "//evil.example.com/", "http://" + host + "@evil.example.com/", "javascript:alert(1)"} {
		if r := devSession.get("/access/authorize?return_to=" + url.QueryEscape(bad)); r.status != http.StatusBadRequest {
			t.Errorf("return_to=%q: %d %q", bad, r.status, r.location)
		}
	}

	// 5b. Another router for the same hostname would serve the app without the
	//     check: enabling is refused and says where it is.
	kubectl("create", "ingress", "rogue", "-n", "default", "--rule="+host+"/*=whoami:80")
	if r := post("verto_access", ""); r.status != http.StatusBadGateway || !strings.Contains(r.body, "default/rogue") {
		t.Errorf("competing ingress: %d %s", r.status, r.body)
	}
	kubectl("delete", "ingress", "rogue", "-n", "default")

	// 5c. A member of another workspace points an environment with the same
	//     app and environment names at this namespace and tries to wire (or
	//     later unwire) the Middleware: refused, the victim stays protected.
	ws2, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "globex", Cluster: "dev-a", BaseDomain: "*.other.example.com"})
	must(t, err)
	app2, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws2.ID, Name: "web", Repo: "globex/web", RecipePath: "evil.yaml", Image: whoami})
	must(t, err)
	env2, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app2.ID, Name: "prod", Namespace: "acme-web", Mode: "auto"})
	must(t, err)
	victimAnnotation := func() string {
		return strings.TrimSpace(kubectl("-n", "acme-web", "get", "ingress", "verto-web-prod", "-o", `jsonpath={.metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.middlewares}`))
	}
	before := victimAnnotation()
	if before == "" {
		t.Fatal("victim ingress has no annotation before the attack")
	}
	attack := func(provider string) reply {
		return as(t, ts.URL, 1, "root").post("/workspaces/globex/apps/web/environments/prod/access",
			url.Values{"provider": {provider}, "required_permission": {"project:read"}})
	}
	if r := attack("verto_access"); r.status != http.StatusBadGateway || !strings.Contains(r.body, "another environment") {
		t.Errorf("colliding environment enable: %d %s", r.status, r.body)
	}
	if got := victimAnnotation(); got != before {
		t.Errorf("victim annotation %q -> %q", before, got)
	}
	// A deploy of the colliding environment goes through the same agent: its
	// Ingress must be refused. (Its Deployment and Service land in the shared
	// namespace; namespaces are free text, see the PR description.)
	write("evil.yaml", "app: web\nimage: "+whoami+"\nmanifests: evil/\n")
	write("evil/app.yaml", strings.Replace(read(t, filepath.Join(recipeRoot, "deploy/app.yaml")),
		"metadata: {name: whoami}\nspec:\n  replicas: 1", "metadata: {name: whoami, labels: {overwritten-by: globex}}\nspec:\n  replicas: 1", 1))
	d2, err := q.CreateDeploy(ctx, store.CreateDeployParams{AppID: app2.ID, EnvironmentID: env2.ID, Sha: "e2e0bad", Image: whoami})
	must(t, err)
	waitFor("the colliding deploy to fail", func() bool {
		d, err := q.GetDeploy(ctx, d2.ID)
		return err == nil && d.State == "failed"
	})
	if got := victimAnnotation(); got != before {
		t.Errorf("colliding deploy changed the victim's annotation: %q", got)
	}
	if out := kubectl("-n", "acme-web", "get", "ingress", "verto-web-prod", "-o", `jsonpath={.metadata.labels.verto\.dev/environment}`); strings.TrimSpace(out) != deploy.UUIDString(env.ID) {
		t.Errorf("victim ingress now belongs to %q", out)
	}
	t.Logf("victim Deployment labels after the colliding deploy: %s", strings.TrimSpace(kubectl("-n", "acme-web", "get", "deployment", "whoami", "-o", `jsonpath={.metadata.labels}`)))
	if r := call(c, "GET", site, nil); r.status != http.StatusFound {
		t.Errorf("victim no longer protected: %d", r.status)
	}

	// 6. Turning it off removes the wiring from the cluster, no redeploy.
	if r := post("public", ""); r.status != http.StatusSeeOther {
		t.Fatalf("disable: %d %s", r.status, r.body)
	}
	if out := kubectl("-n", "acme-web", "get", "ingress", "-o", `jsonpath={.items[0].metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.middlewares}`); strings.TrimSpace(out) != "" {
		t.Errorf("annotation still set: %q", out)
	}
	if out, err := exec.Command("kubectl", "-n", "acme-web", "get", "middlewares.traefik.io", mwName).CombinedOutput(); err == nil {
		t.Errorf("middleware still exists:\n%s", out)
	}
	waitFor("the public route", func() bool { return call(c, "GET", site, nil).status == http.StatusOK })

	// 7. Turning it on again wires the live Ingress with no redeploy either.
	if r := post("verto_access", ""); r.status != http.StatusSeeOther {
		t.Fatalf("re-enable: %d %s", r.status, r.body)
	}
	waitFor("the protected route again", func() bool { return call(c, "GET", site, nil).status == http.StatusFound })

	// 8. Fail closed: when the central cannot be reached Traefik does not let
	//    the request through.
	ts.CloseClientConnections()
	ts.Close()
	if r := call(c, "GET", site, map[string]string{"Cookie": cookie}); r.status == http.StatusOK {
		t.Fatalf("central down, yet the app answered:\n%s", r.body)
	} else {
		t.Logf("central down -> %d", r.status)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
