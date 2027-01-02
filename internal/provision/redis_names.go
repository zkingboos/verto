package provision

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// redisUserFor decides the ACL user name for an environment's Redis resource.
//
// An existing resource keeps the name recorded on its row. A new one gets the
// derived name, unless that name is the server's built-in "default" account or
// another environment on the same server already has it (resourceName()
// sanitizes and truncates, so "feature-x" and "feature_x", or two long branch
// names, can collide): then a short suffix of the environment id is appended.
// "ACL SETUSER ... reset" on a shared name would otherwise replace the other
// environment's password.
//
// An existing resource whose name is shared is refused: it cannot be re-applied
// without locking one of the environments out.
func (m *Manager) redisUserFor(ctx context.Context, envID, providerID pgtype.UUID, cluster, serverKey, derived string, existing store.ManagedResource, hasExisting bool) (string, error) {
	name := derived
	if hasExisting && existing.Name != "" {
		name = existing.Name
	}
	others, err := m.q.CountOtherRedisResourcesWithName(ctx, store.CountOtherRedisResourcesWithNameParams{
		Name: name, EnvironmentID: envID, ProviderID: providerID, Cluster: cluster, RedisServer: serverKey,
	})
	if err != nil {
		return "", fmt.Errorf("check redis user name: %w", err)
	}
	switch {
	case hasExisting:
		if err := checkRedisUserReserved(name, ""); err != nil {
			return "", err
		}
		if others > 0 {
			return "", fmt.Errorf("redis user %q is shared by %d other environment(s) on the same server; not re-applied "+
				"(it would lock one of them out). Remove or rename one of the environments", name, others)
		}
		return name, nil
	case others == 0 && checkRedisUserReserved(name, "") == nil:
		return name, nil
	}
	suffix := "_" + hex.EncodeToString(envID.Bytes[:4])
	if len(name)+len(suffix) > 63 {
		name = name[:63-len(suffix)]
	}
	return name + suffix, nil
}
