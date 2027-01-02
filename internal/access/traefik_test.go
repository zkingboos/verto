package access

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestVerifyAddress(t *testing.T) {
	good := map[string]string{
		"https://verto.example.com":   "https://verto.example.com/api/access/verify",
		"https://verto.example.com/":  "https://verto.example.com/api/access/verify",
		"http://verto.svc:8080":       "http://verto.svc:8080/api/access/verify",
		" https://verto.example.com ": "https://verto.example.com/api/access/verify",
	}
	for in, want := range good {
		if got, err := VerifyAddress(in); err != nil || got != want {
			t.Errorf("VerifyAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "verto.example.com", "ftp://x", "https://", "https://u:p@verto.example.com", "https://verto.example.com?x=1", "https://verto.example.com#f", "javascript:alert(1)"} {
		if got, err := VerifyAddress(in); err == nil {
			t.Errorf("VerifyAddress(%q) = %q, want an error", in, got)
		}
	}
}

func TestBuildMiddleware(t *testing.T) {
	out, err := BuildMiddleware("acme-web-prod", "https://verto.example.com"+VerifyPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Metadata   struct {
			Name, Namespace string
			Labels          map[string]string
		}
		Spec struct {
			ForwardAuth struct {
				Address             string
				TrustForwardHeader  bool     `yaml:"trustForwardHeader"`
				AuthResponseHeaders []string `yaml:"authResponseHeaders"`
			} `yaml:"forwardAuth"`
		}
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	fa := doc.Spec.ForwardAuth
	switch {
	case doc.APIVersion != "traefik.io/v1alpha1", doc.Kind != "Middleware":
		t.Errorf("wrong type: %s %s", doc.APIVersion, doc.Kind)
	case doc.Metadata.Name != "verto-access", doc.Metadata.Namespace != "acme-web-prod":
		t.Errorf("wrong identity: %+v", doc.Metadata)
	case doc.Metadata.Labels[ManagedByLabel] != ManagedByValue:
		t.Errorf("missing managed-by label: %+v", doc.Metadata.Labels)
	case fa.Address != "https://verto.example.com/api/access/verify":
		t.Errorf("address = %q", fa.Address)
	case fa.TrustForwardHeader:
		t.Error("trustForwardHeader must stay false: a client could otherwise pick the hostname being checked")
	case len(fa.AuthResponseHeaders) != 1 || fa.AuthResponseHeaders[0] != UserHeader:
		t.Errorf("authResponseHeaders = %v", fa.AuthResponseHeaders)
	}
	for _, bad := range []string{"", "Acme", "a_b", "x\ny: z", strings.Repeat("a", 64)} {
		if _, err := BuildMiddleware(bad, "https://v.example.com"+VerifyPath); err == nil {
			t.Errorf("namespace %q accepted", bad)
		}
	}
	if _, err := BuildMiddleware("ns", "https://v.example.com/elsewhere"); err == nil {
		t.Error("address not ending in the verify path accepted")
	}
}

func TestSetMiddleware(t *testing.T) {
	ref := MiddlewareRef("ns")
	if ref != "ns-verto-access@kubernetescrd" {
		t.Fatal(ref)
	}
	cases := []struct {
		existing string
		present  bool
		want     string
	}{
		{"", true, ref},
		{ref, true, ref},
		{"other@kubernetescrd", true, "other@kubernetescrd," + ref},
		{"other@kubernetescrd," + ref, false, "other@kubernetescrd"},
		{ref, false, ""},
		{"", false, ""},
	}
	for _, c := range cases {
		if got := SetMiddleware(c.existing, ref, c.present); got != c.want {
			t.Errorf("SetMiddleware(%q, present=%v) = %q, want %q", c.existing, c.present, got, c.want)
		}
	}
}
