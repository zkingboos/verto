package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/store"
)

// ---- integrations (interactive configuration) ----

// integrationsSetting is one editable field on the Integrations page.
type integrationsSetting struct {
	Key    string
	Label  string
	Secret bool // render "set/not set" instead of the value
	Value  string
	Set    bool
}

// integrationStatus summarizes one integration card's live state.
type integrationStatus struct {
	ID           string `json:"id"`
	Active       bool   `json:"active"`
	DBConfigured bool   `json:"dbConfigured"`
}

// integrationGroups maps each integration card id to its central_settings keys.
var integrationGroups = map[string][]string{
	"cloudflare": {
		integrations.SettingCFAccountID,
		integrations.SettingCFAPIToken,
		integrations.SettingCFIDPGitHub,
		integrations.SettingCFIDPGoogle,
	},
	"glitchtip": {
		integrations.SettingGlitchTipURL,
		integrations.SettingGlitchTipToken,
		integrations.SettingGlitchTipOrg,
		integrations.SettingGlitchTipTeam,
	},
	"victoriametrics": {
		integrations.SettingVMURL,
	},
}

// requestOrigin derives the external base URL from the incoming request.
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

// integrationsPage renders the interactive configuration for Cloudflare
// Access, GlitchTip and VictoriaMetrics; saved values take precedence over
// the bootstrap environment variables (no restart needed).
func (h *Handler) integrationsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h.renderPage(r, w, "IntegrationsPage", "Integrations", "integrations", false, httpx.Props{
		"settings":        h.integrationSettings(ctx),
		"origin":          requestOrigin(r),
		"integrationMeta": h.integrationStatuses(ctx),
	})
}

func (h *Handler) integrationStatuses(ctx context.Context) []integrationStatus {
	hasDBKey := func(keys []string) bool {
		for _, k := range keys {
			if v, err := h.q.GetSetting(ctx, k); err == nil && v != "" {
				return true
			}
		}
		return false
	}
	vmActive := h.integ.Setting(ctx, integrations.SettingVMURL) != ""
	return []integrationStatus{
		{
			ID:           "cloudflare",
			Active:       h.integ.CloudflareEnabled(ctx),
			DBConfigured: hasDBKey(integrationGroups["cloudflare"]),
		},
		{
			ID:           "glitchtip",
			Active:       h.integ.GlitchTipEnabled(ctx),
			DBConfigured: hasDBKey(integrationGroups["glitchtip"]),
		},
		{
			ID:           "victoriametrics",
			Active:       vmActive,
			DBConfigured: hasDBKey(integrationGroups["victoriametrics"]),
		},
	}
}

func (h *Handler) integrationSettings(ctx context.Context) []integrationsSetting {
	defs := []struct {
		key    string
		label  string
		secret bool
	}{
		{integrations.SettingCFAccountID, "Cloudflare Access account id", false},
		{integrations.SettingCFAPIToken, "Cloudflare Access API token", true},
		{integrations.SettingCFIDPGitHub, "Cloudflare Access IdP id (GitHub login)", false},
		{integrations.SettingCFIDPGoogle, "Cloudflare Access IdP id (Google login)", false},
		{integrations.SettingGlitchTipURL, "Sentry URL", false},
		{integrations.SettingGlitchTipToken, "Sentry auth token", true},
		{integrations.SettingGlitchTipOrg, "Sentry organization (optional)", false},
		{integrations.SettingGlitchTipTeam, "Sentry team (optional)", false},
		{integrations.SettingVMURL, "VictoriaMetrics URL", false},
	}
	views := make([]integrationsSetting, 0, len(defs))
	for _, d := range defs {
		value := h.integ.Setting(ctx, d.key)
		display := value
		if d.secret {
			// Secrets are write-only: never send the stored value to the client.
			display = ""
		}
		views = append(views, integrationsSetting{
			Key: d.key, Label: d.label, Secret: d.secret,
			Value: display, Set: value != "",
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

// disableIntegration removes the stored central_settings keys for one
// integration card. Bootstrap env vars (if any) are unaffected.
func (h *Handler) disableIntegration(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	id := strings.TrimSpace(r.FormValue("integration"))
	keys, ok := integrationGroups[id]
	if !ok {
		badRequest(w, "unknown integration")
		return
	}
	for _, key := range keys {
		if err := h.q.DeleteSetting(r.Context(), key); err != nil {
			serverError(w, err)
			return
		}
	}
	redirect(w, r, "/settings/integrations")
}
