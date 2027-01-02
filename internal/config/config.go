// Package config centralizes configuration coming from the environment.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// central (verto serve)
	Addr        string
	DatabaseURL string

	// agent (verto agent)
	CentralURL string
	Cluster    string
	AgentToken string
	DryRun     bool
	// KubectlContext is the kubeconfig context the agent applies to
	// (e.g. k3d-dev-a). Empty means the kubectl default context.
	KubectlContext string
	// AgentServicesNamespace restricts which Kubernetes namespace the agent
	// may read in-cluster service admin Secrets from (default "verto-services").
	AgentServicesNamespace string
	// SealedSecretsControllerNamespace / SealedSecretsControllerName locate
	// the Bitnami sealed-secrets controller Service the agent asks for its
	// public sealing certificate (defaults match the upstream manifests).
	SealedSecretsControllerNamespace string
	SealedSecretsControllerName      string

	// recipe source: GitHub Contents API when a GitHub App (or token) is
	// configured, otherwise the local disk (file://) in dev.
	RecipeRoot              string
	GitHubAppID             int64
	GitHubAppPrivateKeyFile string
	GitHubInstallationID    int64
	GitHubToken             string
	GitHubAPIURL            string

	// managed provisioning: admin endpoints configured once on the central.
	// Empty disables the corresponding provisioner.
	PGAdminDSN       string
	RedisAdminURL    string
	GarageAdminURL   string
	GarageAdminToken string
	S3Endpoint       string
	S3Region         string
	PGPublicHost     string
	PGPublicPort     string
	RedisPublicHost  string
	RedisPublicPort  string
	// BackupDir receives prior pg_dump backups before an environment's
	// Postgres database is dropped on removal.
	BackupDir string
	// BackupMaxUploadMB caps a control-plane backup file uploaded for restore.
	BackupMaxUploadMB int64

	// per-environment integrations (empty disables the integration).
	CloudflareAccountID string
	CloudflareAPIToken  string
	CloudflareAPIURL    string
	CloudflareIDPGitHub string
	CloudflareIDPGoogle string
	GlitchTipURL        string
	GlitchTipToken      string
	GlitchTipOrg        string
	GlitchTipTeam       string
	VictoriaMetricsURL  string

	// UI authentication via GitHub OAuth. Values set here override what
	// first-access onboarding stored in the database.
	GitHubOAuthClientID     string
	GitHubOAuthClientSecret string
	GitHubOAuthURL          string
	GitHubOAuthRedirectURL  string
	AuthSecret              string
	GitHubAllowedOrgs       string
	// AuthMode selects who the UI serves (see the AuthMode constants).
	AuthMode string

	// GitHub Actions OIDC deploy authentication (keyless deploys).
	// PublicURL is the external base URL of the central (also used as the
	// default OIDC audience when OIDCAudience is unset).
	PublicURL    string
	OIDCAudience string
	OIDCIssuer   string
	OIDCJWKSURL  string

	// AuditRetentionDays is how long audit entries are kept (0 = forever).
	AuditRetentionDays int

	// how long the agent holds a poll request without a job (long-poll).
	PollHold time.Duration
}

// UI authentication modes (VERTO_AUTH_MODE).
const (
	// AuthModeUnset is the zero value for embedded servers and tests: login is
	// required only when GitHub OAuth credentials are configured.
	AuthModeUnset = ""
	// AuthModeAuto is the default of the verto binary: a fresh instance starts
	// at /onboarding, and login is required from then on.
	AuthModeAuto = "auto"
	// AuthModeOpen disables authentication entirely (local development only).
	AuthModeOpen = "open"
)

