package provision

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

const defaultRPCTimeout = 30 * time.Second

// WithAgentRPC attaches the outbound agent RPC service so in-cluster service
// providers can be provisioned and deprovisioned through the cluster's agent.
func (m *Manager) WithAgentRPC(cmds *agentrpc.Service) *Manager {
	m.cmds = cmds
	if m.rpcTimeout == 0 {
		m.rpcTimeout = defaultRPCTimeout
	}
	return m
}

// WithRPCTimeout overrides how long central waits for an agent provision or
// deprovision command to complete.
func (m *Manager) WithRPCTimeout(d time.Duration) *Manager {
	if d > 0 {
		m.rpcTimeout = d
	}
	return m
}

// EnsureForCluster resolves the active 2-layer service provider (in-cluster
// override > matching external provider > central env fallback) for postgres,
// redis, and s3 on cluster, and provisions each enabled kind idempotently.
func (m *Manager) EnsureForCluster(ctx context.Context, envID pgtype.UUID, cluster, workspace, app, env string) ([]store.ManagedResource, error) {
	existing, err := m.q.ListManagedResourcesForEnvironment(ctx, envID)
	if err != nil {
		return nil, fmt.Errorf("list managed resources: %w", err)
	}
	byKind := map[string]store.ManagedResource{}
	for _, r := range existing {
		byKind[r.Kind] = r
	}

	var providers []store.ServiceProvider
	if cluster != "" {
		providers, err = m.q.ListEnabledServiceProviders(ctx)
		if err != nil {
			return nil, fmt.Errorf("list service providers: %w", err)
		}
	}

	name := resourceName(workspace, app, env)

	for _, kind := range []string{"postgres", "redis", "s3"} {
		if prov, ok := services.ResolveForCluster(providers, cluster, kind); ok {
			res, err := m.ensureViaProvider(ctx, envID, cluster, workspace, app, env, name, kind, prov, byKind[kind], byKind[kind].Kind != "")
			if err != nil {
				return nil, err
			}
			byKind[kind] = res
			continue
		}
		// Fallback to legacy central env vars when no service_providers row matches.
		res, ok, err := m.ensureLegacyKind(ctx, envID, workspace, app, env, name, kind, byKind[kind], byKind[kind].Kind != "")
		if err != nil {
			return nil, err
		}
		if ok {
			byKind[kind] = res
		}
	}

	out := make([]store.ManagedResource, 0, len(byKind))
	for _, kind := range []string{"postgres", "redis", "s3"} {
		if r, ok := byKind[kind]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Manager) ensureViaProvider(
	ctx context.Context,
	envID pgtype.UUID,
	cluster, workspace, app, env, name, kind string,
	row store.ServiceProvider,
	existing store.ManagedResource,
	hasExisting bool,
) (store.ManagedResource, error) {
	dom := services.FromStore(row)
	if row.Scope == services.ScopeInCluster {
		return m.ensureInClusterViaAgent(ctx, envID, cluster, workspace, app, env, name, kind, row, dom, existing, hasExisting)
	}
	return m.ensureExternalProvider(ctx, envID, workspace, app, env, name, kind, row, dom, existing, hasExisting)
}

func (m *Manager) ensureInClusterViaAgent(
	ctx context.Context,
	envID pgtype.UUID,
	cluster, workspace, app, env, name, kind string,
	row store.ServiceProvider,
	dom services.Provider,
	existing store.ManagedResource,
	hasExisting bool,
) (store.ManagedResource, error) {
	if m.cmds == nil {
		return store.ManagedResource{}, fmt.Errorf("in-cluster %s provisioning requires agent RPC service", kind)
	}
	resName := name
	if kind == "s3" {
		resName = bucketName(workspace, app, env)
	}
	if kind == "redis" {
		return m.ensureRedisResource(ctx, envID, name, m.inClusterRedisTarget(cluster, workspace, app, env, name, row, dom), existing, hasExisting)
	}
	secret := ""
	accessKey := ""
	if hasExisting {
		secret = existing.Secret
		accessKey = existing.AccessKeyID
	} else if kind == "postgres" || kind == "redis" {
		var err error
		secret, err = generatePassword()
		if err != nil {
			return store.ManagedResource{}, err
		}
	}

	cfgMap := map[string]string{}
	if dom.Config.Region != "" {
		cfgMap["region"] = dom.Config.Region
	}
	if dom.Config.S3Endpoint != "" {
		cfgMap["s3_endpoint"] = dom.Config.S3Endpoint
	}
	if dom.Config.PublicHost != "" {
		cfgMap["public_host"] = dom.Config.PublicHost
	}
	if dom.Config.PublicPort != "" {
		cfgMap["public_port"] = dom.Config.PublicPort
	}

	res, err := m.runAgentProvision(ctx, cluster, agentrpc.ProvisionPayload{
		Kind:        kind,
		Workspace:   workspace,
		App:         app,
		Env:         env,
		Name:        resName,
		Secret:      secret,
		AccessKeyID: accessKey,
		Endpoint:    row.Endpoint,
		SecretRef:   row.SecretRef,
		Config:      cfgMap,
	})
	if err != nil {
		return store.ManagedResource{}, err
	}
	if res.Name == "" {
		res.Name = resName
	}
	if res.Secret == "" {
		res.Secret = secret
	}
	if res.Ref == "" {
		res.Ref = row.Endpoint
	}

	if !hasExisting {
		return m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: envID,
			Kind:          kind,
			Name:          res.Name,
			AccessKeyID:   res.AccessKeyID,
			Secret:        res.Secret,
			Ref:           res.Ref,
			ProviderID:    row.ID,
			ProviderScope: services.ScopeInCluster,
			ProviderName:  row.Name,
		})
	}
	if existing.AccessKeyID != res.AccessKeyID || existing.Secret != res.Secret {
		return m.q.UpdateManagedResourceCredentials(ctx, store.UpdateManagedResourceCredentialsParams{
			ID:          existing.ID,
			AccessKeyID: res.AccessKeyID,
			Secret:      res.Secret,
		})
	}
	return existing, nil
}

