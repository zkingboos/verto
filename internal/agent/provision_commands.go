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

// readK8sSecretData loads and base64-decodes a Kubernetes Secret's data map
// via kubectl. secretRef accepts "namespace/name" or "name" (defaults to
// "verto-services" namespace).
func (a *Agent) readK8sSecretData(ctx context.Context, secretRef string) (map[string]string, error) {
	if secretRef == "" || a.cfg.DryRun {
		return map[string]string{}, nil
	}
	ns := "verto-services"
	name := strings.TrimSpace(secretRef)
	if parts := strings.SplitN(name, "/", 2); len(parts) == 2 {
		ns = strings.TrimSpace(parts[0])
		name = strings.TrimSpace(parts[1])
	}
	if name == "" {
		return nil, errors.New("empty secret_ref name")
	}
	raw, err := a.kubectlJSON(ctx, "get", "secret", name, "-n", ns, "-o", "json")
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

// provisionResource executes an in-cluster managed service provisioning request
// against the cluster-local ClusterIP endpoint using admin credentials loaded
// from the referenced in-cluster Kubernetes Secret or in-cluster agent env vars.
func (a *Agent) provisionResource(ctx context.Context, p agentrpc.ProvisionPayload) (agentrpc.ProvisionResult, error) {
	if p.Name == "" {
		return agentrpc.ProvisionResult{}, errors.New("resource name is required")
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
		prefix := p.Name + ":"
		if err := provision.EnsureRedisDirect(ctx, adminURL, p.Name, p.Secret, prefix); err != nil {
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
		if err := provision.DropRedisDirect(ctx, adminURL, p.Name); err != nil {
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
	if p.SecretName == "" || p.RegistryURL == "" {
		return agentrpc.SyncRegistrySecretResult{}, errors.New("secret_name and registry_url are required")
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