// EffectiveOIDCAudience returns the expected JWT audience for GitHub Actions
// OIDC verification, preferring VERTO_OIDC_AUDIENCE, then VERTO_PUBLIC_URL.
// Returns "" (fail-closed) when neither is explicitly configured so an
// unconfigured central never accepts tokens minted for a shared default URL.
func (c Config) EffectiveOIDCAudience() string {
	for _, v := range []string{c.OIDCAudience, c.PublicURL} {
		if trimmed := strings.TrimRight(strings.TrimSpace(v), "/"); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func Load() Config {
	return Config{
		Addr:                             getenv("VERTO_ADDR", ":8080"),
		DatabaseURL:                      getenv("VERTO_DATABASE_URL", "postgres://verto:verto@localhost:5432/verto?sslmode=disable"),
		CentralURL:                       getenv("VERTO_CENTRAL_URL", "http://localhost:8080"),
		Cluster:                          getenv("VERTO_CLUSTER", "cluster01"),
		AgentToken:                       getenv("VERTO_AGENT_TOKEN", ""),
		DryRun:                           getenvBool("VERTO_AGENT_DRY_RUN", false),
		KubectlContext:                   getenv("VERTO_AGENT_KUBECTL_CONTEXT", ""),
		AgentServicesNamespace:           getenv("VERTO_AGENT_SERVICES_NAMESPACE", "verto-services"),
		SealedSecretsControllerNamespace: getenv("VERTO_SEALED_SECRETS_NAMESPACE", "kube-system"),
		SealedSecretsControllerName:      getenv("VERTO_SEALED_SECRETS_CONTROLLER", "sealed-secrets-controller"),
		RecipeRoot:                       getenv("VERTO_RECIPE_ROOT", "examples/dev"),
		GitHubAppID:                      getenvInt64("VERTO_GITHUB_APP_ID", 0),
		GitHubAppPrivateKeyFile:          getenv("VERTO_GITHUB_APP_PRIVATE_KEY_FILE", ""),
		GitHubInstallationID:             getenvInt64("VERTO_GITHUB_INSTALLATION_ID", 0),
		GitHubToken:                      getenv("VERTO_GITHUB_TOKEN", ""),
		GitHubAPIURL:                     getenv("VERTO_GITHUB_API_URL", "https://api.github.com"),
		PGAdminDSN:                       getenv("VERTO_PG_ADMIN_DSN", ""),
		RedisAdminURL:                    getenv("VERTO_REDIS_ADMIN_URL", ""),
		GarageAdminURL:                   getenv("VERTO_GARAGE_ADMIN_URL", ""),
		GarageAdminToken:                 getenv("VERTO_GARAGE_ADMIN_TOKEN", ""),
		S3Endpoint:                       getenv("VERTO_S3_ENDPOINT", ""),
		S3Region:                         getenv("VERTO_S3_REGION", ""),
		PGPublicHost:                     getenv("VERTO_PG_PUBLIC_HOST", ""),
		PGPublicPort:                     getenv("VERTO_PG_PUBLIC_PORT", ""),
		RedisPublicHost:                  getenv("VERTO_REDIS_PUBLIC_HOST", ""),
		RedisPublicPort:                  getenv("VERTO_REDIS_PUBLIC_PORT", ""),
		BackupDir:                        getenv("VERTO_BACKUP_DIR", "backups"),
		BackupMaxUploadMB:                getenvInt64("VERTO_BACKUP_MAX_UPLOAD_MB", 50),
		CloudflareAccountID:              getenv("VERTO_CF_ACCOUNT_ID", ""),
		CloudflareAPIToken:               getenv("VERTO_CF_API_TOKEN", ""),
		CloudflareAPIURL:                 getenv("VERTO_CF_API_URL", ""),
		CloudflareIDPGitHub:              getenv("VERTO_CF_IDP_GITHUB", ""),
		CloudflareIDPGoogle:              getenv("VERTO_CF_IDP_GOOGLE", ""),
		GlitchTipURL:                     getenv("VERTO_GLITCHTIP_URL", ""),
		GlitchTipToken:                   getenv("VERTO_GLITCHTIP_TOKEN", ""),
		GlitchTipOrg:                     getenv("VERTO_GLITCHTIP_ORG", ""),
		GlitchTipTeam:                    getenv("VERTO_GLITCHTIP_TEAM", ""),
		VictoriaMetricsURL:               getenv("VERTO_VM_URL", ""),
		GitHubOAuthClientID:              getenv("VERTO_GITHUB_OAUTH_CLIENT_ID", ""),
		GitHubOAuthClientSecret:          getenv("VERTO_GITHUB_OAUTH_CLIENT_SECRET", ""),
		GitHubOAuthURL:                   getenv("VERTO_GITHUB_OAUTH_URL", "https://github.com"),
		GitHubOAuthRedirectURL:           getenv("VERTO_GITHUB_OAUTH_REDIRECT_URL", ""),
		AuthSecret:                       getenv("VERTO_AUTH_SECRET", ""),
		GitHubAllowedOrgs:                getenv("VERTO_GITHUB_ALLOWED_ORGS", ""),
		AuthMode:                         getenv("VERTO_AUTH_MODE", AuthModeAuto),
		PublicURL:                        getenv("VERTO_PUBLIC_URL", ""),
		OIDCAudience:                     getenv("VERTO_OIDC_AUDIENCE", ""),
		OIDCIssuer:                       getenv("VERTO_OIDC_ISSUER", "https://token.actions.githubusercontent.com"),
		OIDCJWKSURL:                      getenv("VERTO_OIDC_JWKS_URL", "https://token.actions.githubusercontent.com/.well-known/jwks"),
		AuditRetentionDays:               int(getenvInt64("VERTO_AUDIT_RETENTION_DAYS", 180)),
		PollHold:                         25 * time.Second,
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return def
		}
		return n
	}
	return def
}

func getenvBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return def
		}
		return b
	}
	return def
}