// runAgentProvision sends one provision command to the cluster's agent and
// waits for its result.
func (m *Manager) runAgentProvision(ctx context.Context, cluster string, payload agentrpc.ProvisionPayload) (agentrpc.ProvisionResult, error) {
	kind := payload.Kind
	cmd, err := m.cmds.Enqueue(ctx, cluster, agentrpc.KindProvision, payload)
	if err != nil {
		return agentrpc.ProvisionResult{}, fmt.Errorf("enqueue in-cluster %s provision for %s: %w", kind, cluster, err)
	}
	timeout := m.rpcTimeout
	if timeout <= 0 {
		timeout = defaultRPCTimeout
	}
	done, err := m.cmds.Wait(ctx, cmd.ID, timeout)
	if err != nil {
		return agentrpc.ProvisionResult{}, fmt.Errorf("wait in-cluster %s provision on %s: %w", kind, cluster, err)
	}
	if done.Status == agentrpc.StatusError {
		return agentrpc.ProvisionResult{}, fmt.Errorf("in-cluster %s provision failed on %s: %s", kind, cluster, done.Error)
	}
	if done.Status != agentrpc.StatusDone {
		return agentrpc.ProvisionResult{}, fmt.Errorf("in-cluster %s provision timed out waiting for agent on %s", kind, cluster)
	}
	var res agentrpc.ProvisionResult
	if err := agentrpc.DecodeResult(done, &res); err != nil {
		return agentrpc.ProvisionResult{}, fmt.Errorf("decode in-cluster %s provision result: %w", kind, err)
	}
	return res, nil
}

