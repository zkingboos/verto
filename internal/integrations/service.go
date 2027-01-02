package integrations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Config is the bootstrap (environment-variable) fallback for the external
// integrations. Interactive values stored in central_settings take
// precedence over these.
type Config struct {
	CloudflareAccountID string
	CloudflareAPIToken  string
	CloudflareBaseURL   string
	CloudflareIDPGitHub string
	CloudflareIDPGoogle string

	GlitchTipBaseURL string
	GlitchTipToken   string
	GlitchTipOrg     string
	GlitchTipTeam    string

	VictoriaMetricsURL string
}

// Setting keys stored in central_settings (interactive UI configuration).
const (
	SettingCFAccountID    = "cf_account_id"
	SettingCFAPIToken     = "cf_api_token"
	SettingCFIDPGitHub    = "cf_idp_github"
	SettingCFIDPGoogle    = "cf_idp_google"
	SettingGlitchTipURL   = "glitchtip_url"
	SettingGlitchTipToken = "glitchtip_token"
	SettingGlitchTipOrg   = "glitchtip_org"
	SettingGlitchTipTeam  = "glitchtip_team"
	SettingVMURL          = "vm_url"
)

// SettingFunc resolves an integration setting at request time (DB values take
// precedence over the bootstrap config).
type SettingFunc func(ctx context.Context, key string) string

// DBSettings builds a SettingFunc that reads central_settings first and falls
// back to the bootstrap Config when the key is unset (or the read fails).
func DBSettings(q *store.Queries, fallback Config) SettingFunc {
	return func(ctx context.Context, key string) string {
		if v, err := q.GetSetting(ctx, key); err == nil && v != "" {
			return v
		}
		return fallback.value(key)
	}
}

func (c Config) value(key string) string {
	switch key {
	case SettingCFAccountID:
		return c.CloudflareAccountID
	case SettingCFAPIToken:
		return c.CloudflareAPIToken
	case SettingCFIDPGitHub:
		return c.CloudflareIDPGitHub
	case SettingCFIDPGoogle:
		return c.CloudflareIDPGoogle
	case SettingGlitchTipURL:
		return c.GlitchTipBaseURL
	case SettingGlitchTipToken:
		return c.GlitchTipToken
	case SettingGlitchTipOrg:
		return c.GlitchTipOrg
	case SettingGlitchTipTeam:
		return c.GlitchTipTeam
	case SettingVMURL:
		return c.VictoriaMetricsURL
	}
	return ""
}

// Service applies integration changes to the external APIs and records the
// resulting ids/values in the central's database. Clients are built per call
// from the current settings, so interactive changes take effect immediately.
type Service struct {
	q        *store.Queries
	cfg      Config
	settings SettingFunc
}

func NewService(q *store.Queries, cfg Config, settings SettingFunc) *Service {
	return &Service{q: q, cfg: cfg, settings: settings}
}

// Setting resolves an integration setting (DB first, env fallback).
func (s *Service) Setting(ctx context.Context, key string) string {
	if s.settings != nil {
		if v := s.settings(ctx, key); v != "" {
			return v
		}
	}
	return s.cfg.value(key)
}

func (s *Service) cloudflare(ctx context.Context) *Cloudflare {
	return NewCloudflare(s.Setting(ctx, SettingCFAccountID), s.Setting(ctx, SettingCFAPIToken),
		s.cfg.CloudflareBaseURL, s.Setting(ctx, SettingCFIDPGitHub), s.Setting(ctx, SettingCFIDPGoogle))
}

func (s *Service) glitchtip(ctx context.Context) *GlitchTip {
	return NewGlitchTip(s.Setting(ctx, SettingGlitchTipURL), s.Setting(ctx, SettingGlitchTipToken),
		s.Setting(ctx, SettingGlitchTipOrg), s.Setting(ctx, SettingGlitchTipTeam))
}

func (s *Service) CloudflareEnabled(ctx context.Context) bool { return s.cloudflare(ctx).Enabled() }
func (s *Service) GlitchTipEnabled(ctx context.Context) bool  { return s.glitchtip(ctx).Enabled() }

