package web

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/zkingboos/verto/internal/rbac"
)

// Every mounted UI route must state the permission it needs, and every entry
// of the table must still exist.
func TestEveryRouteIsDeclared(t *testing.T) {
	h := &Handler{}
	r := chi.NewRouter()
	h.Mount(r)
	h.MountOnboarding(r)
	h.MountBackups(r, nil)
	mounted := map[string]bool{}
	_ = chi.Walk(r, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted[method+" "+pattern] = true
		return nil
	})
	for key := range mounted {
		if _, ok := routes[key]; !ok && !isAssetRoute(key) {
			t.Errorf("route %q has no entry in routes (internal/web/permissions.go): declare the permission it needs", key)
		}
	}
	for key, rt := range routes {
		if !mounted[key] {
			t.Errorf("routes declares %q, which is not mounted", key)
		}
		if rt.allow == nil {
			t.Errorf("%q has no guard", key)
		}
		if key[:4] != "GET " && rt.action == "" {
			t.Errorf("%q changes state but has no audit action", key)
		}
	}
}

// Assets are mounted for every method with Handle; only GET is declared.
func isAssetRoute(key string) bool {
	for _, p := range []string{" /assets/app.js", " /assets/app.css", " /favicon.svg"} {
		if len(key) > len(p) && key[len(key)-len(p):] == p {
			return true
		}
	}
	return false
}

func TestOfferedPermissionsExistInCatalog(t *testing.T) {
	for _, p := range projectPermissions() {
		if !rbac.Covers(rbac.Project, p.Key) {
			t.Errorf("%s is not a project permission", p.Key)
		}
	}
}

func TestParseStatusFilter(t *testing.T) {
	for in, want := range map[string][2]int32{"": {0, 999}, "4xx": {400, 499}, "404": {404, 404}, "9xx": {0, 999}, "abc": {0, 999}, "99999": {0, 999}} {
		if lo, hi := parseStatusFilter(in); lo != want[0] || hi != want[1] {
			t.Errorf("parseStatusFilter(%q) = %d, %d", in, lo, hi)
		}
	}
}
