// Package services implements the 2-layer Managed / Shared Services provider
// model: every service kind (postgres, redis, s3, sentry, monitoring_metrics,
// monitoring_logs, registry) can be configured as either:
//   - external: shared across clusters via a Cluster Targeting Rule
//     (all / all_excluding / only).
//   - in_cluster: bound to one cluster, reachable over ClusterIP DNS by that
//     cluster's Verto Agent using admin credentials kept in in-cluster
//     Kubernetes Secrets (central never stores in-cluster data-plane admin
//     credentials).
package services

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/zkingboos/verto/internal/store"
	"gopkg.in/yaml.v3"
)

// Supported service provider kinds.
const (
	KindPostgres          = "postgres"
	KindRedis             = "redis"
	KindS3                = "s3"
	KindSentry            = "sentry"
	KindMonitoringMetrics = "monitoring_metrics"
	KindMonitoringLogs    = "monitoring_logs"
	KindRegistry          = "registry"
)

// Supported provider scopes (2-layer model).
const (
	ScopeExternal  = "external"
	ScopeInCluster = "in_cluster"
)

// Supported cluster targeting modes for external providers.
const (
	TargetAll          = "all"
	TargetAllExcluding = "all_excluding"
	TargetOnly         = "only"
)

// AllKinds lists every supported service kind in display order.
var AllKinds = []string{
	KindPostgres,
	KindRedis,
	KindS3,
	KindSentry,
	KindMonitoringMetrics,
	KindMonitoringLogs,
	KindRegistry,
}

// KindLabel returns a human-readable label for a service kind.
func KindLabel(kind string) string {
	switch kind {
	case KindPostgres:
		return "PostgreSQL"
	case KindRedis:
		return "Redis"
	case KindS3:
		return "S3 / Object Storage"
	case KindSentry:
		return "Sentry / Error Tracking"
	case KindMonitoringMetrics:
		return "Metrics (Prometheus / VictoriaMetrics)"
	case KindMonitoringLogs:
		return "Logs (Loki / VictoriaLogs)"
	case KindRegistry:
		return "Container Registry"
	default:
		return kind
	}
}

// ValidKind reports whether kind is a supported service provider kind.
func ValidKind(kind string) bool {
	for _, k := range AllKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// ValidScope reports whether scope is external or in_cluster.
func ValidScope(scope string) bool {
	return scope == ScopeExternal || scope == ScopeInCluster
}

// ValidTargetMode reports whether mode is a supported cluster targeting mode.
func ValidTargetMode(mode string) bool {
	return mode == TargetAll || mode == TargetAllExcluding || mode == TargetOnly
}

// Credentials holds optional secret fields for an external service provider.
// In-cluster providers NEVER store credentials in central; their
// credentials_json is always empty ({}).
type Credentials struct {
	AdminDSN        string `json:"admin_dsn,omitempty"`
	AdminURL        string `json:"admin_url,omitempty"`
	AdminToken      string `json:"admin_token,omitempty"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	Token           string `json:"token,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	AuthHeader      string `json:"auth_header,omitempty"`
}

// IsEmpty reports whether all credential fields are empty.
func (c Credentials) IsEmpty() bool {
	return c.AdminDSN == "" &&
		c.AdminURL == "" &&
		c.AdminToken == "" &&
		c.Username == "" &&
		c.Password == "" &&
		c.Token == "" &&
		c.AccessKeyID == "" &&
		c.SecretAccessKey == "" &&
		c.AuthHeader == ""
}

// Config holds non-secret metadata for a service provider.
type Config struct {
	ProviderFlavor string `json:"provider_flavor,omitempty"` // e.g. victoriametrics, prometheus, loki, victorialogs, garage, minio, r2, supabase, neon
	Region         string `json:"region,omitempty"`
	S3Endpoint     string `json:"s3_endpoint,omitempty"`
	PublicHost     string `json:"public_host,omitempty"`
	PublicPort     string `json:"public_port,omitempty"`
	Org            string `json:"org,omitempty"`
	Team           string `json:"team,omitempty"`
	SecretName     string `json:"secret_name,omitempty"` // target K8s imagePullSecret name for registries
	Namespace      string `json:"namespace,omitempty"`   // optional default namespace for registry sync
	// RedisIsolation (redis providers) is the mode NEW environments get:
	// "" / "prefix" (key prefix ACL) or "database" (one logical database per
	// environment; needs Valkey 9.1+). Existing environments keep their mode.
	RedisIsolation string `json:"redis_isolation,omitempty"`
}

// Provider is the domain representation of a service_providers row.
type Provider struct {
	ID             string
	Name           string
	Kind           string
	Scope          string
	ClusterName    string
	TargetMode     string
	TargetClusters []string
	Endpoint       string
	SecretRef      string
	Credentials    Credentials
	Config         Config
	Enabled        bool
}

// FromStore converts a sqlc ServiceProvider row into a domain Provider.
func FromStore(row store.ServiceProvider) Provider {
	var creds Credentials
	if len(row.CredentialsJson) > 0 {
		_ = json.Unmarshal(row.CredentialsJson, &creds)
	}
	var cfg Config
	if len(row.ConfigJson) > 0 {
		_ = json.Unmarshal(row.ConfigJson, &cfg)
	}
	targets := make([]string, 0, len(row.TargetClusters))
	for _, c := range row.TargetClusters {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			targets = append(targets, trimmed)
		}
	}
	return Provider{
		Name:           row.Name,
		Kind:           row.Kind,
		Scope:          row.Scope,
		ClusterName:    row.ClusterName,
		TargetMode:     row.TargetMode,
		TargetClusters: targets,
		Endpoint:       row.Endpoint,
		SecretRef:      row.SecretRef,
		Credentials:    creds,
		Config:         cfg,
		Enabled:        row.Enabled,
	}
}

