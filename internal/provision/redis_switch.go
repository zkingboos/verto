package provision

import (
	"context"
	"errors"
	"fmt"

	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// RedisSwitchWarning is shown, verbatim, before an environment is switched to
// database mode. Nothing is migrated.
const RedisSwitchWarning = "Switching to database isolation does not move any data. The environment gets a new, empty " +
	"logical database and its Redis user loses access to database 0, so the keys it wrote under its prefix stay in " +
	"database 0, unreachable to it, until you switch back or delete them by hand. Running pods lose Redis access " +
	"immediately and need a redeploy to pick up the new REDIS_URL (it ends in /<database>)."

// RedisSwitchBackWarning is shown before an environment returns to prefix mode.
const RedisSwitchBackWarning = "Switching back to prefix isolation deletes every key in the environment's logical " +
	"database (FLUSHDB) so the index can be reused. The keys it wrote under its prefix in database 0 before the " +
	"first switch become reachable again. Running pods lose Redis access until redeployed with the new REDIS_URL."

// redisTargetForResource finds the server res lives on.
func (m *Manager) redisTargetForResource(ctx context.Context, res store.ManagedResource, cluster, workspace, app, env string) (redisTarget, error) {
	if res.Kind != "redis" {
		return redisTarget{}, errors.New("not a redis resource")
	}
	if !res.ProviderID.Valid {
		if res.ProviderScope != "" {
			return redisTarget{}, fmt.Errorf("service provider %q was removed; the environment cannot be switched", res.ProviderName)
		}
		if m.redis == "" {
			return redisTarget{}, errors.New("the central admin Redis is not configured")
		}
		return m.legacyRedisTarget(res.Name), nil
	}
	row, err := m.q.GetServiceProvider(ctx, res.ProviderID)
	if err != nil {
		return redisTarget{}, fmt.Errorf("load service provider: %w", err)
	}
	dom := services.FromStore(row)
	if row.Scope == services.ScopeInCluster {
		if m.cmds == nil {
			return redisTarget{}, errors.New("in-cluster redis requires the agent RPC service")
		}
		return m.inClusterRedisTarget(cluster, workspace, app, env, res.Name, row, dom), nil
	}
	return externalRedisTarget(row, dom, res.Name)
}

// SwitchRedisIsolation moves one environment between prefix and database mode
// (to is RedisIsolationDatabase or RedisIsolationPrefix). It is the only way
// an existing environment changes mode.
//
// To database: an index is allocated and the user rewritten with db=<index>.
// Refused, with the environment left in prefix mode and its user re-applied,
// when the server cannot enforce db=<id>, is unauthenticated, or has no free
// database. No data is moved (see RedisSwitchWarning).
//
// To prefix: the user is rewritten with prefix rules (which removes its access
// to the index), the index is flushed, and only then released for reuse.
func (m *Manager) SwitchRedisIsolation(ctx context.Context, res store.ManagedResource, cluster, workspace, app, env, to string) (store.ManagedResource, error) {
	t, err := m.redisTargetForResource(ctx, res, cluster, workspace, app, env)
	if err != nil {
		return res, err
	}
	if _, err := m.redisUserFor(ctx, res.EnvironmentID, t.providerID, t.cluster, t.serverKey, res.Name, res, true); err != nil {
		return res, err
	}
	spec := RedisSpec{Prefix: res.Name + ":", PinDB0: true}

	switch {
	case to == RedisIsolationDatabase && res.RedisIsolation == RedisIsolationDatabase:
		return res, nil
	case to == RedisIsolationPrefix && res.RedisIsolation != RedisIsolationDatabase:
		return res, nil

	case to == RedisIsolationDatabase:
		if err := m.pinPrefixUsersIfFirstDB(ctx, t.serverKey, res.ID); err != nil {
			return res, err
		}
		spec.Isolation = RedisIsolationDatabase
		updated, ref, err := m.allocateAndApply(ctx, res, res.Secret, spec, t)
		if err != nil {
			// Put the row and the user back in prefix mode; the switch never
			// leaves an environment half-way or without a user.
			back, relErr := m.q.ReleaseManagedResourceRedisDB(ctx, res.ID)
			if relErr != nil {
				return res, errors.Join(err, relErr)
			}
			prefixSpec := RedisSpec{Isolation: RedisIsolationPrefix, Prefix: spec.Prefix, PinDB0: spec.PinDB0}
			if _, applyErr := t.apply(ctx, res.Name, res.Secret, prefixSpec); applyErr != nil {
				return back, errors.Join(err, fmt.Errorf("restoring prefix user: %w", applyErr))
			}
			return back, err
		}
		if ref == "" {
			ref = t.defaultRef(RedisIsolationDatabase, int(*updated.RedisDb))
		}
		if ref != updated.Ref {
			return m.q.UpdateManagedResourceRef(ctx, store.UpdateManagedResourceRefParams{ID: updated.ID, Ref: ref})
		}
		return updated, nil

	default: // to prefix
		db := redisDBOf(res)
		if db < 1 {
			return res, errors.New("environment has no allocated database to release")
		}
		spec.Isolation, spec.FlushDB = RedisIsolationPrefix, db
		if _, err := t.apply(ctx, res.Name, res.Secret, spec); err != nil {
			return res, err
		}
		released, err := m.q.ReleaseManagedResourceRedisDB(ctx, res.ID)
		if err != nil {
			return res, err
		}
		ref := t.defaultRef(RedisIsolationPrefix, 0)
		if ref != released.Ref {
			return m.q.UpdateManagedResourceRef(ctx, store.UpdateManagedResourceRefParams{ID: released.ID, Ref: ref})
		}
		return released, nil
	}
}
