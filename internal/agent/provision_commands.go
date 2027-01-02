package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/services"
)

const defaultAgentServicesNamespace = "verto-services"

// servicesNamespace returns the single Kubernetes namespace from which this
// agent is allowed to read in-cluster service admin Secrets.
func (a *Agent) servicesNamespace() string {
	ns := strings.TrimSpace(a.cfg.AgentServicesNamespace)
	if ns == "" {
		ns = defaultAgentServicesNamespace
	}
	return ns
}

// resolveAllowedSecretRef validates secretRef and restricts lookups strictly
// to the agent's configured services namespace (preventing cross-namespace
// Secret exfiltration such as kube-system/* and kubectl flag injection).
func (a *Agent) resolveAllowedSecretRef(secretRef string) (namespace, name string, err error) {
	allowedNS := a.servicesNamespace()
	if err := services.ValidateK8sName(allowedNS); err != nil {
		return "", "", fmt.Errorf("invalid agent services namespace %q: %w", allowedNS, err)
	}
	ref := strings.TrimSpace(secretRef)
	if ref == "" {
		return allowedNS, "", nil
	}
	parts := strings.Split(ref, "/")
	switch len(parts) {
	case 1:
		name = parts[0]
		namespace = allowedNS
	case 2:
		namespace = parts[0]
		name = parts[1]
		if namespace != allowedNS {
			return "", "", fmt.Errorf("secret_ref namespace %q is not permitted (only %q is allowed)", namespace, allowedNS)
		}
	default:
		return "", "", fmt.Errorf("invalid secret_ref %q", ref)
	}
	if err := services.ValidateK8sName(name); err != nil {
		return "", "", fmt.Errorf("invalid secret_ref name: %w", err)
	}
	return namespace, name, nil
}

// readK8sSecretData loads and base64-decodes a Kubernetes Secret's data map
// via kubectl from the agent's allowed services namespace only.
func (a *Agent) readK8sSecretData(ctx context.Context, secretRef string) (map[string]string, error) {
	ns, name, err := a.resolveAllowedSecretRef(secretRef)
	if err != nil {
		return nil, err
	}
	if name == "" || a.cfg.DryRun {
		return map[string]string{}, nil
	}
	raw, err := a.kubectlJSON(ctx, "get", "secret", "-n", ns, "-o", "json", "--", name)
	if err != nil {
		return nil, fmt.Errorf("read in-cluster secret %s/%s: %w", ns, name, err)
	}
	var sec struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &sec); err != nil {
		return nil, fmt.Errorf("decode secret %s/%s: %w", ns, name, err)
	}
	decoded := make(map[string]string, len(sec.Data))
	for k, v := range sec.Data {
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			decoded[k] = v
			continue
		}
		decoded[k] = strings.TrimSpace(string(b))
	}
	return decoded, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// validateProvisionPayload enforces strict identifier/password/secret_ref
// validation at the agent boundary before any dry-run or live execution.
func (a *Agent) validateProvisionPayload(p agentrpc.ProvisionPayload) error {
	if p.Name == "" {
		return errors.New("resource name is required")
	}
	if p.SecretRef != "" {
		if _, _, err := a.resolveAllowedSecretRef(p.SecretRef); err != nil {
			return err
		}
	}
	switch p.Kind {
	case services.KindPostgres:
		if err := provision.ValidatePostgresIdentifier(p.Name); err != nil {
			return err
		}
		if err := provision.ValidatePostgresPassword(p.Secret); err != nil {
			return err
		}
	case services.KindRedis:
		if err := provision.ValidateRedisACLName(p.Name); err != nil {
			return err
		}
		if err := provision.ValidateRedisPassword(p.Secret); err != nil {
			return err
		}
	case services.KindS3:
		if err := services.ValidateK8sName(p.Name); err != nil {
			return fmt.Errorf("invalid s3 bucket name: %w", err)
		}
	default:
		return fmt.Errorf("unsupported provision kind %q", p.Kind)
	}
	return nil
}

