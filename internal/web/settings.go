// Operator settings: the domains registry (pre-registered workspace base
// domains) and the interactive integration configuration. Workspace creation
// only accepts hosts from this registry, so a new workspace is always
// reachable before it exists.
package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/store"
)

// normalizeManagedDomain validates a registry entry host: an optional "*."
// wildcard prefix followed by a lowercase DNS name. Returns the canonical
// host ("*.a.example.com" or "a.example.com").
func normalizeManagedDomain(host string) (string, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	bare := strings.TrimPrefix(host, "*.")
	if bare == "" || len(host) > 253 || !domainHostPattern.MatchString(bare) {
		return "", errors.New("host must be a lowercase DNS name, optionally with a *. wildcard prefix")
	}
	return host, nil
}

// domainsPage renders the registry: registered domains plus the add form.
func (h *Handler) domainsPage(w http.ResponseWriter, r *http.Request) {
	domains, err := h.q.ListManagedDomains(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	clusters, err := h.q.ListRegisteredClusters(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]ManagedDomainView, 0, len(domains))
	for _, d := range domains {
		views = append(views, ManagedDomainView{
			ID:       deploy.UUIDString(d.ID),
			Host:     d.Host,
			Cluster:  d.Cluster,
			Provider: d.Provider,
			Added:    timeAgo(d.CreatedAt),
		})
	}
	render(r, w, DomainsPage(h.chrome(r), views, clusters))
}

// createManagedDomain registers a base domain for workspace creation.
func (h *Handler) createManagedDomain(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	host, err := normalizeManagedDomain(r.FormValue("host"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	provider := strings.TrimSpace(r.FormValue("provider"))
	if provider == "" {
		provider = "manual"
	}
	if cluster == "" {
		badRequest(w, "cluster is required")
		return
	}
	if provider != "manual" && provider != "cloudflare" {
		badRequest(w, "provider must be manual or cloudflare")
		return
	}
	if _, err := h.q.GetAgentByCluster(r.Context(), cluster); err != nil {
		badRequest(w, "cluster "+cluster+" has no registered agent; register one under Clusters first")
		return
	}
	if _, err := h.q.CreateManagedDomain(r.Context(), store.CreateManagedDomainParams{
		Host: host, Cluster: cluster, Provider: provider,
	}); err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "domain "+host+" is already registered")
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/domains")
}

// deleteManagedDomain removes a registry entry by id.
func (h *Handler) deleteManagedDomain(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	id, err := deploy.ParseUUID(strings.TrimSpace(r.FormValue("id")))
	if err != nil {
		badRequest(w, "invalid domain id")
		return
	}
	if err := h.q.DeleteManagedDomain(r.Context(), id); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/settings/domains")
}

// ---- integrations (interactive configuration) ----

// integrationsSetting is one editable field on the Integrations page.
type integrationsSetting struct {
	Key    string
	Label  string
	Secret bool // render "set/not set" instead of the value
	Value  string
	Set    bool
}

// integrationsPage renders the interactive configuration for Cloudflare
// Access, GlitchTip and VictoriaMetrics; saved values take precedence over
// the bootstrap environment variables (no restart needed).
func (h *Handler) integrationsPage(w http.ResponseWriter, r *http.Request) {
	render(r, w, IntegrationsPage(h.chrome(r), h.integrationSettings(r.Context())))
}

func (h *Handler) integrationSettings(ctx context.Context) []integrationsSetting {
	defs := []struct {
		key    string
		label  string
		secret bool
	}{
		{integrations.SettingCFAccountID, "Cloudflare account id", false},
		{integrations.SettingCFAPIToken, "Cloudflare API token", true},
		{integrations.SettingCFIDPGitHub, "Cloudflare IdP id (GitHub login)", false},
		{integrations.SettingCFIDPGoogle, "Cloudflare IdP id (Google login)", false},
		{integrations.SettingGlitchTipURL, "GlitchTip URL", false},
		{integrations.SettingGlitchTipToken, "GlitchTip token", true},
		{integrations.SettingGlitchTipOrg, "GlitchTip organization", false},
		{integrations.SettingGlitchTipTeam, "GlitchTip team", false},
		{integrations.SettingVMURL, "VictoriaMetrics URL", false},
	}
	views := make([]integrationsSetting, 0, len(defs))
	for _, d := range defs {
		value := ""
		if h.integ != nil {
			value = h.integ.Setting(ctx, d.key)
		}
		views = append(views, integrationsSetting{
			Key: d.key, Label: d.label, Secret: d.secret,
			Value: value, Set: value != "",
		})
	}
	return views
}

// saveIntegrations upserts the non-empty submitted values (empty keeps the
// current one, so secrets do not have to be retyped).
func (h *Handler) saveIntegrations(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	for _, s := range h.integrationSettings(r.Context()) {
		if v := strings.TrimSpace(r.FormValue(s.Key)); v != "" {
			if err := h.q.UpsertSetting(r.Context(), store.UpsertSettingParams{Key: s.Key, Value: v}); err != nil {
				serverError(w, err)
				return
			}
		}
	}
	redirect(w, r, "/settings/integrations")
}
