package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
)

const ing = "verto-web-prod"

func enable(ns, env string) agentrpc.ProxyAccessPayload {
	return agentrpc.ProxyAccessPayload{EnvironmentID: env, Namespace: ns, Ingress: ing, Enabled: true,
		VerifyAddress: "https://verto.example.com" + access.VerifyPath, Hosts: []string{"web.apps.example.com"}}
}

func disable(ns, env string) agentrpc.ProxyAccessPayload {
	return agentrpc.ProxyAccessPayload{EnvironmentID: env, Namespace: ns, Ingress: ing}
}

func ownLabels(env string) map[string]any {
	return map[string]any{access.ManagedByLabel: access.ManagedByValue, access.EnvLabel: env}
}

func ref(ns, env string) string { return access.MiddlewareRef(ns, env) }

func TestProxyAccessEnableThenDisable(t *testing.T) {
	c := newCluster(t)
	c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")

	res, err := c.a.proxyAccess(context.Background(), enable("ns", testEnv))
	if err != nil || !res.Applied {
		t.Fatalf("enable: %+v, %v", res, err)
	}
	if got := c.annotation("ns", ing); got != ref("ns", testEnv) {
		t.Fatalf("annotation = %q", got)
	}
	if !c.has("middleware", "ns", access.MiddlewareName(testEnv)) {
		t.Fatal("per-environment middleware missing")
	}
	if _, err := c.a.proxyAccess(context.Background(), enable("ns", testEnv)); err != nil || c.annotation("ns", ing) != ref("ns", testEnv) {
		t.Fatalf("second enable: %v annot=%q", err, c.annotation("ns", ing))
	}
	res, err = c.a.proxyAccess(context.Background(), disable("ns", testEnv))
	if err != nil || !res.Applied {
		t.Fatalf("disable: %+v, %v", res, err)
	}
	if got := c.annotation("ns", ing); got != "" {
		t.Errorf("annotation still set: %q", got)
	}
	if c.has("middleware", "ns", access.MiddlewareName(testEnv)) {
		t.Error("middleware not deleted")
	}
}

func TestProxyAccessKeepsOtherMiddlewares(t *testing.T) {
	c := newCluster(t)
	c.put("ingress", "ns", ing, ownLabels(testEnv), map[string]any{access.MiddlewaresAnnotation: "compress@kubernetescrd"}, "web.apps.example.com")
	if _, err := c.a.proxyAccess(context.Background(), enable("ns", testEnv)); err != nil {
		t.Fatal(err)
	}
	if got := c.annotation("ns", ing); got != "compress@kubernetescrd,"+ref("ns", testEnv) {
		t.Fatalf("annotation = %q", got)
	}
	if _, err := c.a.proxyAccess(context.Background(), disable("ns", testEnv)); err != nil {
		t.Fatal(err)
	}
	if got := c.annotation("ns", ing); got != "compress@kubernetescrd" {
		t.Fatalf("annotation after disable = %q", got)
	}
}

// Finding: another workspace points an environment at this namespace with the
// same app and environment names. Its commands must change nothing here.
func TestProxyAccessRefusesAnotherEnvironmentsObjects(t *testing.T) {
	ctx := context.Background()
	victim := ref("shared", otherEnv)
	setup := func() *cluster {
		c := newCluster(t)
		c.put("ingress", "shared", ing, ownLabels(otherEnv), map[string]any{access.MiddlewaresAnnotation: victim}, "web.apps.example.com")
		mw, _ := access.BuildMiddleware("shared", otherEnv, "https://verto.example.com"+access.VerifyPath, false)
		c.applyMiddleware(mw)
		return c
	}
	for name, p := range map[string]agentrpc.ProxyAccessPayload{
		"enable":  enable("shared", testEnv),
		"disable": disable("shared", testEnv),
	} {
		t.Run(name, func(t *testing.T) {
			c := setup()
			if _, err := c.a.proxyAccess(ctx, p); err == nil || !strings.Contains(err.Error(), "another environment") {
				t.Fatalf("err = %v, want a refusal", err)
			}
			if got := c.annotation("shared", ing); got != victim {
				t.Errorf("victim's annotation changed to %q", got)
			}
			if !c.has("middleware", "shared", access.MiddlewareName(otherEnv)) {
				t.Error("victim's middleware deleted")
			}
			if c.has("middleware", "shared", access.MiddlewareName(testEnv)) {
				t.Error("attacker's middleware created next to the victim's ingress")
			}
		})
	}
}

func TestProxyAccessRefusesUnlabeledIngress(t *testing.T) {
	c := newCluster(t)
	// Created by an older Verto (managed-by only) or by someone else.
	c.put("ingress", "ns", ing, map[string]any{access.ManagedByLabel: access.ManagedByValue}, nil, "web.apps.example.com")
	_, err := c.a.proxyAccess(context.Background(), enable("ns", testEnv))
	if err == nil || !strings.Contains(err.Error(), "not labeled for this environment") {
		t.Fatalf("err = %v", err)
	}
	if c.annotation("ns", ing) != "" {
		t.Error("unlabeled ingress was annotated")
	}
}

