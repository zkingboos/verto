package deploy

import (
	"strings"
	"testing"
)

func TestEnvHostname(t *testing.T) {
	cases := []struct {
		base, app, env, cluster, want string
	}{
		{"*.acme.example.com", "api", "production", "c1", "api-production-c1.acme.example.com"},
		{".acme.example.com", "api", "staging", "c2", "api-staging-c2.acme.example.com"},
		{"acme.example.com", "web", "testing", "cluster-1", "web-testing-cluster-1.acme.example.com"},
		{"", "api", "dev", "c1", "api-dev-c1"},
		{"acme.example.com", "Web", "Dev", "Cluster A", "web-dev-cluster-a.acme.example.com"},
	}
	for _, c := range cases {
		if got := EnvHostname(c.base, c.app, c.env, c.cluster); got != c.want {
			t.Errorf("EnvHostname(%q,%q,%q,%q) = %q, want %q", c.base, c.app, c.env, c.cluster, got, c.want)
		}
	}
}

func TestEnvironmentURL(t *testing.T) {
	if got, want := EnvironmentURL("*.acme.example.com", "api", "production", "c1"), "http://api-production-c1.acme.example.com"; got != want {
		t.Errorf("EnvironmentURL = %q, want %q", got, want)
	}
}

func TestServiceTarget(t *testing.T) {
	manifests := []Manifest{
		{Name: "deployment.yaml", Content: "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n"},
		{Name: "service.yaml", Content: "apiVersion: v1\nkind: Service\nmetadata:\n  name: api\nspec:\n  ports:\n  - port: 80\n    targetPort: 8080\n"},
	}
	name, port, ok := ServiceTarget(manifests)
	if !ok || name != "api" || port != 80 {
		t.Errorf("ServiceTarget = %q %d %v, want api 80 true", name, port, ok)
	}
	// a Service without ports defaults to 80.
	name, port, ok = ServiceTarget([]Manifest{{Name: "s.yaml", Content: "kind: Service\nmetadata:\n  name: web\n"}})
	if !ok || name != "web" || port != 80 {
		t.Errorf("ServiceTarget no ports = %q %d %v", name, port, ok)
	}
	// multi-document manifest and custom port.
	name, port, ok = ServiceTarget([]Manifest{{Name: "all.yaml", Content: "kind: ConfigMap\nmetadata:\n  name: x\n---\nkind: Service\nmetadata:\n  name: backend\nspec:\n  ports:\n  - port: 8080\n"}})
	if !ok || name != "backend" || port != 8080 {
		t.Errorf("ServiceTarget multi-doc = %q %d %v", name, port, ok)
	}
	if _, _, ok := ServiceTarget([]Manifest{{Name: "cm.yaml", Content: "kind: ConfigMap\nmetadata:\n  name: x\n"}}); ok {
		t.Error("ServiceTarget found a service in a ConfigMap-only recipe")
	}
}

func TestBuildIngress(t *testing.T) {
	hosts := []IngressHost{
		{Host: "api-production.acme.example.com", Paths: []string{"/"}},
		{Host: "API-production.acme.example.com", Paths: []string{"/api"}}, // duplicate host merges paths
		{Host: "app.example.com", Paths: []string{"/api", "/"}},
		{Host: "app.example.com", Paths: []string{"/api"}}, // duplicate path deduped
		{Host: "  "}, // ignored
	}
	out, err := BuildIngress("acme-prod", "API", "production", "api", 8080, hosts)
	if err != nil {
		t.Fatalf("BuildIngress: %v", err)
	}
	for _, want := range []string{
		"apiVersion: networking.k8s.io/v1",
		"kind: Ingress",
		"name: verto-api-production",
		"namespace: acme-prod",
		"managed-by: verto",
		"- host: api-production.acme.example.com",
		"- host: app.example.com",
		"- path: /api",
		"- path: /",
		"pathType: Prefix",
		"name: api",
		"number: 8080",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ingress missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "- host: app.example.com") != 1 {
		t.Errorf("duplicate host not merged:\n%s", out)
	}
	if strings.Count(out, "- path: /api") != 2 {
		t.Errorf("expected /api once per host (2 total):\n%s", out)
	}

	// no hosts or no service => no ingress.
	if got, _ := BuildIngress("ns", "a", "b", "svc", 80, nil); got != "" {
		t.Errorf("ingress without hosts = %q", got)
	}
	if got, _ := BuildIngress("ns", "a", "b", "", 80, hosts); got != "" {
		t.Errorf("ingress without service = %q", got)
	}
	// long names are truncated to a valid 63-char DNS label.
	long, err := BuildIngress("ns", strings.Repeat("A", 40), strings.Repeat("b", 40), "svc", 80, hosts)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(long, "\n") {
		if strings.Contains(line, "name: verto-") {
			name := strings.TrimPrefix(strings.TrimSpace(line), "name: ")
			if len(name) > 63 || strings.HasSuffix(name, "-") {
				t.Errorf("ingress name invalid: %q", line)
			}
			break
		}
	}
}
