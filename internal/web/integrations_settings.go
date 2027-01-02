package web

import (
	"context"
	"net/http"
	"strings"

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
		value := h.integ.Setting(ctx, d.key)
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
