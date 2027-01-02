package provision

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ensurePostgres idempotently creates the database and login role for an
// environment on the admin endpoint. Names are sanitized to [a-z0-9_] and
// passwords to hex, so they are safe to embed as quoted identifiers/literals.
func (m *Manager) ensurePostgres(ctx context.Context, name, password string) error {
	return EnsurePostgresDirect(ctx, m.pgAdmin, name, password)
}

// EnsurePostgresDirect idempotently creates a role and database on adminDSN.
// Used by both the central (external/legacy) and the in-cluster agent.
func EnsurePostgresDirect(ctx context.Context, adminDSN, name, password string) error {
	conn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect postgres admin: %w", err)
	}
	defer conn.Close(ctx)

	var hasRole bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)", name).Scan(&hasRole); err != nil {
		return fmt.Errorf("check role %q: %w", name, err)
	}
	if !hasRole {
		if _, err := conn.Exec(ctx, fmt.Sprintf(`CREATE ROLE %q LOGIN PASSWORD '%s'`, name, password)); err != nil {
			return fmt.Errorf("create role %q: %w", name, err)
		}
	} else {
		// keep the password in sync with the stored credential.
		if _, err := conn.Exec(ctx, fmt.Sprintf(`ALTER ROLE %q WITH LOGIN PASSWORD '%s'`, name, password)); err != nil {
			return fmt.Errorf("alter role %q: %w", name, err)
		}
	}

	var hasDB bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&hasDB); err != nil {
		return fmt.Errorf("check database %q: %w", name, err)
	}
	if !hasDB {
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %q OWNER %q", name, name)); err != nil {
			return fmt.Errorf("create database %q: %w", name, err)
		}
	}
	return nil
}
