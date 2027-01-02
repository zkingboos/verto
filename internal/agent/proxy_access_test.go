package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
)

// fakeKubectl is a tiny cluster: state lives in files under dir. It answers
// only the calls proxyAccess makes and fails loudly on anything else.
const fakeKubectl = `#!/bin/bash
d="$FAKE_CLUSTER"
args="$*"
case "$args" in
  "get crd middlewares.traefik.io -o name")
    [ -f "$d/crd" ] && { echo customresourcedefinition/middlewares.traefik.io; exit 0; }
    echo 'Error from server (NotFound): customresourcedefinitions "middlewares.traefik.io" not found'; exit 1;;
  "get ingress "*"--ignore-not-found -o name")
    [ -f "$d/ingress" ] && echo ingress.networking.k8s.io/x; exit 0;;
  "get ingress "*"--ignore-not-found -o jsonpath={.metadata.labels"*)
    [ -f "$d/ingress.label" ] && cat "$d/ingress.label"; exit 0;;
  "get ingress "*"-o jsonpath={.metadata.annotations"*)
    [ -f "$d/ingress.annot" ] && cat "$d/ingress.annot"; exit 0;;
  "annotate ingress "*)
    last="${@: -1}"
    if [[ "$last" == *- ]]; then rm -f "$d/ingress.annot"; else printf '%s' "${last#*=}" > "$d/ingress.annot"; fi
    [ -f "$d/forbid-annotate" ] && { echo 'Error: ingresses is forbidden: User cannot patch'; exit 1; }
    exit 0;;
  "apply -n "*)
    cat > "$d/middleware"; exit 0;;
  "get middlewares.traefik.io verto-access "*)
    [ -f "$d/middleware" ] && grep -q 'managed-by: verto' "$d/middleware" && printf verto; exit 0;;
  "delete middlewares.traefik.io verto-access "*)
    rm -f "$d/middleware"; exit 0;;
esac
echo "unexpected kubectl call: $args" >&2; exit 2
`

func fakeCluster(t *testing.T) (*Agent, string) {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(fakeKubectl), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLUSTER", dir)
	return New(config.Config{Cluster: "c"}), dir
}

