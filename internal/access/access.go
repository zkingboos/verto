// Package access resolves public hostnames to environments and renders the
// reverse-proxy configuration for Verto-native access protection.
package access

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

const (
	ProviderPublic = "public"
	ProviderVerto  = "verto_access"

	VerifyPath = "/api/access/verify"
	// CallbackPath is served on the protected hostname itself and finishes the
	// login handshake there.
	CallbackPath = "/.verto/access/callback"
	// SchemeParam is set by the per-environment Middleware when TLS ends before
	// the proxy ("scheme=https").
	SchemeParam = "scheme"
	UserHeader  = "X-Verto-User"
	LoginHeader = "X-Verto-Login-Url"
)

// Target is an environment that answers on a hostname.
type Target struct {
	EnvironmentID      pgtype.UUID
	Resource           rbac.Resource
	Provider           string
	RequiredPermission string
}

// Resolve returns every environment registered for host. More than one may
// claim it (custom domains split by path, colliding automatic names); callers
// must satisfy all of them so a second claim can never loosen the first.
func Resolve(ctx context.Context, q *store.Queries, host string) ([]Target, error) {
	rows, err := q.ListAccessCandidatesForHost(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve access host: %w", err)
	}
	var out []Target
	for _, r := range rows {
		if !r.CustomDomain && strings.ToLower(deploy.EnvHostname(r.BaseDomain, r.AppName, r.EnvName, r.Cluster)) != host {
			continue
		}
		out = append(out, Target{
			EnvironmentID:      r.EnvironmentID,
			Resource:           rbac.Resource{WorkspaceID: r.WorkspaceID, AppID: r.AppID},
			Provider:           r.Provider,
			RequiredPermission: r.RequiredPermission,
		})
	}
	return out, nil
}

// SplitHost normalizes a Host header value into its bare lowercase hostname
// and the "host[:port]" to use in URLs. Ambiguous values are rejected.
func SplitHost(raw string) (host, hostport string, ok bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" || strings.ContainsAny(raw, ",/\\@?#% \t\r\n[]") {
		return "", "", false
	}
	host = raw
	if h, port, err := net.SplitHostPort(raw); err == nil {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", "", false
		}
		host, hostport = h, ":"+port
	} else if strings.Contains(raw, ":") {
		return "", "", false
	}
	host = strings.TrimSuffix(host, ".")
	return host, host + hostport, host != ""
}

// ReturnURL builds the absolute URL of the original request. It reports
// false when the forwarded parts do not form a URL on exactly that host.
func ReturnURL(proto, hostport, uri string) (string, bool) {
	if proto != "http" && proto != "https" {
		return "", false
	}
	if !strings.HasPrefix(uri, "/") {
		uri = "/"
	}
	u, err := url.Parse(proto + "://" + hostport + uri)
	if err != nil || u.Host != hostport || u.User != nil {
		return "", false
	}
	u.Fragment = ""
	return u.String(), true
}

// ParseReturnURL validates a return_to parameter's shape. The caller must
// still check that the hostname is a registered, protected environment.
func ParseReturnURL(raw string) (*url.URL, string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "\\\r\n\t") {
		return nil, "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, "", false
	}
	host, hostport, ok := SplitHost(u.Host)
	if !ok {
		return nil, "", false
	}
	u.Host, u.Fragment = hostport, ""
	return u, host, true
}

// Snippet is copyable reverse-proxy configuration.
type Snippet struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	Code  string `json:"code"`
}

// Snippets renders the Traefik and Nginx setup for one environment.
// centralURL is how the proxy reaches the central.
func Snippets(centralURL, namespace, host string) []Snippet {
	verify := strings.TrimRight(centralURL, "/") + VerifyPath
	traefik := fmt.Sprintf(`apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata:
  name: verto-access
  namespace: %[1]s
spec:
  forwardAuth:
    address: %[2]s
    authResponseHeaders:
      - %[3]s
---
# Attach it to the environment's Ingress:
# metadata:
#   annotations:
#     traefik.ingress.kubernetes.io/router.middlewares: %[1]s-verto-access@kubernetescrd
`, namespace, verify, UserHeader)

	nginx := fmt.Sprintf(`server {
  server_name %[1]s;

  location / {
    auth_request /_verto_verify;
    auth_request_set $verto_user  $upstream_http_x_verto_user;
    auth_request_set $verto_login $upstream_http_x_verto_login_url;
    error_page 401 = @verto_login;

    proxy_set_header Host $host;
    proxy_set_header %[4]s $verto_user;
    proxy_pass http://YOUR_UPSTREAM;
  }

  location @verto_login {
    return 302 $verto_login;
  }

  # Checked on every request; never follows redirects.
  location = /_verto_verify {
    internal;
    proxy_pass %[2]s?redirect=off;
    proxy_pass_request_body off;
    proxy_set_header Content-Length "";
    proxy_set_header X-Forwarded-Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-Uri $request_uri;
    proxy_set_header X-Forwarded-Method $request_method;
  }

  # Finishes the login on this hostname.
  location = %[3]s {
    proxy_pass %[2]s;
    proxy_set_header X-Forwarded-Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-Uri $request_uri;
    proxy_set_header X-Forwarded-Method $request_method;
  }
}
`, host, verify, CallbackPath, UserHeader)

	return []Snippet{
		{ID: "traefik", Label: "Traefik ForwardAuth", Code: traefik,
			Hint: "Only for an Ingress Verto does not manage: Verto wires the one it generates by itself."},
		{ID: "nginx", Label: "Nginx auth_request", Code: nginx,
			Hint: "Replace YOUR_UPSTREAM with your app's upstream and keep your TLS settings."},
	}
}
