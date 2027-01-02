package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

func agentPost(t *testing.T, base, path, token, body string) *http.Response {
	t.Helper()
	req := mustReq(t, http.MethodPost, base+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func withAgent(t *testing.T, q *store.Queries) {
	t.Helper()
	v := "v0"
	if _, err := q.UpsertAgent(context.Background(), store.UpsertAgentParams{Cluster: "dev-a", AgentTokenHash: deploy.HashToken("vt_rec_agent"), Version: &v}); err != nil {
		t.Fatal(err)
	}
}

func setProxy(t *testing.T, q *store.Queries, env store.Environment, provider, mode string) {
	t.Helper()
	protect(t, q, env, provider, "project:read")
	if _, err := q.SetAccessPolicyProxy(context.Background(), store.SetAccessPolicyProxyParams{EnvironmentID: env.ID, ProxyMode: mode}); err != nil {
		t.Fatal(err)
	}
}

// A deploy built before Verto Access was switched on can leave an
// unprotected Ingress. When any deploy ends the central re-asks the agent to
// wire the environment, and records the outcome, so the page never claims
// protection that the cluster does not have.
func TestDeployFinishReconcilesAccess(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	withAgent(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	ctx := context.Background()
	finish := func(stage string) {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"deploy_id": f.deployX, "stage": stage, "detail": ""})
		if r := agentPost(t, ts.URL, "/api/agent/events", "vt_rec_agent", string(b)); r.StatusCode != http.StatusAccepted {
			t.Fatalf("events: %d", r.StatusCode)
		}
	}
	queued := func() (agentrpc.ProxyAccessPayload, store.AgentCommand, bool) {
		cmd, err := q.ClaimNextAgentCommand(ctx, "dev-a")
		if err != nil {
			return agentrpc.ProxyAccessPayload{}, cmd, false
		}
		var p agentrpc.ProxyAccessPayload
		if err := json.Unmarshal(cmd.Payload, &p); err != nil || cmd.Kind != agentrpc.KindProxyAccess {
			t.Fatalf("unexpected command %s %s", cmd.Kind, cmd.Payload)
		}
		return p, cmd, true
	}

	// Public, manual: nothing to reconcile.
	finish("done")
	if _, _, ok := queued(); ok {
		t.Fatal("reconciled a public environment")
	}
	setProxy(t, q, f.envX, "verto_access", "manual")
	finish("done")
	if _, _, ok := queued(); ok {
		t.Fatal("reconciled an environment the owner wires by hand")
	}

	// Verto wires it: a failed deploy may also have applied the Ingress.
	setProxy(t, q, f.envX, "verto_access", "auto")
	finish("failed")
	p, cmd, ok := queued()
	if !ok {
		t.Fatal("no proxy_access command after the deploy finished")
	}
	if !p.Enabled || p.EnvironmentID != uuidString(f.envX.ID) || p.Namespace != "acme-web" || p.Ingress != "verto-web-prod" ||
		len(p.Hosts) == 0 || p.Hosts[0] != "web-prod-dev-a.apps.example.com" || !strings.HasSuffix(p.VerifyAddress, access.VerifyPath) {
		t.Fatalf("payload = %+v", p)
	}

	// The agent says it could not: the environment is marked NOT protected.
	complete := func(body string) {
		t.Helper()
		if r := agentPost(t, ts.URL, "/api/agent/commands/"+uuidString(cmd.ID)+"/result", "vt_rec_agent", body); r.StatusCode != http.StatusAccepted {
			t.Fatalf("result: %d", r.StatusCode)
		}
	}
	complete(`{"error":"another router also serves this environment's hostname"}`)
	pol, _ := q.GetAccessPolicyForEnvironment(ctx, f.envX.ID)
	if pol.EnforceError == "" || pol.EnforcedAt.Valid {
		t.Fatalf("policy after a failed enable = %+v", pol)
	}
	// And that it did: error cleared, confirmation time recorded.
	finish("done")
	_, cmd, _ = queued()
	complete(`{"result":{"applied":true}}`)
	pol, _ = q.GetAccessPolicyForEnvironment(ctx, f.envX.ID)
	if pol.EnforceError != "" || !pol.EnforcedAt.Valid {
		t.Fatalf("policy after a confirmed enable = %+v", pol)
	}
}

func TestEnableRefusedWhileADeployIsInFlight(t *testing.T) {
	for _, state := range []string{"pending", "claimed", "running"} {
		t.Run(state, func(t *testing.T) {
			q, _ := governanceDB(t)
			f := seedGovernance(t, q)
			withAgent(t, q)
			_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
			d, _ := deploy.ParseUUID(f.deployX)
			if err := q.UpdateDeployState(context.Background(), store.UpdateDeployStateParams{ID: d, State: state}); err != nil {
				t.Fatal(err)
			}
			r := as(t, ts.URL, 1, "root").post("/workspaces/acme/apps/web/environments/prod/access",
				url.Values{"provider": {"verto_access"}, "required_permission": {"project:read"}})
			if r.status != http.StatusConflict {
				t.Fatalf("enable during %s deploy = %d %s", state, r.status, r.body)
			}
			if _, err := q.GetAccessPolicyForEnvironment(context.Background(), f.envX.ID); err == nil {
				t.Fatalf("policy saved although a %s deploy exists", state)
			}
		})
	}
	t.Run("finished states do not count as in-flight", func(t *testing.T) {
		q, _ := governanceDB(t)
		f := seedGovernance(t, q)
		d, _ := deploy.ParseUUID(f.deployX)
		for _, state := range []string{"done", "failed", "superseded"} {
			if err := q.UpdateDeployState(context.Background(), store.UpdateDeployStateParams{ID: d, State: state}); err != nil {
				t.Fatal(err)
			}
			n, err := q.CountInFlightDeploysForEnvironment(context.Background(), f.envX.ID)
			if err != nil || n != 0 {
				t.Fatalf("state %s: count = %d, err = %v; want 0", state, n, err)
			}
		}
	})
}

// Behind a load balancer that ends TLS, Traefik reports http. The
// environment's own Middleware (address ...?scheme=https) keeps the return URL
// https and the cookie Secure; without it nothing changes.
func TestVerifyHonoursSchemeFromTheMiddleware(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	protect(t, q, f.envX, access.ProviderVerto, "project:read")
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	anon := newVisitor(t, ts.URL)
	plainHTTP := func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }
	forced := func(r *http.Request) {
		plainHTTP(r)
		r.URL.RawQuery = "scheme=https"
	}

	login := anon.verify(webHost, "/x", plainHTTP)
	if !strings.Contains(login.location, url.QueryEscape("http://"+webHost+"/x")) {
		t.Fatalf("without the parameter the return URL is the forwarded one: %q", login.location)
	}
	login = anon.verify(webHost, "/x", forced)
	if login.status != http.StatusFound || !strings.Contains(login.location, url.QueryEscape("https://"+webHost+"/x")) {
		t.Fatalf("with scheme=https: %d %q", login.status, login.location)
	}

	// The callback's cookie is Secure too.
	auth := as(t, ts.URL, 1, "root").get("/access/authorize?return_to=" + url.QueryEscape("https://"+webHost+"/x"))
	cb, _ := url.Parse(auth.location)
	r := anon.verify(webHost, cb.RequestURI(), forced)
	cookies := (&http.Response{Header: r.header}).Cookies()
	if r.status != http.StatusFound || len(cookies) != 1 || !cookies[0].Secure || !strings.HasPrefix(r.location, "https://") {
		t.Fatalf("callback behind TLS termination = %d %q %+v", r.status, r.location, cookies)
	}
}

func TestEnvironmentNamespaceMustBeADNSLabel(t *testing.T) {
	q, _ := governanceDB(t)
	seedGovernance(t, q)
	_, ts := governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))
	root := as(t, ts.URL, 1, "root")
	for _, ns := range []string{"Other NS", "--all-namespaces", "a/b", "UPPER", strings.Repeat("a", 64)} {
		for _, path := range []string{"/workspaces/acme/apps/web/environments/preview", "/workspaces/acme/apps/web/environments"} {
			if r := root.post(path, url.Values{"name": {"stage"}, "namespace": {ns}}); r.status != http.StatusBadRequest {
				t.Errorf("POST %s namespace %q = %d, want 400", path, ns, r.status)
			}
		}
	}
}