func touch(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(dir, name string) string {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return string(b)
}

func enable(ns string) agentrpc.ProxyAccessPayload {
	return agentrpc.ProxyAccessPayload{Namespace: ns, Ingress: "verto-web-prod", Enabled: true,
		VerifyAddress: "https://verto.example.com" + access.VerifyPath}
}

func TestProxyAccessEnableThenDisable(t *testing.T) {
	a, dir := fakeCluster(t)
	touch(t, dir, "crd", "")
	touch(t, dir, "ingress", "")
	touch(t, dir, "ingress.label", "verto")

	res, err := a.proxyAccess(context.Background(), enable("acme-web-prod"))
	if err != nil || !res.Applied {
		t.Fatalf("enable: %+v, %v", res, err)
	}
	if got := read(dir, "ingress.annot"); got != "acme-web-prod-verto-access@kubernetescrd" {
		t.Fatalf("annotation = %q", got)
	}
	if mw := read(dir, "middleware"); !strings.Contains(mw, "https://verto.example.com/api/access/verify") || !strings.Contains(mw, "namespace: acme-web-prod") {
		t.Fatalf("middleware = %s", mw)
	}
	// Idempotent.
	if _, err := a.proxyAccess(context.Background(), enable("acme-web-prod")); err != nil || read(dir, "ingress.annot") != "acme-web-prod-verto-access@kubernetescrd" {
		t.Fatalf("second enable: %v annot=%q", err, read(dir, "ingress.annot"))
	}

	p := enable("acme-web-prod")
	p.Enabled, p.VerifyAddress = false, ""
	res, err = a.proxyAccess(context.Background(), p)
	if err != nil || !res.Applied {
		t.Fatalf("disable: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ingress.annot")); err == nil {
		t.Errorf("annotation still set: %q", read(dir, "ingress.annot"))
	}
	if _, err := os.Stat(filepath.Join(dir, "middleware")); err == nil {
		t.Error("middleware not deleted")
	}
}

func TestProxyAccessKeepsOtherMiddlewares(t *testing.T) {
	a, dir := fakeCluster(t)
	touch(t, dir, "crd", "")
	touch(t, dir, "ingress", "")
	touch(t, dir, "ingress.label", "verto")
	touch(t, dir, "ingress.annot", "compress@kubernetescrd")
	if _, err := a.proxyAccess(context.Background(), enable("ns")); err != nil {
		t.Fatal(err)
	}
	if got := read(dir, "ingress.annot"); got != "compress@kubernetescrd,ns-verto-access@kubernetescrd" {
		t.Fatalf("annotation = %q", got)
	}
	p := enable("ns")
	p.Enabled, p.VerifyAddress = false, ""
	if _, err := a.proxyAccess(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := read(dir, "ingress.annot"); got != "compress@kubernetescrd" {
		t.Fatalf("annotation after disable = %q", got)
	}
}

func TestProxyAccessFailsClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("no Traefik CRD", func(t *testing.T) {
		a, dir := fakeCluster(t)
		touch(t, dir, "ingress", "")
		touch(t, dir, "ingress.label", "verto")
		_, err := a.proxyAccess(ctx, enable("ns"))
		if err == nil || !strings.Contains(err.Error(), "Traefik") {
			t.Fatalf("err = %v", err)
		}
		if _, e := os.Stat(filepath.Join(dir, "middleware")); e == nil {
			t.Error("middleware created without Traefik")
		}
	})

	t.Run("ingress not managed by Verto", func(t *testing.T) {
		a, dir := fakeCluster(t)
		touch(t, dir, "crd", "")
		touch(t, dir, "ingress", "")
		_, err := a.proxyAccess(ctx, enable("ns"))
		if err == nil || !strings.Contains(err.Error(), "not managed by Verto") {
			t.Fatalf("err = %v", err)
		}
		if _, e := os.Stat(filepath.Join(dir, "ingress.annot")); e == nil {
			t.Error("foreign ingress was annotated")
		}
	})

	t.Run("cluster refuses the annotation", func(t *testing.T) {
		a, dir := fakeCluster(t)
		touch(t, dir, "crd", "")
		touch(t, dir, "ingress", "")
		touch(t, dir, "ingress.label", "verto")
		touch(t, dir, "forbid-annotate", "")
		_, err := a.proxyAccess(ctx, enable("ns"))
		if err == nil || !strings.Contains(err.Error(), "agent-rbac.yaml") {
			t.Fatalf("err = %v, want an RBAC hint", err)
		}
	})

	t.Run("no ingress yet is not reported as applied", func(t *testing.T) {
		a, dir := fakeCluster(t)
		touch(t, dir, "crd", "")
		res, err := a.proxyAccess(ctx, enable("ns"))
		if err != nil || res.Applied || res.Detail == "" {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
	})

	t.Run("hostile names", func(t *testing.T) {
		a, _ := fakeCluster(t)
		for _, p := range []agentrpc.ProxyAccessPayload{
			{Namespace: "--all-namespaces", Ingress: "x", Enabled: true},
			{Namespace: "ns", Ingress: "a b", Enabled: true},
			{Namespace: "", Ingress: "x"},
		} {
			if _, err := a.proxyAccess(ctx, p); err == nil {
				t.Errorf("accepted %+v", p)
			}
		}
		bad := enable("ns")
		bad.VerifyAddress = "https://u:p@verto.example.com" + access.VerifyPath
		if _, err := a.proxyAccess(ctx, bad); err == nil {
			t.Error("accepted credentials in the verify address")
		}
	})

	t.Run("leaves a foreign Middleware alone", func(t *testing.T) {
		a, dir := fakeCluster(t)
		touch(t, dir, "crd", "")
		touch(t, dir, "middleware", "metadata: {name: verto-access}") // no managed-by label
		p := enable("ns")
		p.Enabled, p.VerifyAddress = false, ""
		if _, err := a.proxyAccess(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, e := os.Stat(filepath.Join(dir, "middleware")); e != nil {
			t.Error("foreign middleware deleted")
		}
	})
}
