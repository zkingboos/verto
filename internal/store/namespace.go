package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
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

// IsNamespaceOwnedError reports whether err is the database-level rejection
// of a namespace owned by another workspace.
func IsNamespaceOwnedError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == nsOwnedSQLState
}

// NamespaceAvailable reports whether workspaceID may use namespace on
// cluster: it is unowned or already owned by that workspace.
func (q *Queries) NamespaceAvailable(ctx context.Context, cluster, namespace string, workspaceID pgtype.UUID) (bool, error) {
	o, err := q.GetNamespaceOwner(ctx, GetNamespaceOwnerParams{Cluster: cluster, Namespace: namespace})
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return o.WorkspaceID == workspaceID, nil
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
	if o.OwnerWorkspaceID != o.EnvWorkspaceID {
		return ErrNamespaceOwned
	}
	return nil
}
