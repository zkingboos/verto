package deploy

import (
	"fmt"
	"os"

	"github.com/zkingboos/verto/internal/config"
)

// NewRecipeSource picks the recipe source from config: a GitHub App (or a
// static GitHub token, for dev) uses the Contents API; otherwise the local
// disk under RecipeRoot (file://) is used.
func NewRecipeSource(cfg config.Config) (RecipeSource, error) {
	if cfg.GitHubAppID != 0 || cfg.GitHubAppPrivateKeyFile != "" {
		if cfg.GitHubAppID <= 0 {
			return nil, fmt.Errorf("VERTO_GITHUB_APP_ID is required with VERTO_GITHUB_APP_PRIVATE_KEY_FILE")
		}
		if cfg.GitHubAppPrivateKeyFile == "" {
			return nil, fmt.Errorf("VERTO_GITHUB_APP_PRIVATE_KEY_FILE is required with VERTO_GITHUB_APP_ID")
		}
		pemBytes, err := os.ReadFile(cfg.GitHubAppPrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("read github app private key: %w", err)
		}
		tokens, err := NewGitHubAppTokenSource(cfg.GitHubAppID, cfg.GitHubInstallationID, pemBytes, cfg.GitHubAPIURL, nil)
		if err != nil {
			return nil, err
		}
		return NewGitHubSource(cfg.GitHubAPIURL, tokens), nil
	}
	if cfg.GitHubToken != "" {
		return NewGitHubSource(cfg.GitHubAPIURL, StaticTokenSource{TokenValue: cfg.GitHubToken}), nil
	}
	return FileSource{Root: cfg.RecipeRoot}, nil
}