// MatchesCluster reports whether this provider applies to clusterName.
// Cluster names are trimmed and compared case-insensitively so targeting rules
// cannot be bypassed by whitespace or casing differences.
//
// For in_cluster providers, it matches iff clusterName equals ClusterName.
// For external providers, it evaluates the Cluster Targeting Rule:
//   - all: matches any non-empty clusterName
//   - all_excluding: matches any non-empty clusterName NOT in TargetClusters
//   - only: matches iff clusterName IS in TargetClusters
func (p Provider) MatchesCluster(clusterName string) bool {
	cluster := strings.ToLower(strings.TrimSpace(clusterName))
	if cluster == "" {
		return false
	}
	if p.Scope == ScopeInCluster {
		bound := strings.ToLower(strings.TrimSpace(p.ClusterName))
		return bound != "" && bound == cluster
	}
	switch p.TargetMode {
	case TargetAll:
		return true
	case TargetAllExcluding:
		for _, excluded := range p.TargetClusters {
			if strings.ToLower(strings.TrimSpace(excluded)) == cluster {
				return false
			}
		}
		return true
	case TargetOnly:
		for _, allowed := range p.TargetClusters {
			if strings.ToLower(strings.TrimSpace(allowed)) == cluster {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// MatchesClusterRow is a convenience helper operating directly on a store row.
func MatchesClusterRow(row store.ServiceProvider, clusterName string) bool {
	return FromStore(row).MatchesCluster(clusterName)
}

// ResolveForCluster picks the highest-precedence enabled provider of kind for
// clusterName. Precedence:
//  1. Enabled in_cluster provider bound to clusterName
//  2. Enabled external provider whose targeting rule matches clusterName
//     (preferring more specific targeting: only > all_excluding > all, then name)
//  3. None (caller falls back to legacy global env / central_settings)
func ResolveForCluster(rows []store.ServiceProvider, clusterName, kind string) (store.ServiceProvider, bool) {
	var inCluster []store.ServiceProvider
	var external []store.ServiceProvider
	for _, r := range rows {
		if !r.Enabled || r.Kind != kind {
			continue
		}
		if !MatchesClusterRow(r, clusterName) {
			continue
		}
		if r.Scope == ScopeInCluster {
			inCluster = append(inCluster, r)
		} else {
			external = append(external, r)
		}
	}
	if len(inCluster) > 0 {
		sort.Slice(inCluster, func(i, j int) bool { return inCluster[i].Name < inCluster[j].Name })
		return inCluster[0], true
	}
	if len(external) > 0 {
		sort.Slice(external, func(i, j int) bool {
			pi, pj := targetPriority(external[i].TargetMode), targetPriority(external[j].TargetMode)
			if pi != pj {
				return pi < pj
			}
			return external[i].Name < external[j].Name
		})
		return external[0], true
	}
	return store.ServiceProvider{}, false
}

func targetPriority(mode string) int {
	switch mode {
	case TargetOnly:
		return 0
	case TargetAllExcluding:
		return 1
	default:
		return 2
	}
}

// ResolveRegistriesForCluster returns all enabled container registry providers
// matching clusterName (in-cluster first, then external, sorted by name).
func ResolveRegistriesForCluster(rows []store.ServiceProvider, clusterName string) []store.ServiceProvider {
	var out []store.ServiceProvider
	for _, r := range rows {
		if !r.Enabled || r.Kind != KindRegistry {
			continue
		}
		if MatchesClusterRow(r, clusterName) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == ScopeInCluster
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ResolveAllForCluster returns every enabled provider that applies to
// clusterName, indicating for non-registry kinds whether it is the active
// winner or overridden by an in-cluster provider.
type EffectiveProvider struct {
	Row        store.ServiceProvider
	Overridden bool
}

func ResolveAllForCluster(rows []store.ServiceProvider, clusterName string) []EffectiveProvider {
	winners := map[string]string{}
	for _, kind := range AllKinds {
		if kind == KindRegistry {
			continue
		}
		if win, ok := ResolveForCluster(rows, clusterName, kind); ok {
			winners[kind] = win.Name
		}
	}
	var out []EffectiveProvider
	for _, r := range rows {
		if !r.Enabled || !MatchesClusterRow(r, clusterName) {
			continue
		}
		overridden := false
		if r.Kind != KindRegistry {
			if w, ok := winners[r.Kind]; ok && w != r.Name {
				overridden = true
			}
		}
		out = append(out, EffectiveProvider{Row: r, Overridden: overridden})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Row.Kind != out[j].Row.Kind {
			return kindOrder(out[i].Row.Kind) < kindOrder(out[j].Row.Kind)
		}
		if out[i].Overridden != out[j].Overridden {
			return !out[i].Overridden
		}
		if out[i].Row.Scope != out[j].Row.Scope {
			return out[i].Row.Scope == ScopeInCluster
		}
		return out[i].Row.Name < out[j].Row.Name
	})
	return out
}

func kindOrder(kind string) int {
	for i, k := range AllKinds {
		if k == kind {
			return i
		}
	}
	return len(AllKinds)
}

// ---- Validation ----

var (
	namePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	k8sNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// ValidateK8sName validates a Kubernetes DNS-1123 label (used for namespaces,
// Secret names, and secret_ref names) so values can never start with '-' or
// inject kubectl flags or cross-namespace paths.
func ValidateK8sName(name string) error {
	if !k8sNamePattern.MatchString(name) {
		return fmt.Errorf("invalid kubernetes name %q: must match ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$", name)
	}
	return nil
}

// ValidateSecretRef validates a secret_ref ("<secret>" or "<namespace>/<secret>")
// ensuring every segment is a valid DNS-1123 Kubernetes name.
func ValidateSecretRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	parts := strings.Split(ref, "/")
	if len(parts) > 2 {
		return fmt.Errorf("invalid secret_ref %q: expected <secret> or <namespace>/<secret>", ref)
	}
	for _, part := range parts {
		if err := ValidateK8sName(part); err != nil {
			return fmt.Errorf("invalid secret_ref %q: %w", ref, err)
		}
	}
	return nil
}

// ValidateServiceBaseURL validates an HTTP(S) base URL for HTTP-backed service
// providers (monitoring, sentry, S3), requiring http/https scheme, non-empty
// host, and no query string or fragment.
func ValidateServiceBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("service URL is required")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return errors.New("service URL must not contain control characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid service URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("service URL scheme %q not allowed: must be http or https", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("service URL must include a non-empty host")
	}
	if u.RawQuery != "" || strings.Contains(raw, "?") {
		return errors.New("service base URL must not contain a query string")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return errors.New("service base URL must not contain a fragment")
	}
	return nil
}

// NormalizeTargets deduplicates, trims, and sorts a list of cluster names.
func NormalizeTargets(clusters []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(clusters))
	for _, c := range clusters {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		key := strings.ToLower(c)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Validate validates a Provider before persistence.
func Validate(p *Provider) error {
	p.Name = strings.TrimSpace(strings.ToLower(p.Name))
	if !namePattern.MatchString(p.Name) {
		return errors.New("provider name must be lowercase letters, digits, '.', '_' or '-' (1-63 chars)")
	}
	if !ValidKind(p.Kind) {
		return fmt.Errorf("unsupported service kind %q", p.Kind)
	}
	if !ValidScope(p.Scope) {
		return fmt.Errorf("unsupported scope %q (must be external or in_cluster)", p.Scope)
	}
	p.Endpoint = strings.TrimSpace(p.Endpoint)
	p.SecretRef = strings.TrimSpace(p.SecretRef)
	p.ClusterName = strings.TrimSpace(p.ClusterName)

	if err := ValidateSecretRef(p.SecretRef); err != nil {
		return err
	}
	if p.Config.SecretName != "" {
		if err := ValidateK8sName(p.Config.SecretName); err != nil {
			return fmt.Errorf("config secret_name: %w", err)
		}
	}
	if p.Config.Namespace != "" {
		if err := ValidateK8sName(p.Config.Namespace); err != nil {
			return fmt.Errorf("config namespace: %w", err)
		}
	}

	switch p.Config.RedisIsolation {
	case "":
	case "prefix", "database":
		if p.Kind != KindRedis {
			return errors.New("config redis_isolation only applies to redis providers")
		}
	default:
		return fmt.Errorf("config redis_isolation %q must be prefix or database", p.Config.RedisIsolation)
	}

	if p.Scope == ScopeInCluster {
		if p.ClusterName == "" {
			return errors.New("cluster_name is required for in_cluster providers")
		}
		if !p.Credentials.IsEmpty() {
			return errors.New("in_cluster providers must not store credentials in central; use secret_ref")
		}
		p.TargetMode = TargetOnly
		p.TargetClusters = []string{}
		if p.Endpoint == "" {
			return errors.New("in-cluster endpoint is required")
		}
	} else {
		p.ClusterName = ""
		if p.TargetMode == "" {
			p.TargetMode = TargetAll
		}
		if !ValidTargetMode(p.TargetMode) {
			return fmt.Errorf("unsupported target_mode %q", p.TargetMode)
		}
		p.TargetClusters = NormalizeTargets(p.TargetClusters)
		if (p.TargetMode == TargetOnly || p.TargetMode == TargetAllExcluding) && len(p.TargetClusters) == 0 {
			return fmt.Errorf("target_clusters must be non-empty when target_mode is %q", p.TargetMode)
		}
		if p.TargetMode == TargetAll {
			p.TargetClusters = []string{}
		}
		if p.Endpoint == "" && p.Credentials.AdminDSN == "" && p.Credentials.AdminURL == "" {
			return errors.New("endpoint (or admin connection URL) is required")
		}
	}

	if p.Endpoint != "" {
		switch p.Kind {
		case KindMonitoringMetrics, KindMonitoringLogs, KindSentry, KindS3:
			if err := ValidateServiceBaseURL(p.Endpoint); err != nil {
				return err
			}
		case KindRegistry:
			if strings.Contains(p.Endpoint, "://") {
				if err := ValidateServiceBaseURL(p.Endpoint); err != nil {
					return err
				}
			} else if strings.ContainsAny(p.Endpoint, " \t\r\n?#") {
				return errors.New("registry endpoint must not contain whitespace, query, or fragment")
			}
		default:
			if strings.ContainsAny(p.Endpoint, " \t\r\n") {
				return errors.New("endpoint must not contain whitespace")
			}
		}
	}
	return nil
}

// ---- Credential Masking ----

// MaskedCredentials summarizes configured credentials without ever exposing
// raw secrets, passwords, or tokens to API/Inertia responses.
type MaskedCredentials struct {
	HasCredentials bool   `json:"has_credentials"`
	HasAdminDSN    bool   `json:"has_admin_dsn,omitempty"`
	HasAdminURL    bool   `json:"has_admin_url,omitempty"`
	HasAdminToken  bool   `json:"has_admin_token,omitempty"`
	Username       string `json:"username,omitempty"`
	HasPassword    bool   `json:"has_password,omitempty"`
	HasToken       bool   `json:"has_token,omitempty"`
	HasAccessKey   bool   `json:"has_access_key,omitempty"`
	HasAuthHeader  bool   `json:"has_auth_header,omitempty"`
	Preview        string `json:"preview,omitempty"`
}

// MaskCredentials strips all secret material and returns a safe summary.
func MaskCredentials(c Credentials) MaskedCredentials {
	m := MaskedCredentials{
		HasCredentials: !c.IsEmpty(),
		HasAdminDSN:    c.AdminDSN != "",
		HasAdminURL:    c.AdminURL != "",
		HasAdminToken:  c.AdminToken != "",
		Username:       c.Username,
		HasPassword:    c.Password != "",
		HasToken:       c.Token != "",
		HasAccessKey:   c.AccessKeyID != "" || c.SecretAccessKey != "",
		HasAuthHeader:  c.AuthHeader != "",
	}
	if m.HasCredentials {
		m.Preview = "••••••••"
	}
	return m
}

// MaskEndpoint redacts any embedded credentials (both user:pass@host and
// colon-less token@host) in a URL/DSN so it is safe to display in UI tables
// and API payloads. Fails closed to "[redacted]" on unparseable URLs or
// control characters.
func MaskEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "[redacted]"
		}
	}
	if !strings.Contains(raw, "://") {
		if strings.Contains(raw, "@") {
			return "[redacted]"
		}
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[redacted]"
	}
	if u.User == nil {
		return raw
	}
	if _, hasPass := u.User.Password(); hasPass {
		u.User = url.UserPassword(u.User.Username(), "REDACTED")
	} else {
		// Colon-less userinfo (e.g. https://secret-token@host) is treated as a secret token.
		u.User = url.User("REDACTED")
	}
	return u.String()
}

// ---- Container Registry Pull Secret ----

var slugInvalid = regexp.MustCompile(`[^a-z0-9-]+`)

// RegistrySecretName derives a valid Kubernetes Secret name for a registry
// provider (using config.secret_name when set, otherwise verto-registry-<name>).
func RegistrySecretName(providerName, configured string) string {
	name := strings.TrimSpace(strings.ToLower(configured))
	if name == "" {
		name = "verto-registry-" + strings.ToLower(providerName)
	}
	name = slugInvalid.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if name == "" {
		name = "verto-registry"
	}
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	return name
}

// BuildDockerConfigJSON builds the JSON payload for a Kubernetes
// kubernetes.io/dockerconfigjson Secret.
func BuildDockerConfigJSON(registryURL, username, password string) ([]byte, error) {
	server := strings.TrimSpace(registryURL)
	if server == "" {
		return nil, errors.New("registry URL is required")
	}
	authVal := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	doc := map[string]any{
		"auths": map[string]any{
			server: map[string]string{
				"username": username,
				"password": password,
				"auth":     authVal,
			},
		},
	}
	return json.Marshal(doc)
}

// RegistryPullSecretManifest renders a Kubernetes kubernetes.io/dockerconfigjson
// Secret YAML manifest for a namespace.
func RegistryPullSecretManifest(namespace, secretName, registryURL, username, password string) (string, error) {
	if err := ValidateK8sName(namespace); err != nil {
		return "", fmt.Errorf("namespace: %w", err)
	}
	if err := ValidateK8sName(secretName); err != nil {
		return "", fmt.Errorf("secret_name: %w", err)
	}
	cfgJSON, err := BuildDockerConfigJSON(registryURL, username, password)
	if err != nil {
		return "", err
	}
	sec := struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			Name      string            `yaml:"name"`
			Namespace string            `yaml:"namespace"`
			Labels    map[string]string `yaml:"labels"`
		} `yaml:"metadata"`
		Type string            `yaml:"type"`
		Data map[string]string `yaml:"data"`
	}{
		APIVersion: "v1",
		Kind:       "Secret",
		Type:       "kubernetes.io/dockerconfigjson",
		Data: map[string]string{
			".dockerconfigjson": base64.StdEncoding.EncodeToString(cfgJSON),
		},
	}
	sec.Metadata.Name = secretName
	sec.Metadata.Namespace = namespace
	sec.Metadata.Labels = map[string]string{
		"app.kubernetes.io/managed-by": "verto",
		"verto.dev/service-kind":       KindRegistry,
	}
	out, err := yaml.Marshal(sec)
	if err != nil {
		return "", fmt.Errorf("marshal registry secret: %w", err)
	}
	return string(out), nil
}

// TargetingSummary returns a human-readable summary of a provider's scope /
// cluster targeting rule.
func TargetingSummary(p Provider) string {
	if p.Scope == ScopeInCluster {
		return "In-cluster · " + p.ClusterName
	}
	switch p.TargetMode {
	case TargetAll:
		return "External · All clusters"
	case TargetAllExcluding:
		return "External · All except " + strings.Join(p.TargetClusters, ", ")
	case TargetOnly:
		return "External · Only " + strings.Join(p.TargetClusters, ", ")
	default:
		return "External"
	}
}