// Finding: two environments of one namespace; disabling one must not take the
// other's protected Ingress down.
func TestProxyAccessSharedNamespaceIsolation(t *testing.T) {
	c := newCluster(t)
	c.put("ingress", "shared", "verto-web-prod", ownLabels(testEnv), nil, "web.apps.example.com")
	c.put("ingress", "shared", "verto-api-prod", ownLabels(otherEnv), nil, "api.apps.example.com")
	a := enable("shared", testEnv)
	b := enable("shared", otherEnv)
	b.Ingress, b.Hosts = "verto-api-prod", []string{"api.apps.example.com"}
	for _, p := range []agentrpc.ProxyAccessPayload{a, b} {
		if _, err := c.a.proxyAccess(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	off := disable("shared", testEnv)
	if _, err := c.a.proxyAccess(context.Background(), off); err != nil {
		t.Fatal(err)
	}
	if !c.has("middleware", "shared", access.MiddlewareName(otherEnv)) || c.annotation("shared", "verto-api-prod") != ref("shared", otherEnv) {
		t.Fatal("disabling one environment broke its neighbour in the same namespace")
	}
	if c.has("middleware", "shared", access.MiddlewareName(testEnv)) {
		t.Error("own middleware not removed")
	}
}

func TestProxyAccessRefusesForeignMiddleware(t *testing.T) {
	c := newCluster(t)
	c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
	c.put("middleware", "ns", access.MiddlewareName(testEnv), map[string]any{"owner": "someone"}, nil)
	if _, err := c.a.proxyAccess(context.Background(), enable("ns", testEnv)); err == nil {
		t.Fatal("applied over a Middleware Verto does not own")
	}
	if c.annotation("ns", ing) != "" {
		t.Error("ingress annotated although the Middleware is foreign")
	}
	// And disable leaves it alone.
	if _, err := c.a.proxyAccess(context.Background(), disable("ns", testEnv)); err != nil {
		t.Fatal(err)
	}
	if !c.has("middleware", "ns", access.MiddlewareName(testEnv)) {
		t.Error("foreign middleware deleted")
	}
}

// Finding: another router for the same host serves the app unprotected.
func TestProxyAccessRefusesCompetingRouters(t *testing.T) {
	ctx := context.Background()
	t.Run("unprotected ingress for the same host", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		c.put("ingress", "other", "manual", nil, nil, "Web.Apps.Example.com")
		_, err := c.a.proxyAccess(ctx, enable("ns", testEnv))
		if err == nil || !strings.Contains(err.Error(), "other/manual") {
			t.Fatalf("err = %v", err)
		}
		if c.annotation("ns", ing) != "" || c.has("middleware", "ns", access.MiddlewareName(testEnv)) {
			t.Error("changed the cluster despite a competing router")
		}
	})
	t.Run("ingressroute for the same host", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		c.edit(func(st *fakeState) {
			st.Objects["ingressroute"] = map[string]any{"x/ir": map[string]any{
				"metadata": map[string]any{"name": "ir", "namespace": "x"},
				"spec":     map[string]any{"routes": []any{map[string]any{"match": "Host(`web.apps.example.com`) && PathPrefix(`/`)"}}},
			}}
		})
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err == nil || !strings.Contains(err.Error(), "ingressroute x/ir") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("another environment's protected ingress is fine", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		c.put("ingress", "other", "verto-other", ownLabels(otherEnv),
			map[string]any{access.MiddlewaresAnnotation: ref("other", otherEnv)}, "web.apps.example.com")
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a Verto-labeled ingress without the middleware is still a bypass", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		c.put("ingress", "other", "verto-other", ownLabels(otherEnv), nil, "web.apps.example.com")
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err == nil {
			t.Fatal("accepted an unprotected Verto ingress for the same host")
		}
	})
	t.Run("no IngressRoute CRD is not an error", func(t *testing.T) {
		c := newCluster(t)
		c.edit(func(st *fakeState) { st.NoIRCRD = true })
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestProxyAccessFailsClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("no Traefik CRD", func(t *testing.T) {
		c := newCluster(t)
		c.edit(func(st *fakeState) { st.CRD = false })
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err == nil || !strings.Contains(err.Error(), "Traefik") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("cluster refuses the annotation", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		c.edit(func(st *fakeState) { st.Forbid["annotate"] = true })
		if _, err := c.a.proxyAccess(ctx, enable("ns", testEnv)); err == nil || !strings.Contains(err.Error(), "agent-rbac.yaml") {
			t.Fatalf("err = %v, want an RBAC hint", err)
		}
	})
	t.Run("no ingress yet is not reported as applied", func(t *testing.T) {
		c := newCluster(t)
		res, err := c.a.proxyAccess(ctx, enable("ns", testEnv))
		if err != nil || res.Applied || res.Detail == "" {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("hostile input", func(t *testing.T) {
		c := newCluster(t)
		for _, p := range []agentrpc.ProxyAccessPayload{
			{Namespace: "--all-namespaces", Ingress: "x", EnvironmentID: testEnv, Enabled: true},
			{Namespace: "ns", Ingress: "a b", EnvironmentID: testEnv, Enabled: true},
			{Namespace: "ns", Ingress: "x", EnvironmentID: "not-an-id"},
			{Namespace: "ns", Ingress: "x", EnvironmentID: ""},
			{Namespace: "ns", Ingress: "x", EnvironmentID: "0123456789ABCDEF0123456789abcdef"},
		} {
			if _, err := c.a.proxyAccess(ctx, p); err == nil {
				t.Errorf("accepted %+v", p)
			}
		}
		bad := enable("ns", testEnv)
		bad.VerifyAddress = "https://u:p@verto.example.com" + access.VerifyPath
		if _, err := c.a.proxyAccess(ctx, bad); err == nil {
			t.Error("accepted credentials in the verify address")
		}
		noHosts := enable("ns", testEnv)
		noHosts.Hosts = nil
		if _, err := c.a.proxyAccess(ctx, noHosts); err == nil {
			t.Error("accepted a command without hostnames")
		}
	})
}

func TestProxyAccessForceHTTPSReachesTheMiddleware(t *testing.T) {
	c := newCluster(t)
	c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
	p := enable("ns", testEnv)
	p.ForceHTTPS = true
	if _, err := c.a.proxyAccess(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	mw, _ := c.state().Objects["middleware"]["ns/"+access.MiddlewareName(testEnv)].(map[string]any)
	addr := mw["spec"].(map[string]any)["forwardAuth"].(map[string]any)["address"]
	if addr != "https://verto.example.com/api/access/verify?scheme=https" {
		t.Fatalf("address = %v", addr)
	}
}

// The deploy applies the Ingress Verto generated. It must not replace another
// environment's, and must keep middlewares someone else put on its own.
func TestPrepareManifest(t *testing.T) {
	ctx := context.Background()
	gen := func(env string, annotated bool) string {
		var ann map[string]string
		if annotated {
			ann = access.IngressAnnotations("ns", env)
		}
		y, err := deploy.BuildIngressAnnotated("ns", "web", "prod", "svc", 80,
			[]deploy.IngressHost{{Host: "web.apps.example.com", Paths: []string{"/"}}}, ann, map[string]string{access.EnvLabel: env})
		if err != nil {
			t.Fatal(err)
		}
		return y
	}

	t.Run("refuses to overwrite another environment's ingress", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(otherEnv), map[string]any{access.MiddlewaresAnnotation: ref("ns", otherEnv)}, "web.apps.example.com")
		_, err := c.a.prepareManifest(ctx, "ns", gen(testEnv, true))
		if err == nil || !strings.Contains(err.Error(), "another environment") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("refuses another environment's middleware", func(t *testing.T) {
		c := newCluster(t)
		c.put("middleware", "ns", access.MiddlewareName(testEnv), ownLabels(otherEnv), nil)
		mw, _ := access.BuildMiddleware("ns", testEnv, "https://v.example.com"+access.VerifyPath, false)
		if _, err := c.a.prepareManifest(ctx, "ns", mw); err == nil {
			t.Fatal("overwrote a foreign Middleware")
		}
	})
	t.Run("keeps middlewares added by others on redeploy", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, ownLabels(testEnv), map[string]any{access.MiddlewaresAnnotation: "user-mw@kubernetescrd," + ref("ns", testEnv)}, "web.apps.example.com")
		out, err := c.a.prepareManifest(ctx, "ns", gen(testEnv, true))
		if err != nil {
			t.Fatal(err)
		}
		want := access.MiddlewaresAnnotation + ": user-mw@kubernetescrd," + ref("ns", testEnv)
		if !strings.Contains(out, want) {
			t.Fatalf("user middleware dropped:\n%s", out)
		}
	})
	t.Run("first deploy and unprotected deploys are untouched", func(t *testing.T) {
		c := newCluster(t)
		m := gen(testEnv, true)
		if out, err := c.a.prepareManifest(ctx, "ns", m); err != nil || out != m {
			t.Fatalf("first deploy changed: %v\n%s", err, out)
		}
		c.put("ingress", "ns", ing, ownLabels(testEnv), nil, "web.apps.example.com")
		m = gen(testEnv, false)
		if out, err := c.a.prepareManifest(ctx, "ns", m); err != nil || out != m {
			t.Fatalf("unprotected deploy changed: %v", err)
		}
	})
	t.Run("a legacy unlabeled ingress is adopted by the next deploy", func(t *testing.T) {
		c := newCluster(t)
		c.put("ingress", "ns", ing, map[string]any{access.ManagedByLabel: access.ManagedByValue}, nil, "web.apps.example.com")
		if _, err := c.a.prepareManifest(ctx, "ns", gen(testEnv, true)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("other manifests are left alone", func(t *testing.T) {
		c := newCluster(t)
		m := "apiVersion: v1\nkind: Service\nmetadata: {name: api}\n"
		if out, err := c.a.prepareManifest(ctx, "ns", m); err != nil || out != m {
			t.Fatalf("changed: %v", err)
		}
	})
}

func (c *cluster) applyMiddleware(manifest string) {
	c.t.Helper()
	if err := c.a.applyManifest(context.Background(), "shared", manifest); err != nil {
		c.t.Fatal(err)
	}
}
