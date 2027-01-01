package integrations

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Config configures the external integrations (empty values disable them).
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
}

// Service applies integration changes to the external APIs and records the
// resulting ids/values in the central's database.
type Service struct {
	q  *store.Queries
	cf *Cloudflare
	gt *GlitchTip
}

func NewService(q *store.Queries, cfg Config) *Service {
	return &Service{
		q: q,
		cf: NewCloudflare(cfg.CloudflareAccountID, cfg.CloudflareAPIToken, cfg.CloudflareBaseURL,
			cfg.CloudflareIDPGitHub, cfg.CloudflareIDPGoogle),
		gt: NewGlitchTip(cfg.GlitchTipBaseURL, cfg.GlitchTipToken, cfg.GlitchTipOrg, cfg.GlitchTipTeam),
	}
}

func (s *Service) CloudflareEnabled() bool { return s.cf.Enabled() }
func (s *Service) GlitchTipEnabled() bool  { return s.gt.Enabled() }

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
// the requested state and persists the resulting ids. "public" deletes any
// existing app and records the public provider.
func (s *Service) ApplyAccess(ctx context.Context, envID pgtype.UUID, name, domain, provider, rawEmails string) (store.AccessPolicy, error) {
	switch provider {
	case "public", "otp", "github", "google":
	default:
		return store.AccessPolicy{}, ErrInvalidProvider
	}
	rules, canonical, err := ParseAllowList(rawEmails)
	if err != nil {
		return store.AccessPolicy{}, err
	}
	if provider == "public" {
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
	if s.cf.Enabled() {
		res, err = s.cf.ApplyAccess(ctx, AccessSpec{
			Name:             name,
			Domain:           domain,
			Provider:         provider,
			Rules:            rules,
			ExistingAppID:    existingAppID,
			ExistingPolicyID: existingPolicyID,
		})
		if err != nil {
			return store.AccessPolicy{}, err
		}
	} else if provider != "public" {
		return store.AccessPolicy{}, ErrCloudflareNotConfigured
	}

	row, err := s.q.UpsertAccessPolicy(ctx, store.UpsertAccessPolicyParams{
		EnvironmentID: envID,
		Provider:      provider,
		AllowedEmails: canonical,
		AppID:         res.AppID,
		Aud:           res.AUD,
		PolicyID:      res.PolicyID,
	})
	if err != nil {
		return store.AccessPolicy{}, fmt.Errorf("record access policy: %w", err)
	}
	return row, nil
}

// EnsureGlitchTip idempotently provisions the GlitchTip project for an
// environment and stores its DSN. It is a no-op returning (nil, nil) when
// GlitchTip is not configured.
func (s *Service) EnsureGlitchTip(ctx context.Context, envID pgtype.UUID, workspace, app, env string) (*store.EnvironmentIntegration, error) {
	if !s.gt.Enabled() {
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
	proj, err := s.gt.EnsureProject(ctx, ProjectName(workspace, app, env))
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
// Cloudflare Access application (when one was created) and the GlitchTip
// project (when one was provisioned). Missing resources are ignored so it is
// safe to retry; all failures are joined.
func (s *Service) Teardown(ctx context.Context, envID pgtype.UUID) error {
	var errs []error
	if s.cf.Enabled() {
		pol, err := s.AccessPolicy(ctx, envID)
		if err != nil {
			errs = append(errs, fmt.Errorf("load access policy: %w", err))
		} else if pol != nil && pol.AppID != "" {
			if err := s.cf.DeleteApp(ctx, pol.AppID); err != nil {
				errs = append(errs, fmt.Errorf("delete cloudflare access app %s: %w", pol.AppID, err))
			}
		}
	}
	if s.gt.Enabled() {
		ints, err := s.Integrations(ctx, envID)
		if err != nil {
			errs = append(errs, fmt.Errorf("load integrations: %w", err))
		} else {
			for _, in := range ints {
				if in.Kind != "glitchtip" || in.ExternalID == "" {
					continue
				}
				if err := s.gt.DeleteProject(ctx, in.ExternalID); err != nil {
					errs = append(errs, fmt.Errorf("delete glitchtip project %s: %w", in.ExternalID, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}
