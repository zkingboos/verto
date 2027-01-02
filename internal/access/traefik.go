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
	// MiddlewarePrefix starts the name of each environment's Middleware. One
	// Middleware per environment: namespaces are free text and can be shared,
	// so disabling one environment must never remove another's.
	MiddlewarePrefix = "verto-access-"
	// EnvLabel carries the owning environment's id on every object Verto
	// creates for it. The agent only changes objects whose label matches the
	// environment named in the command, so a colliding namespace and Ingress
	// name in another workspace is refused rather than edited.
	EnvLabel = "verto.dev/environment"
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

var envIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidEnvID reports whether s is an environment id as deploy.UUIDString
// writes it (32 hex digits, a valid label value and name part).
func ValidEnvID(s string) bool { return envIDPattern.MatchString(s) }

// MiddlewareName is the Middleware of one environment.
func MiddlewareName(envID string) string { return MiddlewarePrefix + envID }

// MiddlewareRef is the reference to put in the Ingress annotation.
func MiddlewareRef(namespace, envID string) string {
	return namespace + "-" + MiddlewareName(envID) + "@kubernetescrd"
}

// IsVertoMiddlewareRef reports whether ref (an entry of router.middlewares)
// points at a Verto Access Middleware in the given namespace.
func IsVertoMiddlewareRef(ref, namespace string) bool {
	return strings.HasPrefix(ref, namespace+"-"+MiddlewarePrefix) && strings.HasSuffix(ref, "@kubernetescrd")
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

// BuildMiddleware renders the environment's forwardAuth Middleware.
// trustForwardHeader stays false on purpose: Traefik then builds
// X-Forwarded-Host/-Proto/-Uri itself from the request it received, so a
// client cannot claim to be visiting a public environment's hostname while
// asking for a protected one. forceHTTPS is for TLS that ends before Traefik
// (which then sees plain http): the address carries scheme=https, which only
// this Middleware can add, so the return URL stays https and the access cookie
// Secure.
func BuildMiddleware(namespace, envID, verifyAddress string, forceHTTPS bool) (string, error) {
	if !ValidName(namespace) {
		return "", fmt.Errorf("invalid namespace %q", namespace)
	}
	if !ValidEnvID(envID) {
		return "", fmt.Errorf("invalid environment id %q", envID)
	}
	if !strings.HasSuffix(verifyAddress, VerifyPath) {
		return "", fmt.Errorf("verify address must end in %s", VerifyPath)
	}
	if forceHTTPS {
		verifyAddress += "?" + SchemeParam + "=https"
	}
	doc := map[string]any{
		"apiVersion": MiddlewareAPIVersion,
		"kind":       "Middleware",
		"metadata": map[string]any{
			"name":      MiddlewareName(envID),
			"namespace": namespace,
			"labels":    map[string]string{ManagedByLabel: ManagedByValue, EnvLabel: envID},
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
func IngressAnnotations(namespace, envID string) map[string]string {
	return map[string]string{MiddlewaresAnnotation: MiddlewareRef(namespace, envID)}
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
