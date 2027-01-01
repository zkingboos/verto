package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// TxBeginner is implemented by *pgxpool.Pool and *pgx.Conn.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// WithWorkspaceScope runs fn inside a transaction with the transaction-local
// RLS scope (the Postgres setting `verto.workspace_id`) set to workspaceID.
// A restricted runtime role that is a member of `verto_tenant` (created by
// migration 0009) then sees and writes only rows belonging to that workspace;
// policies fail closed when the scope is unset, and the setting is cleared
// automatically when the transaction ends. Table owners and superusers keep
// bypassing RLS (owner mode) unless the database is configured with FORCE ROW
// LEVEL SECURITY and a restricted role.
func WithWorkspaceScope(ctx context.Context, db TxBeginner, workspaceID pgtype.UUID, fn func(*Queries) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin workspace scope tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tq := New(tx)
	if _, err := tq.SetWorkspaceScope(ctx, workspaceID); err != nil {
		return fmt.Errorf("set workspace scope: %w", err)
	}
	if err := fn(tq); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit workspace scope tx: %w", err)
	}
	return nil
}
