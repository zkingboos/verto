package store

import (
	"context"
	"errors"
	"fmt"
)

// InTx runs fn with queries bound to one transaction, committing when fn
// returns nil. q must be backed by a pool or connection.
func (q *Queries) InTx(ctx context.Context, fn func(*Queries) error) error {
	db, ok := q.db.(TxBeginner)
	if !ok {
		return errors.New("store: database handle cannot start a transaction")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(q.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