// provisionResource executes an in-cluster managed service provisioning request
// against the cluster-local ClusterIP endpoint using admin credentials loaded
// from the referenced in-cluster Kubernetes Secret or in-cluster agent env vars.
func (a *Agent) provisionResource(ctx context.Context, p agentrpc.ProvisionPayload) (agentrpc.ProvisionResult, error) {
	if err := a.validateProvisionPayload(p); err != nil {
		return agentrpc.ProvisionResult{}, err
	}
	if a.cfg.DryRun {
		ref := p.Endpoint
		if ref == "" {
			ref = p.Kind + ".verto-services.svc.cluster.local"
		}
		ak := p.AccessKeyID
		if p.Kind == services.KindS3 && ak == "" {
			ak = "GK" + p.Name
		}
		return agentrpc.ProvisionResult{
			Kind:        p.Kind,
			Name:        p.Name,
			AccessKeyID: ak,
			Secret:      p.Secret,
			Ref:         ref,
			S3Region:    p.Config["region"],
		}, nil
	}

	secData, err := a.readK8sSecretData(ctx, p.SecretRef)
	if err != nil {
		return agentrpc.ProvisionResult{}, err
	}

	switch p.Kind {
	case services.KindPostgres:
		adminDSN := firstNonEmpty(
			secData["admin_dsn"],
			secData["VERTO_IN_CLUSTER_PG_ADMIN_DSN"],
			secData["DATABASE_URL"],
			os.Getenv("VERTO_IN_CLUSTER_PG_ADMIN_DSN"),
		)
		if adminDSN == "" {
			return agentrpc.ProvisionResult{}, errors.New("in-cluster postgres admin_dsn not found in secret_ref or VERTO_IN_CLUSTER_PG_ADMIN_DSN")
		}
		if err := provision.EnsurePostgresDirect(ctx, adminDSN, p.Name, p.Secret); err != nil {
			return agentrpc.ProvisionResult{}, err
		}
		ref := firstNonEmpty(p.Endpoint, hostPortFromURL(adminDSN, "5432"))
		return agentrpc.ProvisionResult{
			Kind:   services.KindPostgres,
			Name:   p.Name,
			Secret: p.Secret,
			Ref:    ref,
		}, nil

	case services.KindRedis:
		adminURL := firstNonEmpty(
			secData["admin_url"],
			secData["VERTO_IN_CLUSTER_REDIS_ADMIN_URL"],
			secData["REDIS_URL"],
			os.Getenv("VERTO_IN_CLUSTER_REDIS_ADMIN_URL"),
			p.Endpoint,
		)
		if adminURL == "" {
			return agentrpc.ProvisionResult{}, errors.New("in-cluster redis admin_url not found in secret_ref or VERTO_IN_CLUSTER_REDIS_ADMIN_URL")
		}
		spec := provision.RedisSpec{
			Isolation: p.RedisIsolation,
			Prefix:    p.Name + ":",
			DB:        p.RedisDB,
			PinDB0:    p.RedisPinDB0,
			Fresh:     p.RedisDBFresh,
			FlushDB:   p.RedisFlushDB,
		}
		if err := provision.EnsureRedisUser(ctx, adminURL, p.Name, p.Secret, spec); err != nil {
			return agentrpc.ProvisionResult{}, err
		}
		ref := firstNonEmpty(p.Endpoint, hostPortFromURL(adminURL, "6379"))
		return agentrpc.ProvisionResult{
			Kind:   services.KindRedis,
			Name:   p.Name,
			Secret: p.Secret,
			Ref:    ref,
		}, nil

	case services.KindS3:
		adminURL := firstNonEmpty(
			secData["admin_url"],
			secData["VERTO_IN_CLUSTER_GARAGE_ADMIN_URL"],
			os.Getenv("VERTO_IN_CLUSTER_GARAGE_ADMIN_URL"),
		)
		adminToken := firstNonEmpty(
			secData["admin_token"],
			secData["VERTO_IN_CLUSTER_GARAGE_ADMIN_TOKEN"],
			os.Getenv("VERTO_IN_CLUSTER_GARAGE_ADMIN_TOKEN"),
		)
		if adminURL == "" {
			return agentrpc.ProvisionResult{}, errors.New("in-cluster garage admin_url not found in secret_ref or VERTO_IN_CLUSTER_GARAGE_ADMIN_URL")
		}
		creds, err := provision.EnsureGarageS3Direct(ctx, adminURL, adminToken, p.Name, p.AccessKeyID, p.Secret)
		if err != nil {
			return agentrpc.ProvisionResult{}, err
		}
		s3Endpoint := firstNonEmpty(
			p.Config["s3_endpoint"],
			secData["s3_endpoint"],
			os.Getenv("VERTO_IN_CLUSTER_S3_ENDPOINT"),
			p.Endpoint,
		)
		region := firstNonEmpty(
			p.Config["region"],
			secData["s3_region"],
			os.Getenv("VERTO_IN_CLUSTER_S3_REGION"),
			"garage",
		)
		return agentrpc.ProvisionResult{
			Kind:        services.KindS3,
			Name:        p.Name,
			AccessKeyID: creds.AccessKeyID,
			Secret:      creds.Secret,
			Ref:         s3Endpoint,
			S3Region:    region,
		}, nil

	default:
		return agentrpc.ProvisionResult{}, fmt.Errorf("unsupported provision kind %q", p.Kind)
	}
}