// AccessPolicy returns the stored access policy for an environment, or nil
// when none was configured (public).
func (s *Service) AccessPolicy(ctx context.Context, envID pgtype.UUID) (*store.AccessPolicy, error) {
	row, err := s.q.GetAccessPolicyForEnvironment(ctx, envID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// ApplyAccess updates the environment's Cloudflare Access application/policy to
// the requested state and persists the resulting ids. "public" and
// "verto_access" (enforced by the central's ForwardAuth endpoint, with the
// given required permission) delete any existing Cloudflare app.
func (s *Service) ApplyAccess(ctx context.Context, envID pgtype.UUID, name, domain, provider, rawEmails, requiredPermission string) (store.AccessPolicy, error) {
	switch provider {
	case "public", "verto_access", "otp", "github", "google":
	default:
		return store.AccessPolicy{}, ErrInvalidProvider
	}
	rules, canonical, err := ParseAllowList(rawEmails)
	if err != nil {
		return store.AccessPolicy{}, err
	}
	usesCloudflare := provider != "public" && provider != "verto_access"
	if !usesCloudflare {
		rules, canonical = nil, ""
	} else if len(rules) == 0 {
		return store.AccessPolicy{}, ErrNoAllowedEmails
	}

	existing, err := s.AccessPolicy(ctx, envID)
	if err != nil {
		return store.AccessPolicy{}, err
	}
	existingAppID, existingPolicyID := "", ""
	if existing != nil {
		existingAppID, existingPolicyID = existing.AppID, existing.PolicyID
	}

	var res AccessResult
	if s.cloudflare(ctx).Enabled() {
		cfProvider := provider
		if !usesCloudflare {
			cfProvider = "public"
		}
		res, err = s.cloudflare(ctx).ApplyAccess(ctx, AccessSpec{
			Name:             name,
			Domain:           domain,
			Provider:         cfProvider,
			Rules:            rules,
			ExistingAppID:    existingAppID,
			ExistingPolicyID: existingPolicyID,
		})
		if err != nil {
			return store.AccessPolicy{}, err
		}
	} else if usesCloudflare {
		return store.AccessPolicy{}, ErrCloudflareNotConfigured
	}

	if requiredPermission == "" {
		requiredPermission = "project:read"
	}
	row, err := s.q.UpsertAccessPolicy(ctx, store.UpsertAccessPolicyParams{
		EnvironmentID:      envID,
		Provider:           provider,
		AllowedEmails:      canonical,
		AppID:              res.AppID,
		Aud:                res.AUD,
		PolicyID:           res.PolicyID,
		RequiredPermission: requiredPermission,
	})
	if err != nil {
		return store.AccessPolicy{}, fmt.Errorf("record access policy: %w", err)
	}
	return row, nil
}

// SetAccessProxy records whether Verto wires the proxy for an environment
// ("auto") or the owner does ("manual"), and when the agent last confirmed it.
func (s *Service) SetAccessProxy(ctx context.Context, envID pgtype.UUID, mode string, forceHTTPS bool, enforcedAt *time.Time) (store.AccessPolicy, error) {
	var ts pgtype.Timestamptz
	if enforcedAt != nil {
		ts = pgtype.Timestamptz{Time: *enforcedAt, Valid: true}
	}
	return s.q.SetAccessPolicyProxy(ctx, store.SetAccessPolicyProxyParams{EnvironmentID: envID, ProxyMode: mode, ForceHttps: forceHTTPS, EnforcedAt: ts})
}

// EnsureGlitchTip idempotently provisions the GlitchTip project for an
// environment and stores its DSN. It is a no-op returning (nil, nil) when
// GlitchTip is not configured.
func (s *Service) EnsureGlitchTip(ctx context.Context, envID pgtype.UUID, workspace, app, env string) (*store.EnvironmentIntegration, error) {
	if !s.glitchtip(ctx).Enabled() {
		return nil, nil
	}
	existing, err := s.q.GetEnvironmentIntegration(ctx, store.GetEnvironmentIntegrationParams{
		EnvironmentID: envID, Kind: "glitchtip",
	})
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read glitchtip integration: %w", err)
	}
	proj, err := s.glitchtip(ctx).EnsureProjectForWorkspace(ctx, workspace, ProjectName(workspace, app, env))
	if err != nil {
		return nil, err
	}
	row, err := s.q.UpsertEnvironmentIntegration(ctx, store.UpsertEnvironmentIntegrationParams{
		EnvironmentID: envID,
		Kind:          "glitchtip",
		ExternalID:    proj.Slug,
		Value:         proj.DSN,
	})
	if err != nil {
		return nil, fmt.Errorf("record glitchtip integration: %w", err)
	}
	return &row, nil
}

// Integrations lists the environment's recorded integration values.
func (s *Service) Integrations(ctx context.Context, envID pgtype.UUID) ([]store.EnvironmentIntegration, error) {
	return s.q.ListEnvironmentIntegrationsForEnvironment(ctx, envID)
}

// Teardown removes the environment's external integration resources: the
// Cloudflare Access application (when one was created) and the Sentry/GlitchTip
// project (when one was provisioned). Missing resources are ignored so it is
// safe to retry; all failures are joined.
func (s *Service) Teardown(ctx context.Context, envID pgtype.UUID) error {
	return s.TeardownForWorkspace(ctx, envID, "")
}

// TeardownForWorkspace removes external integration resources for an
// environment, using the workspace slug to derive the Sentry/GlitchTip org
// directly when no explicit org override is configured.
func (s *Service) TeardownForWorkspace(ctx context.Context, envID pgtype.UUID, workspace string) error {
	var errs []error
	if s.cloudflare(ctx).Enabled() {
		pol, err := s.AccessPolicy(ctx, envID)
		if err != nil {
			errs = append(errs, fmt.Errorf("load access policy: %w", err))
		} else if pol != nil && pol.AppID != "" {
			if err := s.cloudflare(ctx).DeleteApp(ctx, pol.AppID); err != nil {
				errs = append(errs, fmt.Errorf("delete cloudflare access app %s: %w", pol.AppID, err))
			}
		}
	}
	gt := s.glitchtip(ctx)
	if gt.Enabled() {
		ints, err := s.Integrations(ctx, envID)
		if err != nil {
			errs = append(errs, fmt.Errorf("load integrations: %w", err))
		} else {
			effectiveOrg := gt.Org
			if effectiveOrg == "" && workspace != "" {
				effectiveOrg = slugify(workspace, "")
			}
			for _, in := range ints {
				if in.Kind != "glitchtip" || in.ExternalID == "" {
					continue
				}
				var derr error
				if effectiveOrg != "" {
					derr = gt.DeleteProjectIn(ctx, effectiveOrg, in.ExternalID)
				} else {
					derr = gt.DeleteProject(ctx, in.ExternalID)
				}
				if derr != nil {
					errs = append(errs, fmt.Errorf("delete sentry/glitchtip project %s: %w", in.ExternalID, derr))
				}
			}
		}
	}
	return errors.Join(errs...)
}
