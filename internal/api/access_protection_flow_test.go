package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// Deploys of an environment in Verto Access mode carry the Traefik Middleware
// and the Ingress annotation that references it; without them the Ingress
// would be public. Every way it cannot be wired must publish no Ingress.
func TestDeployWiresVertoAccessIntoIngress(t *testing.T) {
	q, _ := governanceDB(t)
	f := seedGovernance(t, q)
	ctx := context.Background()
	version := "v0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{Cluster: "dev-a", AgentTokenHash: deploy.HashToken("vt_prot_agent"), Version: &version}); err != nil {
		t.Fatal(err)
	}
	var ts *httptest.Server
	_, ts = governanceServer(t, q, envAuthConfig(multiGitHub(t, nil)))

	poll := func() deploy.Job {
		t.Helper()
		// Queue another deploy of env X, then claim it as the agent.
		if _, err := q.CreateDeploy(ctx, store.CreateDeployParams{AppID: f.appX.ID, EnvironmentID: f.envX.ID, Sha: "feedc0de1", Image: "img"}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			req := mustReq(t, http.MethodPost, ts.URL+"/api/agent/poll", strings.NewReader(`{"cluster":"dev-a"}`))
			req.Header.Set("Authorization", "Bearer vt_prot_agent")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode == http.StatusOK {
				var job deploy.Job
				if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if job.App == "web" {
					return job
				}
				continue // the seed's own pending deploys
			}
			resp.Body.Close()
		}
		t.Fatal("no job for env X")
		return deploy.Job{}
	}
	manifest := func(job deploy.Job, name string) string {
		for _, m := range job.Manifests {
			if m.Name == name {
				return m.Content
			}
		}
		return ""
	}
	setPolicy := func(provider, mode string) {
		t.Helper()
		if _, err := q.UpsertAccessPolicy(ctx, store.UpsertAccessPolicyParams{EnvironmentID: f.envX.ID, Provider: provider, RequiredPermission: "project:read"}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.SetAccessPolicyProxy(ctx, store.SetAccessPolicyProxyParams{EnvironmentID: f.envX.ID, ProxyMode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	envHex := deploy.UUIDString(f.envX.ID)
	ref := "traefik.ingress.kubernetes.io/router.middlewares: acme-web-verto-access-" + envHex + "@kubernetescrd"

	// No policy, and public: nothing added.
	job := poll()
	if manifest(job, "verto-ingress.yaml") == "" || manifest(job, "verto-access-middleware.yaml") != "" {
		t.Fatalf("plain deploy: %+v", job.Manifests)
	}
	setPolicy("public", "auto")
	job = poll()
	if strings.Contains(manifest(job, "verto-ingress.yaml"), "router.middlewares") || manifest(job, "verto-access-middleware.yaml") != "" {
		t.Fatal("public environment got a middleware")
	}

	// Verto Access, wired by Verto: Middleware first, then the annotated Ingress.
	setPolicy("verto_access", "auto")
	job = poll()
	ing, mw := manifest(job, "verto-ingress.yaml"), manifest(job, "verto-access-middleware.yaml")
	if !strings.Contains(ing, ref) {
		t.Fatalf("ingress is not annotated:\n%s", ing)
	}
	for _, want := range []string{"kind: Middleware", "namespace: acme-web", "name: verto-access-" + envHex, "verto.dev/environment: " + envHex, "address: https://verto.example.com/api/access/verify", "trustForwardHeader: false"} {
		if !strings.Contains(mw, want) {
			t.Errorf("middleware missing %q:\n%s", want, mw)
		}
	}
	var order []string
	for _, m := range job.Manifests {
		if m.Name == "verto-access-middleware.yaml" || m.Name == "verto-ingress.yaml" {
			order = append(order, m.Name)
		}
	}
	if strings.Join(order, ",") != "verto-access-middleware.yaml,verto-ingress.yaml" {
		t.Errorf("apply order = %v; the Middleware must exist before the Ingress references it", order)
	}

	// Every Ingress carries its environment, protected or not: the agent uses
	// it to refuse overwriting another environment's.
	if !strings.Contains(ing, "verto.dev/environment: "+envHex) {
		t.Errorf("ingress lacks the environment label:\n%s", ing)
	}

	// TLS ends before Traefik: the Middleware says so.
	if _, err := q.SetAccessPolicyProxy(ctx, store.SetAccessPolicyProxyParams{EnvironmentID: f.envX.ID, ProxyMode: "auto", ForceHttps: true}); err != nil {
		t.Fatal(err)
	}
	job = poll()
	if mw := manifest(job, "verto-access-middleware.yaml"); !strings.Contains(mw, "/api/access/verify?scheme=https") {
		t.Errorf("force_https not in the middleware address:\n%s", mw)
	}
	setPolicy("verto_access", "auto")

	// The owner wires the proxy: Verto adds nothing.
	setPolicy("verto_access", "manual")
	job = poll()
	if strings.Contains(manifest(job, "verto-ingress.yaml"), "router.middlewares") || manifest(job, "verto-access-middleware.yaml") != "" {
		t.Fatal("manual proxy mode still got a middleware")
	}

	// Verto Access on but sign-in is gone: fail closed, no Ingress at all.
	setPolicy("verto_access", "auto")
	// A public URL that is not a URL breaks the verify address.
	bad := envAuthConfig(multiGitHub(t, nil))
	bad.PublicURL = "not a url"
	_, ts = governanceServer(t, q, bad)
	job = poll()
	if manifest(job, "verto-ingress.yaml") != "" {
		t.Fatalf("Verto Access could not be wired yet an Ingress was published:\n%s", manifest(job, "verto-ingress.yaml"))
	}
}