// deprovisionResource removes an in-cluster managed resource using credentials
// loaded from the in-cluster Secret or agent env vars.
func (a *Agent) deprovisionResource(ctx context.Context, p agentrpc.DeprovisionPayload) (agentrpc.DeprovisionResult, error) {
	if p.Name == "" {
		return agentrpc.DeprovisionResult{}, errors.New("resource name is required")
	}
	if p.SecretRef != "" {
		if _, _, err := a.resolveAllowedSecretRef(p.SecretRef); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
	}
	switch p.Kind {
	case services.KindPostgres:
		if err := provision.ValidatePostgresIdentifier(p.Name); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
	case services.KindRedis:
		if err := provision.ValidateRedisACLName(p.Name); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
	case services.KindS3:
		if err := services.ValidateK8sName(p.Name); err != nil {
			return agentrpc.DeprovisionResult{}, fmt.Errorf("invalid s3 bucket name: %w", err)
		}
	default:
		return agentrpc.DeprovisionResult{}, fmt.Errorf("unsupported deprovision kind %q", p.Kind)
	}

	if a.cfg.DryRun {
		return agentrpc.DeprovisionResult{Deleted: true}, nil
	}
	secData, err := a.readK8sSecretData(ctx, p.SecretRef)
	if err != nil {
		return agentrpc.DeprovisionResult{}, err
	}
	switch p.Kind {
	case services.KindPostgres:
		adminDSN := firstNonEmpty(
			secData["admin_dsn"],
			secData["VERTO_IN_CLUSTER_PG_ADMIN_DSN"],
			secData["DATABASE_URL"],
			os.Getenv("VERTO_IN_CLUSTER_PG_ADMIN_DSN"),
		)
		if adminDSN == "" {
			return agentrpc.DeprovisionResult{}, errors.New("in-cluster postgres admin_dsn not configured")
		}
		if err := provision.DropPostgresDirect(ctx, adminDSN, p.Name); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
		return agentrpc.DeprovisionResult{Deleted: true}, nil

	case services.KindRedis:
		adminURL := firstNonEmpty(
			secData["admin_url"],
			secData["VERTO_IN_CLUSTER_REDIS_ADMIN_URL"],
			secData["REDIS_URL"],
			os.Getenv("VERTO_IN_CLUSTER_REDIS_ADMIN_URL"),
			p.Endpoint,
		)
		if adminURL == "" {
			return agentrpc.DeprovisionResult{}, errors.New("in-cluster redis admin_url not configured")
		}
		if err := provision.DropRedisUser(ctx, adminURL, p.Name, p.RedisDB); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
		return agentrpc.DeprovisionResult{Deleted: true}, nil

	case services.KindS3:
		adminURL := firstNonEmpty(
			secData["admin_url"],
			secData["VERTO_IN_CLUSTER_GARAGE_ADMIN_URL"],
			os.Getenv("VERTO_IN_CLUSTER_GARAGE_ADMIN_URL"),
		)
		adminToken := firstNonEmpty(
			secData["admin_token"],
			secData["VERTO_IN_CLUSTER_GARAGE_ADMIN_TOKEN"],
			os.Getenv("VERTO_IN_CLUSTER_GARAGE_ADMIN_TOKEN"),
		)
		if adminURL == "" {
			return agentrpc.DeprovisionResult{}, errors.New("in-cluster garage admin_url not configured")
		}
		if err := provision.DeleteGarageS3Direct(ctx, adminURL, adminToken, p.Name, p.AccessKeyID); err != nil {
			return agentrpc.DeprovisionResult{}, err
		}
		return agentrpc.DeprovisionResult{Deleted: true}, nil

	default:
		return agentrpc.DeprovisionResult{}, fmt.Errorf("unsupported deprovision kind %q", p.Kind)
	}
}

