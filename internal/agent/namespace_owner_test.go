package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
)

func TestCheckNamespaceOwner(t *testing.T) {
	cases := []struct {
		name, owner, ws string
		wantErr         bool
	}{
		{"unlabeled namespace is adoptable", "", "ws-1", false},
		{"same workspace", "ws-1", "ws-1", false},
		{"other workspace is refused", "ws-2", "ws-1", true},
	}
	for _, c := range cases {
		err := checkNamespaceOwner("ns", c.owner, c.ws)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}

const k3sNSManifests = `apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec:
  replicas: 0
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web, owner: %[1]s}}
    spec:
      containers:
        - {name: web, image: registry.example.com/%[1]s/web:1}
---
apiVersion: v1
kind: Service
metadata: {name: web}
spec:
  selector: {app: web}
  ports: [{port: 80}]
  selector: {app: %[1]s}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  rules:
    - host: %[1]s.apps.example.com
      http:
        paths:
          - {path: /, pathType: Prefix, backend: {service: {name: web, port: {number: 80}}}}
`

// TestK3sNamespaceOwnership runs against a real cluster (set
// VERTO_TEST_K3S_CONTEXT to a kubeconfig context, e.g. a k3d cluster).
// Workspace A deploys a Deployment, Service and Ingress into a namespace;
// workspace B then tries the same namespace with same-named objects and must
// be refused without touching anything A applied.
func TestK3sNamespaceOwnership(t *testing.T) {
	kctx := os.Getenv("VERTO_TEST_K3S_CONTEXT")
	if kctx == "" {
		t.Skip("VERTO_TEST_K3S_CONTEXT not set; skipping real-cluster check")
	}
	ns := fmt.Sprintf("verto-own-%d", time.Now().UnixNano()%1e9)
	kubectl := func(args ...string) (string, error) {
		out, err := exec.Command("kubectl", append([]string{"--context", kctx}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() { _, _ = kubectl("delete", "namespace", ns, "--wait=false") })

	central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer central.Close()
	a := New(config.Config{CentralURL: central.URL, AgentToken: "t", KubectlContext: kctx})

	job := func(ws string) deploy.Job {
		return deploy.Job{
			DeployID: "d-" + ws, App: "web", Env: "prod", Namespace: ns, WorkspaceID: ws, Sha: "abc1234",
			Image:     "registry.example.com/" + ws + "/web:1",
			Manifests: []deploy.Manifest{{Name: "all.yaml", Content: fmt.Sprintf(k3sNSManifests, ws)}},
		}
	}
	ctx := context.Background()

	if err := a.process(ctx, job("ws-a")); err != nil {
		t.Fatalf("workspace A deploy: %v", err)
	}
	snap := func() string {
		out, err := kubectl("-n", ns, "get", "deployment/web", "service/web", "ingress/web",
			"-o", "jsonpath={.items[*].metadata.name}{\"|\"}{.items[0].spec.template.spec.containers[0].image}{\"|\"}{.items[1].spec.selector.app}{\"|\"}{.items[2].spec.rules[0].host}")
		if err != nil {
			t.Fatalf("snapshot: %v: %s", err, out)
		}
		return out
	}
	before := snap()
	if !strings.Contains(before, "ws-a") {
		t.Fatalf("A's objects not applied: %s", before)
	}

	err := a.process(ctx, job("ws-b"))
	if err == nil || !strings.Contains(err.Error(), "another workspace") {
		t.Fatalf("workspace B into A's namespace: err = %v, want refusal", err)
	}
	if after := snap(); after != before {
		t.Fatalf("A's Deployment/Service/Ingress changed by B:\n before %s\n after  %s", before, after)
	}
	// the owner can still redeploy
	if err := a.process(ctx, job("ws-a")); err != nil {
		t.Fatalf("workspace A redeploy: %v", err)
	}
}
