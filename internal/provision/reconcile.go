package provision

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// ReconcileRedisACLs re-applies the current ACL definition to every Redis user
// Verto has provisioned. Provisioning only runs when an environment is
// created, so without this pass users created by an older Verto keep whatever
// rules they were born with (+@all before the admin/destructive commands were
// stripped). It is idempotent, safe to run repeatedly, and repairs manual ACL
// drift. It goes through the same path as creation: the central admin Redis
// (legacy), an external service provider, or the in-cluster agent.
//
// Per-resource failures are collected, not fatal; an unreachable in-cluster
// agent is attempted once per cluster per pass so an offline cluster does not
// stall the others. Returns the number of users re-applied.
func (m *Manager) ReconcileRedisACLs(ctx context.Context) (int, error) {
	rows, err := m.q.ListRedisManagedResourcesForReconcile(ctx)
	if err != nil {
		return 0, fmt.Errorf("list redis resources: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	providers, err := m.q.ListEnabledServiceProviders(ctx)
	if err != nil {
		return 0, fmt.Errorf("list service providers: %w", err)
	}
	byID := make(map[[16]byte]store.ServiceProvider, len(providers))
	for _, p := range providers {
		byID[p.ID.Bytes] = p
	}

	var (
		errs    []error
		applied int
		skipped = map[string]bool{} // in-cluster targets that already failed this pass
	)
	for _, r := range rows {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		existing := store.ManagedResource{
			ID: r.ID, EnvironmentID: r.EnvironmentID, Kind: r.Kind, Name: r.Name,
			AccessKeyID: r.AccessKeyID, Secret: r.Secret, Ref: r.Ref,
			ProviderID: r.ProviderID, ProviderScope: r.ProviderScope, ProviderName: r.ProviderName,
			CreatedAt: r.CreatedAt,
		}
		label := r.WorkspaceName + "/" + r.AppName + "/" + r.EnvName

		switch {
		case r.ProviderID.Valid:
			prov, ok := byID[r.ProviderID.Bytes]
			if !ok {
				errs = append(errs, fmt.Errorf("%s: service provider %q is disabled or removed; redis ACL not re-applied", label, r.ProviderName))
				continue
			}
			// An offline in-cluster agent is attempted once per cluster per
			// pass so it does not stall the rest behind repeated timeouts.
			key := ""
			if prov.Scope == services.ScopeInCluster {
				key = "cluster:" + r.Cluster
				if skipped[key] {
					continue
				}
			}
			if _, err := m.ensureViaProvider(ctx, r.EnvironmentID, r.Cluster, r.WorkspaceName, r.AppName, r.EnvName, r.Name, "redis", prov, existing, true); err != nil {
				if key != "" && shouldSkipClusterOnReconcileError(err) {
					skipped[key] = true
				}
				errs = append(errs, fmt.Errorf("%s: %w", label, err))
				continue
			}
		case r.ProviderScope == "":
			if m.redis == "" {
				continue // central admin Redis not configured: nothing to re-apply against
			}
			if _, err := m.redisUserFor(ctx, r.EnvironmentID, pgtype.UUID{}, "", r.Name, existing, true); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", label, err))
				continue
			}
			if err := m.ensureRedis(ctx, r.Name, r.Secret, r.Name+":"); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", label, err))
				continue
			}
		default:
			errs = append(errs, fmt.Errorf("%s: provider %q was removed; redis ACL not re-applied", label, r.ProviderName))
			continue
		}
		applied++
	}
	if len(errs) > 0 {
		log.Printf("redis ACL reconcile: re-applied %d of %d users, %d failed", applied, len(rows), len(errs))
	}
	return applied, errors.Join(errs...)
}

// shouldSkipClusterOnReconcileError reports whether a failed in-cluster
// reconcile indicates the cluster agent or Redis server itself is unavailable
// (so remaining environments on that cluster should be skipped for this pass),
// rather than a per-environment refusal (reserved, unowned, colliding, or
// invalid user) that must not block healthy environments.
func shouldSkipClusterOnReconcileError(err error) bool {
	if err == nil || IsRedisUserConflict(err) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "timed out waiting for agent") ||
		strings.Contains(msg, "wait in-cluster ") ||
		errors.Is(err, context.DeadlineExceeded) ||
		IsRedisDefaultUserOpen(err) ||
		strings.Contains(msg, "connect redis admin")
}
