package config

import "testing"

func TestLoadIntegrationsAndAuth(t *testing.T) {
	for k, v := range map[string]string{
		"VERTO_CF_ACCOUNT_ID":              "acct",
		"VERTO_CF_API_TOKEN":               "cf-token",
		"VERTO_CF_API_URL":                 "https://cf.example.com/client/v4",
		"VERTO_CF_IDP_GITHUB":              "idp-gh",
		"VERTO_CF_IDP_GOOGLE":              "idp-google",
		"VERTO_GLITCHTIP_URL":              "https://glitchtip.example.com",
		"VERTO_GLITCHTIP_TOKEN":            "gt-token",
		"VERTO_GLITCHTIP_ORG":              "acme",
		"VERTO_GLITCHTIP_TEAM":             "verto",
		"VERTO_VM_URL":                     "http://vm.example.com:8428",
		"VERTO_GITHUB_OAUTH_CLIENT_ID":     "client-id",
		"VERTO_GITHUB_OAUTH_CLIENT_SECRET": "client-secret",
		"VERTO_GITHUB_OAUTH_URL":           "https://github.example.com",
		"VERTO_GITHUB_OAUTH_REDIRECT_URL":  "https://verto.example.com/oauth/callback",
		"VERTO_AUTH_SECRET":                "secret",
		"VERTO_GITHUB_ALLOWED_ORGS":        "acme,partner",
	} {
		t.Setenv(k, v)
	}
	cfg := Load()
	if cfg.CloudflareAccountID != "acct" || cfg.CloudflareAPIToken != "cf-token" ||
		cfg.CloudflareAPIURL != "https://cf.example.com/client/v4" ||
		cfg.CloudflareIDPGitHub != "idp-gh" || cfg.CloudflareIDPGoogle != "idp-google" {
		t.Errorf("cloudflare config not loaded: %+v", cfg)
	}
	if cfg.GlitchTipURL != "https://glitchtip.example.com" || cfg.GlitchTipToken != "gt-token" ||
		cfg.GlitchTipOrg != "acme" || cfg.GlitchTipTeam != "verto" {
		t.Errorf("glitchtip config not loaded: %+v", cfg)
	}
	if cfg.VictoriaMetricsURL != "http://vm.example.com:8428" {
		t.Errorf("VictoriaMetricsURL = %q", cfg.VictoriaMetricsURL)
	}
	if cfg.GitHubOAuthClientID != "client-id" || cfg.GitHubOAuthClientSecret != "client-secret" ||
		cfg.GitHubOAuthURL != "https://github.example.com" ||
		cfg.GitHubOAuthRedirectURL != "https://verto.example.com/oauth/callback" ||
		cfg.AuthSecret != "secret" || cfg.GitHubAllowedOrgs != "acme,partner" {
		t.Errorf("oauth config not loaded: %+v", cfg)
	}
}

func TestEffectiveOIDCAudienceFailClosed(t *testing.T) {
	// Neither VERTO_OIDC_AUDIENCE nor VERTO_PUBLIC_URL set: must fail closed
	// even though VERTO_CENTRAL_URL defaults to http://localhost:8080.
	t.Setenv("VERTO_OIDC_AUDIENCE", "")
	t.Setenv("VERTO_PUBLIC_URL", "")
	t.Setenv("VERTO_CENTRAL_URL", "http://localhost:8080")
	if got := Load().EffectiveOIDCAudience(); got != "" {
		t.Fatalf("EffectiveOIDCAudience() = %q, want empty (fail-closed)", got)
	}

	// VERTO_PUBLIC_URL enables OIDC with trailing slash normalized.
	t.Setenv("VERTO_PUBLIC_URL", "https://verto.acme.example.com/")
	if got := Load().EffectiveOIDCAudience(); got != "https://verto.acme.example.com" {
		t.Fatalf("EffectiveOIDCAudience() with VERTO_PUBLIC_URL = %q", got)
	}

	// VERTO_OIDC_AUDIENCE takes precedence over VERTO_PUBLIC_URL.
	t.Setenv("VERTO_OIDC_AUDIENCE", "https://oidc.acme.example.com/")
	if got := Load().EffectiveOIDCAudience(); got != "https://oidc.acme.example.com" {
		t.Fatalf("EffectiveOIDCAudience() with VERTO_OIDC_AUDIENCE = %q", got)
	}
}
