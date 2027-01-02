package instance

import (
	"context"
	"sync"

	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// RecipeSource picks the GitHub App stored by onboarding at request time and
// falls back to the source built from the environment.
type RecipeSource struct {
	svc      *Service
	fallback deploy.RecipeSource

	mu     sync.Mutex
	key    [3]string
	github *deploy.GitHubSource
}

// NewRecipeSource builds the central's recipe source. GitHub credentials in
// the environment win; otherwise the stored GitHub App is used as soon as it
// is configured, without a restart.
func NewRecipeSource(q *store.Queries, cfg config.Config) (deploy.RecipeSource, error) {
	src, err := deploy.NewRecipeSource(cfg)
	if err != nil {
		return nil, err
	}
	if _, onDisk := src.(deploy.FileSource); !onDisk {
		return src, nil
	}
	return &RecipeSource{svc: New(q, cfg), fallback: src}, nil
}

// Current returns the source in effect right now.
func (r *RecipeSource) Current(ctx context.Context) (deploy.RecipeSource, error) {
	db, err := r.svc.settings(ctx)
	if err != nil {
		return nil, err
	}
	key := [3]string{db[KeyAppID], db[KeyAppInstallationID], db[KeyAppPrivateKey]}
	if key[0] == "" {
		return r.fallback, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Reuse the source while the settings are unchanged: it caches tokens.
	if r.github == nil || r.key != key {
		tokens, err := appTokenSource(key[0], key[1], key[2], r.svc.cfg.GitHubAPIURL)
		if err != nil {
			return nil, err
		}
		r.key, r.github = key, deploy.NewGitHubSource(r.svc.cfg.GitHubAPIURL, tokens)
	}
	return r.github, nil
}

func (r *RecipeSource) Load(ctx context.Context, repo, path, ref string) (*deploy.Recipe, error) {
	src, err := r.Current(ctx)
	if err != nil {
		return nil, err
	}
	return src.Load(ctx, repo, path, ref)
}

// ListOrgInstallations lists the stored GitHub App's organizations.
func (r *RecipeSource) ListOrgInstallations(ctx context.Context) ([]deploy.AppOrgInstallation, error) {
	src, err := r.Current(ctx)
	if err != nil {
		return nil, err
	}
	if gh, ok := src.(*deploy.GitHubSource); ok {
		return gh.ListOrgInstallations(ctx)
	}
	return nil, nil
}
