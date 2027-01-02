package deploy

import (
	"strings"
	"testing"
)

func TestInjectImagePullSecrets(t *testing.T) {
	deployYAML := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      imagePullSecrets:
        - name: existing-secret
      containers:
        - name: web
          image: registry.acme.example.com/acme/web:latest
---
apiVersion: v1
kind: Service
metadata:
  name: web
spec:
  ports:
    - port: 80
`
	out := InjectImagePullSecrets(
		[]Manifest{{Name: "deploy.yaml", Content: deployYAML}},
		[]string{"existing-secret", "verto-registry-acme"},
	)
	if len(out) != 1 {
		t.Fatalf("len = %d, want 1", len(out))
	}
	content := out[0].Content
	if strings.Count(content, "existing-secret") != 1 {
		t.Fatalf("existing-secret duplicated:\n%s", content)
	}
	if !strings.Contains(content, "verto-registry-acme") {
		t.Fatalf("verto-registry-acme not injected:\n%s", content)
	}
	if !strings.Contains(content, "kind: Service") {
		t.Fatalf("Service document lost:\n%s", content)
	}
}
