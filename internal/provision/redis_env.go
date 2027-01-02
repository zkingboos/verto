package provision

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

const (
	// redisServerCentral is the fallback redis_server key when no endpoint is set.
	redisServerCentral = "central"
	// maxRedisDatabases bounds the index search. The server's own `databases`
	// limit is enforced when the user is applied (ErrRedisDBOutOfRange).
	maxRedisDatabases = 1024
	// maxAllocAttempts bounds retries over non-empty indexes and allocation
	// races before giving up.
	maxAllocAttempts = 32
)

// redisServerKeyForAddr derives a stable, credential-free key for a physical
// Redis/Valkey server from its host:port or redis(s):// URL. Lowercases the
// hostname, defaults the port to 6379, ignores scheme/credentials/path so
// multiple registrations of the same endpoint share one database index pool.
func redisServerKeyForAddr(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return redisServerCentral
	}
	hostPort := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			// Never persist a malformed URL (it may contain credentials).
			return "invalid"
		}
		hostPort = u.Host
	}
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = strings.Trim(hostPort, "[]")
		port = "6379"
	}
	host = strings.ToLower(strings.TrimSpace(host))
	port = strings.TrimSpace(port)
	if port == "" {
		port = "6379"
	}
	if host == "" {
		return redisServerCentral
	}
	return "addr:" + net.JoinHostPort(host, port)
}

func inClusterRedisServerKey(cluster, endpoint string, providerID pgtype.UUID) string {
	if strings.TrimSpace(endpoint) != "" {
		return "cluster:" + cluster + ":" + redisServerKeyForAddr(endpoint)
	}
	return "cluster:" + cluster + ":provider:" + providerID.String()
}

// redisDBOf returns the logical database of a database-mode resource, or 0.
func redisDBOf(r store.ManagedResource) int {
	if r.Kind == "redis" && r.RedisIsolation == RedisIsolationDatabase && r.RedisDb != nil {
		return int(*r.RedisDb)
	}
	return 0
}

// redisTarget is one Redis/Valkey server an environment's user lives on, and
// how to apply a user to it (directly, or through the cluster's agent).
type redisTarget struct {
	// serverKey scopes database indexes and collision checks by physical server.
	serverKey string
	// cluster is set for in-cluster providers so name-collision checks stay
	// scoped to that cluster.
	cluster string
	// wantDatabase is the mode for NEW environments on this server (the
	// opt-in); existing environments keep their own mode.
	wantDatabase bool
	// apply creates/rewrites the user and returns the app-facing ref the
	// resource should record ("" keeps defaultRef).
	apply      func(ctx context.Context, user, secret string, spec RedisSpec) (ref string, err error)
	defaultRef func(isolation string, db int) string
	// provider fields recorded on a new resource.
	providerID    pgtype.UUID
	providerScope string
	providerName  string
}

func prefixRef(name string) func(string, int) string {
	return func(isolation string, db int) string {
		if isolation == RedisIsolationDatabase {
			return "db=" + strconv.Itoa(db)
		}
		return name + ":*"
	}
}

