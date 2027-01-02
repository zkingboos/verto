package access

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Verto wires Traefik by itself for the Ingress it generates: one forwardAuth
// Middleware per environment namespace, referenced from the Ingress through
// Traefik's router.middlewares annotation. Everything here is pure so the
// deploy path (central) and the agent render exactly the same objects.
const (
	// MiddlewareName is the Middleware Verto creates in the environment's
	// namespace.
	MiddlewareName = "verto-access"
	// MiddlewareAPIVersion is the Traefik CRD group Verto automates
	// (Traefik v2.10+ and v3).
	MiddlewareAPIVersion = "traefik.io/v1alpha1"
	// MiddlewareCRD is the CRD the agent requires before it touches anything.
	MiddlewareCRD = "middlewares.traefik.io"
	// MiddlewaresAnnotation is how a Kubernetes Ingress names Traefik
	// middlewares.
	MiddlewaresAnnotation = "traefik.ingress.kubernetes.io/router.middlewares"
	// ManagedByLabel marks the objects Verto owns; the agent never modifies an
	// Ingress or Middleware without it.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	ManagedByValue = "verto"
)

// MiddlewareRef is the reference to put in the Ingress annotation.
func MiddlewareRef(namespace string) string {
	return namespace + "-" + MiddlewareName + "@kubernetescrd"
}

var dns1123 = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// ValidName reports whether s is a Kubernetes DNS-1123 label (what namespaces
// and the Ingress names Verto generates are).
func ValidName(s string) bool { return len(s) <= 63 && dns1123.MatchString(s) }

// VerifyAddress is the URL Traefik calls for every request. It is built from
// the instance's public URL, so the address is validated: a scheme-less,
// credentialed or query-carrying value would silently break (or redirect)
// the check.
func VerifyAddress(publicURL string) (string, error) {
	publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	u, err := url.Parse(publicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the instance public URL must be an http(s) URL without credentials or query")
	}
	return publicURL + VerifyPath, nil
}

// BuildMiddleware renders the forwardAuth Middleware. trustForwardHeader stays
// false on purpose: Traefik then builds X-Forwarded-Host/-Proto/-Uri itself
// from the request it received, so a client cannot claim to be visiting a
// public environment's hostname while asking for a protected one.
func BuildMiddleware(namespace, verifyAddress string) (string, error) {
	if !ValidName(namespace) {
		return "", fmt.Errorf("invalid namespace %q", namespace)
	}
	if !strings.HasSuffix(verifyAddress, VerifyPath) {
		return "", fmt.Errorf("verify address must end in %s", VerifyPath)
	}
	doc := map[string]any{
		"apiVersion": MiddlewareAPIVersion,
		"kind":       "Middleware",
		"metadata": map[string]any{
			"name":      MiddlewareName,
			"namespace": namespace,
			"labels":    map[string]string{ManagedByLabel: ManagedByValue},
		},
		"spec": map[string]any{
			"forwardAuth": map[string]any{
				"address":             verifyAddress,
				"trustForwardHeader":  false,
				"authResponseHeaders": []string{UserHeader},
			},
		},
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("marshal middleware: %w", err)
	}
	return string(out), nil
}

// IngressAnnotations are added to Verto's Ingress while Verto Access protects
// it.
func IngressAnnotations(namespace string) map[string]string {
	return map[string]string{MiddlewaresAnnotation: MiddlewareRef(namespace)}
}

// SetMiddleware adds or removes ref in an existing comma-separated
// router.middlewares value, leaving every other middleware alone.
func SetMiddleware(existing, ref string, present bool) string {
	var out []string
	for _, m := range strings.Split(existing, ",") {
		if m = strings.TrimSpace(m); m != "" && m != ref {
			out = append(out, m)
		}
	}
	if present {
		out = append(out, ref)
	}
	return strings.Join(out, ",")
}