func (m *Manager) ensureExternalProvider(
	ctx context.Context,
	envID pgtype.UUID,
	workspace, app, env, name, kind string,
	row store.ServiceProvider,
	dom services.Provider,
	existing store.ManagedResource,
	hasExisting bool,
) (store.ManagedResource, error) {
	switch kind {
	case "postgres":
		adminDSN := dom.Credentials.AdminDSN
		if adminDSN == "" {
			adminDSN = row.Endpoint
		}
		if adminDSN == "" {
			return store.ManagedResource{}, fmt.Errorf("external postgres provider %q has no admin_dsn", row.Name)
		}
		secret := existing.Secret
		if !hasExisting {
			var err error
			if secret, err = generatePassword(); err != nil {
				return store.ManagedResource{}, err
			}
		}
		if err := EnsurePostgresDirect(ctx, adminDSN, name, secret); err != nil {
			return store.ManagedResource{}, err
		}
		if !hasExisting {
			host, port := parsePGHost(adminDSN)
			if dom.Config.PublicHost != "" {
				host = dom.Config.PublicHost
			}
			if dom.Config.PublicPort != "" {
				port = dom.Config.PublicPort
			}
			if host == "" {
				host, port = splitHostPortDefault(row.Endpoint, "5432")
			}
			if port == "" {
				port = "5432"
			}
			return m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
				EnvironmentID: envID,
				Kind:          "postgres",
				Name:          name,
				Secret:        secret,
				Ref:           host + ":" + port,
				ProviderID:    row.ID,
				ProviderScope: services.ScopeExternal,
				ProviderName:  row.Name,
			})
		}
		return existing, nil

	case "redis":
		t, err := externalRedisTarget(row, dom, name)
		if err != nil {
			return store.ManagedResource{}, err
		}
		return m.ensureRedisResource(ctx, envID, name, t, existing, hasExisting)

	case "s3":
		adminURL := dom.Credentials.AdminURL
		if adminURL == "" {
			adminURL = row.Endpoint
		}
		if adminURL == "" {
			return store.ManagedResource{}, fmt.Errorf("external s3 provider %q has no admin_url", row.Name)
		}
		bucket := bucketName(workspace, app, env)
		accessKey, secret := "", ""
		if hasExisting {
			accessKey, secret = existing.AccessKeyID, existing.Secret
		}
		s3, err := EnsureGarageS3Direct(ctx, adminURL, dom.Credentials.AdminToken, bucket, accessKey, secret)
		if err != nil {
			return store.ManagedResource{}, err
		}
		s3Endpoint := dom.Config.S3Endpoint
		if s3Endpoint == "" {
			s3Endpoint = row.Endpoint
		}
		if s3Endpoint != "" {
			s3Endpoint = withScheme(strings.TrimRight(s3Endpoint, "/"))
		}
		if !hasExisting {
			return m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
				EnvironmentID: envID,
				Kind:          "s3",
				Name:          bucket,
				AccessKeyID:   s3.AccessKeyID,
				Secret:        s3.Secret,
				Ref:           s3Endpoint,
				ProviderID:    row.ID,
				ProviderScope: services.ScopeExternal,
				ProviderName:  row.Name,
			})
		}
		if existing.AccessKeyID != s3.AccessKeyID || existing.Secret != s3.Secret {
			return m.q.UpdateManagedResourceCredentials(ctx, store.UpdateManagedResourceCredentialsParams{
				ID:          existing.ID,
				AccessKeyID: s3.AccessKeyID,
				Secret:      s3.Secret,
			})
		}
		return existing, nil
	}
	return existing, nil
}

func (m *Manager) ensureLegacyKind(
	ctx context.Context,
	envID pgtype.UUID,
	workspace, app, env, name, kind string,
	existing store.ManagedResource,
	hasExisting bool,
) (store.ManagedResource, bool, error) {
	switch kind {
	case "postgres":
		if m.pgAdmin == "" {
			return store.ManagedResource{}, false, nil
		}
		secret := existing.Secret
		if !hasExisting {
			var err error
			if secret, err = generatePassword(); err != nil {
				return store.ManagedResource{}, false, err
			}
		}
		if err := m.ensurePostgres(ctx, name, secret); err != nil {
			return store.ManagedResource{}, false, err
		}
		if !hasExisting {
			pgHost, pgPort := m.pgTarget()
			cred, err := m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
				EnvironmentID: envID,
				Kind:          "postgres",
				Name:          name,
				Secret:        secret,
				Ref:           pgHost + ":" + pgPort,
			})
			return cred, true, err
		}
		return existing, true, nil

	case "redis":
		if m.redis == "" {
			return store.ManagedResource{}, false, nil
		}
		res, err := m.ensureRedisResource(ctx, envID, name, m.legacyRedisTarget(name), existing, hasExisting)
		return res, err == nil, err

	case "s3":
		if m.garage == nil {
			return store.ManagedResource{}, false, nil
		}
		bucket := bucketName(workspace, app, env)
		accessKey, secret := "", ""
		if hasExisting {
			accessKey, secret = existing.AccessKeyID, existing.Secret
		}
		s3, err := m.ensureS3(ctx, bucket, accessKey, secret)
		if err != nil {
			return store.ManagedResource{}, false, err
		}
		switch {
		case !hasExisting:
			cred, err := m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
				EnvironmentID: envID,
				Kind:          "s3",
				Name:          bucket,
				AccessKeyID:   s3.AccessKeyID,
				Secret:        s3.Secret,
				Ref:           m.s3Endpoint,
			})
			return cred, true, err
		case existing.AccessKeyID != s3.AccessKeyID || existing.Secret != s3.Secret:
			cred, err := m.q.UpdateManagedResourceCredentials(ctx, store.UpdateManagedResourceCredentialsParams{
				ID:          existing.ID,
				AccessKeyID: s3.AccessKeyID,
				Secret:      s3.Secret,
			})
			return cred, true, err
		default:
			return existing, true, nil
		}
	}
	return store.ManagedResource{}, false, nil
}