// ensureRedisResource provisions (or re-applies) the environment's Redis user
// on target and keeps managed_resources in step.
//
//   - A new environment gets the server's configured mode.
//   - An existing environment keeps the mode recorded on its row; only
//     SwitchRedisIsolation changes it.
//   - Database mode allocates the lowest free index on the server, stores it on
//     the row, and refuses (no fallback to prefix mode) when the server cannot
//     enforce db=<id>, has no free database, or the index holds foreign keys.
//   - When the first database-mode environment is allocated on a server, all
//     existing prefix-mode users on that server are re-applied with PinDB0 so
//     they cannot SELECT into the new logical database.
func (m *Manager) ensureRedisResource(ctx context.Context, envID pgtype.UUID, name string, t redisTarget, existing store.ManagedResource, hasExisting bool) (store.ManagedResource, error) {
	name, err := m.redisUserFor(ctx, envID, t.providerID, t.cluster, t.serverKey, name, existing, hasExisting)
	if err != nil {
		return store.ManagedResource{}, err
	}
	isolation := RedisIsolationPrefix
	secret := ""
	switch {
	case hasExisting:
		isolation, secret = existing.RedisIsolation, existing.Secret
		if isolation == "" {
			isolation = RedisIsolationPrefix
		}
	default:
		if t.wantDatabase {
			isolation = RedisIsolationDatabase
		}
		var err error
		if secret, err = generatePassword(); err != nil {
			return store.ManagedResource{}, err
		}
	}
	// Prefix users on a server that hosts database-mode environments are
	// pinned to database 0, so they cannot write keys into someone's index.
	pin := t.wantDatabase
	if !pin {
		n, err := m.q.CountRedisDatabaseResourcesOnServer(ctx, t.serverKey)
		if err != nil {
			return store.ManagedResource{}, err
		}
		pin = n > 0
	}
	spec := RedisSpec{Isolation: isolation, Prefix: name + ":", PinDB0: pin}

	if isolation == RedisIsolationPrefix {
		ref, err := t.apply(ctx, name, secret, spec)
		if err != nil {
			return store.ManagedResource{}, err
		}
		if hasExisting {
			return existing, nil
		}
		if ref == "" {
			ref = t.defaultRef(RedisIsolationPrefix, 0)
		}
		return m.createRedisResource(ctx, envID, name, secret, ref, RedisIsolationPrefix, t)
	}

	// Database mode.
	res, created := existing, false
	if !hasExisting {
		// The row is created first (pending: no index yet) so the index can be
		// allocated against it atomically. It is removed again on failure.
		var err error
		res, err = m.createRedisResource(ctx, envID, name, secret, t.defaultRef(RedisIsolationDatabase, 0), RedisIsolationDatabase, t)
		if err != nil {
			return store.ManagedResource{}, err
		}
		created = true
	}
	if res.RedisDb != nil {
		spec.DB = int(*res.RedisDb)
		if _, err := t.apply(ctx, name, secret, spec); err != nil {
			if created {
				_ = m.q.DeleteManagedResource(ctx, res.ID)
			}
			return store.ManagedResource{}, err
		}
		return res, nil
	}
	if err := m.pinPrefixUsersIfFirstDB(ctx, t.serverKey, res.ID); err != nil {
		if created {
			_ = m.q.DeleteManagedResource(ctx, res.ID)
		}
		return store.ManagedResource{}, err
	}
	res, ref, err := m.allocateAndApply(ctx, res, secret, spec, t)
	if err != nil {
		if created {
			_ = m.q.DeleteManagedResource(ctx, res.ID)
		}
		return store.ManagedResource{}, err
	}
	if ref == "" {
		ref = t.defaultRef(RedisIsolationDatabase, int(*res.RedisDb))
	}
	if ref != res.Ref {
		if res, err = m.q.UpdateManagedResourceRef(ctx, store.UpdateManagedResourceRefParams{ID: res.ID, Ref: ref}); err != nil {
			return store.ManagedResource{}, err
		}
	}
	return res, nil
}