// syncRegistrySecret creates or updates a kubernetes.io/dockerconfigjson
// imagePullSecret inside the target namespace.
func (a *Agent) syncRegistrySecret(ctx context.Context, p agentrpc.SyncRegistrySecretPayload) (agentrpc.SyncRegistrySecretResult, error) {
	ns := strings.TrimSpace(p.Namespace)
	if ns == "" {
		ns = "default"
	}
	if err := services.ValidateK8sName(ns); err != nil {
		return agentrpc.SyncRegistrySecretResult{}, fmt.Errorf("namespace: %w", err)
	}
	if err := services.ValidateK8sName(p.SecretName); err != nil {
		return agentrpc.SyncRegistrySecretResult{}, fmt.Errorf("secret_name: %w", err)
	}
	if strings.TrimSpace(p.RegistryURL) == "" {
		return agentrpc.SyncRegistrySecretResult{}, errors.New("registry_url is required")
	}
	if p.SecretRef != "" {
		if _, _, err := a.resolveAllowedSecretRef(p.SecretRef); err != nil {
			return agentrpc.SyncRegistrySecretResult{}, err
		}
	}

	username, password := p.Username, p.Password
	if p.SecretRef != "" && !a.cfg.DryRun {
		secData, err := a.readK8sSecretData(ctx, p.SecretRef)
		if err != nil {
			return agentrpc.SyncRegistrySecretResult{}, err
		}
		username = firstNonEmpty(secData["username"], username)
		password = firstNonEmpty(secData["password"], secData["token"], password)
	}
	manifest, err := services.RegistryPullSecretManifest(ns, p.SecretName, p.RegistryURL, username, password)
	if err != nil {
		return agentrpc.SyncRegistrySecretResult{}, err
	}
	if !a.cfg.DryRun {
		if err := a.ensureNamespace(ctx, ns); err != nil {
			return agentrpc.SyncRegistrySecretResult{}, err
		}
		if err := a.applyManifest(ctx, ns, manifest); err != nil {
			return agentrpc.SyncRegistrySecretResult{}, err
		}
	}
	return agentrpc.SyncRegistrySecretResult{
		Namespace:   ns,
		SecretName:  p.SecretName,
		RegistryURL: p.RegistryURL,
		Synced:      true,
	}, nil
}

func hostPortFromURL(raw, defaultPort string) string {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			if strings.Contains(u.Host, ":") {
				return u.Host
			}
			return u.Host + ":" + defaultPort
		}
	}
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, ":") {
		return raw
	}
	return raw + ":" + defaultPort
}