// TeardownForCluster removes provisioned resources, routing in-cluster
// resources through the cluster's agent and external/legacy resources directly.
func (m *Manager) TeardownForCluster(ctx context.Context, cluster string, resources []store.ManagedResource) error {
	if len(resources) == 0 {
		return nil
	}
	providers, _ := m.q.ListServiceProviders(ctx)
	byID := map[pgtype.UUID]store.ServiceProvider{}
	for _, p := range providers {
		byID[p.ID] = p
	}

	var legacy []store.ManagedResource
	var errs []error

	for _, r := range resources {
		var prov store.ServiceProvider
		hasProv := false
		if r.ProviderID.Valid {
			prov, hasProv = byID[r.ProviderID]
		}
		if !hasProv && r.ProviderScope == services.ScopeInCluster {
			prov, hasProv = services.ResolveForCluster(providers, cluster, r.Kind)
		}

		if r.ProviderScope == services.ScopeInCluster || (hasProv && prov.Scope == services.ScopeInCluster) {
			if m.cmds == nil {
				errs = append(errs, fmt.Errorf("in-cluster %s deprovision requires agent RPC", r.Kind))
				continue
			}
			cmd, err := m.cmds.Enqueue(ctx, cluster, agentrpc.KindDeprovision, agentrpc.DeprovisionPayload{
				Kind:        r.Kind,
				Name:        r.Name,
				AccessKeyID: r.AccessKeyID,
				Endpoint:    prov.Endpoint,
				SecretRef:   prov.SecretRef,
				RedisDB:     redisDBOf(r),
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("enqueue %s deprovision: %w", r.Kind, err))
				continue
			}
			timeout := m.rpcTimeout
			if timeout <= 0 {
				timeout = defaultRPCTimeout
			}
			done, err := m.cmds.Wait(ctx, cmd.ID, timeout)
			if err != nil {
				errs = append(errs, fmt.Errorf("wait %s deprovision: %w", r.Kind, err))
			} else if done.Status == agentrpc.StatusError {
				errs = append(errs, fmt.Errorf("in-cluster %s deprovision failed: %s", r.Kind, done.Error))
			} else if done.Status != agentrpc.StatusDone {
				errs = append(errs, fmt.Errorf("in-cluster %s deprovision timed out", r.Kind))
			}
			continue
		}

		if hasProv && prov.Scope == services.ScopeExternal {
			dom := services.FromStore(prov)
			switch r.Kind {
			case "postgres":
				adminDSN := dom.Credentials.AdminDSN
				if adminDSN == "" {
					adminDSN = prov.Endpoint
				}
				if err := DropPostgresDirect(ctx, adminDSN, r.Name); err != nil {
					errs = append(errs, err)
				}
			case "redis":
				adminURL := dom.Credentials.AdminURL
				if adminURL == "" {
					adminURL = prov.Endpoint
				}
				if err := DropRedisUser(ctx, adminURL, r.Name, redisDBOf(r)); err != nil {
					errs = append(errs, err)
				}
			case "s3":
				adminURL := dom.Credentials.AdminURL
				if adminURL == "" {
					adminURL = prov.Endpoint
				}
				if err := DeleteGarageS3Direct(ctx, adminURL, dom.Credentials.AdminToken, r.Name, r.AccessKeyID); err != nil {
					errs = append(errs, err)
				}
			}
			continue
		}

		legacy = append(legacy, r)
	}

	if len(legacy) > 0 {
		if err := m.Teardown(ctx, legacy); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func redisOptionsFromAddr(raw string) (*redis.Options, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		opts, err := redis.ParseURL(raw)
		if err != nil {
			// The parser's error quotes the whole URL, password included, and
			// this one is logged and relayed to the UI. Say nothing about it.
			return nil, errors.New("invalid redis URL (details withheld because the URL may contain the admin password)")
		}
		return opts, nil
	}
	return &redis.Options{Addr: raw}, nil
}

func splitHostPortDefault(raw, defaultPort string) (host, port string) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			raw = u.Host
		}
	}
	host, port, found := strings.Cut(raw, ":")
	if !found || port == "" {
		port = defaultPort
	}
	return host, port
}