// pinPrefixUsersIfFirstDB re-applies every existing prefix-mode user on
// serverKey with PinDB0=true when the first database-mode environment is being
// allocated on that server. It fails closed: if an existing prefix user cannot
// be pinned, the caller refuses to hand out a logical database on that server.
func (m *Manager) pinPrefixUsersIfFirstDB(ctx context.Context, serverKey string, excludeResID pgtype.UUID) error {
	others, err := m.q.CountOtherRedisDatabaseResourcesOnServer(ctx, store.CountOtherRedisDatabaseResourcesOnServerParams{
		RedisServer: serverKey,
		ExcludeID:   excludeResID,
	})
	if err != nil {
		return fmt.Errorf("count database-mode redis resources: %w", err)
	}
	if others > 0 {
		return nil
	}
	rows, err := m.q.ListRedisManagedResourcesForReconcile(ctx)
	if err != nil {
		return fmt.Errorf("list redis resources to pin: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	providers, err := m.q.ListEnabledServiceProviders(ctx)
	if err != nil {
		return fmt.Errorf("list service providers to pin: %w", err)
	}
	byID := make(map[[16]byte]store.ServiceProvider, len(providers))
	for _, p := range providers {
		byID[p.ID.Bytes] = p
	}
	for _, r := range rows {
		if r.ID == excludeResID || r.RedisIsolation == RedisIsolationDatabase {
			continue
		}
		existing := store.ManagedResource{
			ID: r.ID, EnvironmentID: r.EnvironmentID, Kind: r.Kind, Name: r.Name,
			AccessKeyID: r.AccessKeyID, Secret: r.Secret, Ref: r.Ref,
			ProviderID: r.ProviderID, ProviderScope: r.ProviderScope, ProviderName: r.ProviderName,
			RedisIsolation: r.RedisIsolation, RedisDb: r.RedisDb, RedisServer: r.RedisServer,
			CreatedAt: r.CreatedAt,
		}
		var rt redisTarget
		switch {
		case r.ProviderID.Valid:
			prov, ok := byID[r.ProviderID.Bytes]
			if !ok {
				if r.RedisServer == serverKey {
					return fmt.Errorf("cannot pin prefix redis user %q (%s/%s/%s) to database 0: provider %q is disabled or removed",
						r.Name, r.WorkspaceName, r.AppName, r.EnvName, r.ProviderName)
				}
				continue
			}
			dom := services.FromStore(prov)
			if prov.Scope == services.ScopeInCluster {
				if m.cmds == nil {
					if inClusterRedisServerKey(r.Cluster, prov.Endpoint, prov.ID) == serverKey {
						return fmt.Errorf("cannot pin prefix redis user %q (%s/%s/%s) to database 0: agent RPC service unavailable",
							r.Name, r.WorkspaceName, r.AppName, r.EnvName)
					}
					continue
				}
				rt = m.inClusterRedisTarget(r.Cluster, r.WorkspaceName, r.AppName, r.EnvName, r.Name, prov, dom)
			} else {
				rt, err = externalRedisTarget(prov, dom, r.Name)
				if err != nil {
					if r.RedisServer == serverKey {
						return fmt.Errorf("cannot pin prefix redis user %q: %w", r.Name, err)
					}
					continue
				}
			}
		case r.ProviderScope == "":
			if m.redis == "" {
				continue
			}
			rt = m.legacyRedisTarget(r.Name)
		default:
			if r.RedisServer == serverKey {
				return fmt.Errorf("cannot pin prefix redis user %q (%s/%s/%s) to database 0: provider %q was removed",
					r.Name, r.WorkspaceName, r.AppName, r.EnvName, r.ProviderName)
			}
			continue
		}
		if rt.serverKey != serverKey {
			continue
		}
		if _, err := m.redisUserFor(ctx, r.EnvironmentID, rt.providerID, rt.cluster, rt.serverKey, r.Name, existing, true); err != nil {
			return fmt.Errorf("cannot pin prefix redis user %q (%s/%s/%s) to database 0: %w",
				r.Name, r.WorkspaceName, r.AppName, r.EnvName, err)
		}
		if _, err := rt.apply(ctx, r.Name, r.Secret, RedisSpec{
			Isolation: RedisIsolationPrefix,
			Prefix:    r.Name + ":",
			PinDB0:    true,
		}); err != nil {
			return fmt.Errorf("pin prefix redis user %q (%s/%s/%s) to database 0: %w",
				r.Name, r.WorkspaceName, r.AppName, r.EnvName, err)
		}
	}
	return nil
}

// allocateAndApply reserves a free logical database for res on the target's
// server and applies the database-mode user to it. Indexes found non-empty
// are skipped; a database that exists but is not free is never reused.
func (m *Manager) allocateAndApply(ctx context.Context, res store.ManagedResource, secret string, spec RedisSpec, t redisTarget) (store.ManagedResource, string, error) {
	skipped := []int32{} // non-nil: a NULL array would make "g <> ALL(...)" match nothing
	for attempt := 0; attempt < maxAllocAttempts; attempt++ {
		row, err := m.q.AllocateManagedResourceRedisDB(ctx, store.AllocateManagedResourceRedisDBParams{
			ID:           res.ID,
			RedisServer:  t.serverKey,
			MaxDatabases: maxRedisDatabases,
			Excluded:     skipped,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				continue // lost a race for the same index; pick again
			}
			return res, "", fmt.Errorf("allocate redis database: %w", err)
		}
		res = row
		if res.RedisDb == nil {
			return res, "", errNoFreeRedisDB(len(skipped))
		}
		spec.DB, spec.Fresh = int(*res.RedisDb), true
		ref, err := t.apply(ctx, res.Name, secret, spec)
		switch {
		case err == nil:
			return res, ref, nil
		case IsRedisDBNotEmpty(err):
			skipped = append(skipped, *res.RedisDb)
		case IsRedisDBOutOfRange(err):
			return res, "", errNoFreeRedisDB(len(skipped))
		default:
			return res, "", err
		}
	}
	return res, "", fmt.Errorf("could not allocate a free redis database after %d attempts", maxAllocAttempts)
}

func errNoFreeRedisDB(nonEmpty int) error {
	msg := "no free logical database left on this Redis/Valkey server (index 0 is reserved for prefix-mode environments; raise `databases` in the server config)"
	if nonEmpty > 0 {
		msg += fmt.Sprintf("; %d index(es) were skipped because they already hold keys", nonEmpty)
	}
	return errors.New(msg)
}

func (m *Manager) createRedisResource(ctx context.Context, envID pgtype.UUID, name, secret, ref, isolation string, t redisTarget) (store.ManagedResource, error) {
	return m.q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
		EnvironmentID: envID,
		Kind:          "redis",
		Name:          name,
		Secret:        secret,
		Ref:           ref,
		ProviderID:    t.providerID,
		ProviderScope: t.providerScope,
		ProviderName:  t.providerName,
		Column10:      isolation,
		RedisServer:   t.serverKey,
	})
}
