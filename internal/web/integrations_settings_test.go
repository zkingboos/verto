package web

import (
	"context"
	"testing"

	"github.com/zkingboos/verto/internal/integrations"
)

func TestIntegrationSettingsLabelsAndSecretMasking(t *testing.T) {
	cfg := integrations.Config{
		GlitchTipBaseURL: "https://sentry.acme.example.com",
		GlitchTipToken:   "super-secret-master-token",
	}
	h := &Handler{
		integ: integrations.NewService(nil, cfg, nil),
	}

	settings := h.integrationSettings(context.Background())
	byKey := make(map[string]integrationsSetting, len(settings))
	for _, s := range settings {
		byKey[s.Key] = s
	}

	// Verify only URL + token are set and token is masked.
	if s := byKey[integrations.SettingGlitchTipURL]; !s.Set || s.Value != "https://sentry.acme.example.com" || s.Label != "Sentry URL" {
		t.Errorf("glitchtip_url = %+v", s)
	}
	if s := byKey[integrations.SettingGlitchTipToken]; !s.Set || s.Value != "" || !s.Secret || s.Label != "Sentry auth token" {
		t.Errorf("glitchtip_token should be set and masked: %+v", s)
	}
	if s := byKey[integrations.SettingGlitchTipOrg]; s.Set || s.Label != "Sentry organization (optional)" {
		t.Errorf("glitchtip_org = %+v", s)
	}
	if s := byKey[integrations.SettingGlitchTipTeam]; s.Set || s.Label != "Sentry team (optional)" {
		t.Errorf("glitchtip_team = %+v", s)
	}
	if s := byKey[integrations.SettingCFAccountID]; s.Label != "Cloudflare Access account id" {
		t.Errorf("cf_account_id label = %q", s.Label)
	}

	// Sentry/GlitchTip is active with ONLY 2 required fields (URL + Token).
	if !h.integ.GlitchTipEnabled(context.Background()) {
		t.Error("expected GlitchTipEnabled() == true with only URL and token set")
	}
	// Cloudflare Access remains inactive.
	if h.integ.CloudflareEnabled(context.Background()) {
		t.Error("expected CloudflareEnabled() == false")
	}
}