func parseRedisRefEndpoint(ref string) (host, port string, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasSuffix(ref, "*") {
		return "", "", false
	}
	if strings.Contains(ref, "://") {
		if u, err := url.Parse(ref); err == nil && u.Host != "" {
			h, p := splitHostPortDefault(u.Host, "6379")
			return h, p, h != ""
		}
	}
	h, p, found := strings.Cut(ref, ":")
	if !found || h == "" {
		return "", "", false
	}
	if _, err := strconv.Atoi(p); err != nil {
		return "", "", false
	}
	return h, p, true
}

// externalRedisTarget is a Redis/Valkey server reached directly with the
// provider's admin URL.
func externalRedisTarget(row store.ServiceProvider, dom services.Provider, name string) (redisTarget, error) {
	adminURL := dom.Credentials.AdminURL
	if adminURL == "" {
		adminURL = row.Endpoint
	}
	if adminURL == "" {
		return redisTarget{}, fmt.Errorf("external redis provider %q has no admin_url", row.Name)
	}
	host, port := splitHostPortDefault(normalizeRedisAddr(adminURL), "6379")
	if dom.Config.PublicHost != "" {
		host = dom.Config.PublicHost
	}
	if dom.Config.PublicPort != "" {
		port = dom.Config.PublicPort
	}
	endpoint := host + ":" + port
	return redisTarget{
		serverKey:    redisServerKeyForAddr(adminURL),
		wantDatabase: dom.Config.RedisIsolation == RedisIsolationDatabase,
		apply: func(ctx context.Context, user, secret string, spec RedisSpec) (string, error) {
			return endpoint, EnsureRedisUser(ctx, adminURL, user, secret, spec)
		},
		defaultRef:    func(string, int) string { return endpoint },
		providerID:    row.ID,
		providerScope: services.ScopeExternal,
		providerName:  row.Name,
	}, nil
}

// inClusterRedisTarget provisions through the cluster's agent; central never
// holds the in-cluster admin credentials. The agent applies the user with the
// same rules and refusals as the direct path and reports them as text.
func (m *Manager) inClusterRedisTarget(cluster, workspace, app, env, name string, row store.ServiceProvider, dom services.Provider) redisTarget {
	cfgMap := map[string]string{}
	if dom.Config.PublicHost != "" {
		cfgMap["public_host"] = dom.Config.PublicHost
	}
	if dom.Config.PublicPort != "" {
		cfgMap["public_port"] = dom.Config.PublicPort
	}
	return redisTarget{
		serverKey:    inClusterRedisServerKey(cluster, row.Endpoint, row.ID),
		cluster:      cluster,
		wantDatabase: dom.Config.RedisIsolation == RedisIsolationDatabase,
		apply: func(ctx context.Context, user, secret string, spec RedisSpec) (string, error) {
			res, err := m.runAgentProvision(ctx, cluster, agentrpc.ProvisionPayload{
				Kind: "redis", Workspace: workspace, App: app, Env: env,
				Name: user, Secret: secret, Endpoint: row.Endpoint, SecretRef: row.SecretRef,
				Config:         cfgMap,
				RedisIsolation: spec.Isolation,
				RedisDB:        spec.DB,
				RedisPinDB0:    spec.PinDB0,
				RedisDBFresh:   spec.Fresh,
				RedisFlushDB:   spec.FlushDB,
			})
			if err != nil {
				return "", err
			}
			if res.Ref == "" {
				res.Ref = row.Endpoint
			}
			return res.Ref, nil
		},
		defaultRef:    func(string, int) string { return row.Endpoint },
		providerID:    row.ID,
		providerScope: services.ScopeInCluster,
		providerName:  row.Name,
	}
}

// legacyRedisTarget is the central admin Redis configured through
// VERTO_REDIS_ADMIN_URL (no service provider row).
func (m *Manager) legacyRedisTarget(name string) redisTarget {
	return redisTarget{
		serverKey:    redisServerKeyForAddr(m.redisAdmin),
		wantDatabase: m.cfg.RedisIsolation == RedisIsolationDatabase,
		apply: func(ctx context.Context, user, secret string, spec RedisSpec) (string, error) {
			return "", EnsureRedisUser(ctx, m.redisAdmin, user, secret, spec)
		},
		defaultRef: prefixRef(name),
	}
}
