package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrNamespaceOwned means a namespace already belongs to another workspace on
// the same cluster. The message is safe to show to any user and deliberately
// does not name the owning workspace.
var ErrNamespaceOwned = errors.New("namespace is already owned by another workspace on this cluster; choose a different namespace")

// nsOwnedSQLState is the SQLSTATE raised by the verto_claim_namespace trigger
// (migration 0022) when a different workspace uses an owned namespace.
const nsOwnedSQLState = "VN001"

// nsInvalidLabelPattern matches a valid Kubernetes DNS-1123 label.
var nsInvalidLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeNamespace trims and lowercases a namespace string.
func NormalizeNamespace(ns string) string {
	return strings.ToLower(strings.TrimSpace(ns))
}

// IsValidNamespace reports whether ns is a canonical lowercase DNS-1123 label.
func IsValidNamespace(ns string) bool {
	return nsInvalidLabelPattern.MatchString(ns)
}

// IsNamespaceOwnedError reports whether err is the database-level rejection
// of a namespace owned by another workspace.
func IsNamespaceOwnedError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == nsOwnedSQLState
}

// NamespaceAvailable reports whether workspaceID may use namespace on
// cluster: it is unowned or already owned by that workspace. Uses the
// SECURITY DEFINER helper so RLS-scoped verto_tenant connections get an
// accurate answer without exposing the owning workspace.
func (q *Queries) NamespaceAvailable(ctx context.Context, cluster, namespace string, workspaceID pgtype.UUID) (bool, error) {
	return q.IsNamespaceAvailable(ctx, IsNamespaceAvailableParams{
		Cluster: cluster, Namespace: NormalizeNamespace(namespace), WorkspaceID: workspaceID,
	})
}

// EnvironmentOwnsNamespace reports whether envID's workspace currently owns
// the environment's namespace on its cluster (read-only; fails closed when
// unowned or owned by another workspace).
func (q *Queries) EnvironmentOwnsNamespace(ctx context.Context, envID pgtype.UUID) (bool, error) {
	o, err := q.GetEnvironmentNamespaceOwner(ctx, envID)
	if err != nil {
		return false, err
	}
	return o.OwnerWorkspaceID.Valid && o.OwnerWorkspaceID == o.EnvWorkspaceID, nil
}

// EnsureNamespaceOwnership is the deploy-time guard: the environment's
// workspace must own (or be able to claim) the namespace it deploys into.
// Environments that predate enforcement and share a namespace with an older
// workspace's environment are rejected with ErrNamespaceOwned.
func (q *Queries) EnsureNamespaceOwnership(ctx context.Context, envID pgtype.UUID) error {
	o, err := q.GetEnvironmentNamespaceOwner(ctx, envID)
	if err != nil {
		return fmt.Errorf("lookup namespace owner: %w", err)
	}
	if !o.OwnerWorkspaceID.Valid {
		if err := q.ClaimNamespace(ctx, ClaimNamespaceParams{Cluster: o.Cluster, Namespace: o.Namespace, WorkspaceID: o.EnvWorkspaceID}); err != nil {
			return fmt.Errorf("claim namespace: %w", err)
		}
		if o, err = q.GetEnvironmentNamespaceOwner(ctx, envID); err != nil {
			return fmt.Errorf("lookup namespace owner: %w", err)
		}
	}
	if !o.OwnerWorkspaceID.Valid || o.OwnerWorkspaceID != o.EnvWorkspaceID {
		return ErrNamespaceOwned
	}
	return nil
}
