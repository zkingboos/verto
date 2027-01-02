package provision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

var pgIdentifierPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ValidatePostgresIdentifier enforces a strict PostgreSQL identifier charset
// (lowercase letter followed by up to 62 lowercase letters, digits, or
// underscores) so names crossing the central-to-agent boundary can never
// inject SQL.
func ValidatePostgresIdentifier(name string) error {
	if !pgIdentifierPattern.MatchString(name) {
		return fmt.Errorf("invalid postgres identifier %q: must match ^[a-z][a-z0-9_]{0,62}$", name)
	}
	return nil
}

// ValidatePostgresPassword rejects empty passwords and control/NUL characters.
func ValidatePostgresPassword(password string) error {
	if password == "" {
		return errors.New("postgres password is required")
	}
	for _, r := range password {
		if r < 0x20 || r == 0x7f {
			return errors.New("postgres password must not contain control characters")
		}
	}
	return nil
}

// quotePostgresLiteral safely quotes a SQL string literal by escaping single
// quotes (after ValidatePostgresPassword has rejected NUL/control bytes).
func quotePostgresLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// ensurePostgres idempotently creates the database and login role for an
// environment on the admin endpoint.
func (m *Manager) ensurePostgres(ctx context.Context, name, password string) error {
	return EnsurePostgresDirect(ctx, m.pgAdmin, name, password)
}

// EnsurePostgresDirect idempotently creates a role and database on adminDSN.
// Used by both the central (external/legacy) and the in-cluster agent.
func EnsurePostgresDirect(ctx context.Context, adminDSN, name, password string) error {
	if err := ValidatePostgresIdentifier(name); err != nil {
		return err
	}
	if err := ValidatePostgresPassword(password); err != nil {
		return err
	}

	conn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect postgres admin: %w", err)
	}
	defer conn.Close(ctx)

	ident := pgx.Identifier{name}.Sanitize()
	passLit := quotePostgresLiteral(password)

	var hasRole bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)", name).Scan(&hasRole); err != nil {
		return fmt.Errorf("check role %q: %w", name, err)
	}
	if !hasRole {
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD %s", ident, passLit)); err != nil {
			return fmt.Errorf("create role %q: %w", name, err)
		}
	} else {
		// keep the password in sync with the stored credential.
		if _, err := conn.Exec(ctx, fmt.Sprintf("ALTER ROLE %s WITH LOGIN PASSWORD %s", ident, passLit)); err != nil {
			return fmt.Errorf("alter role %q: %w", name, err)
		}
	}

	var hasDB bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&hasDB); err != nil {
		return fmt.Errorf("check database %q: %w", name, err)
	}
	if !hasDB {
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s OWNER %s", ident, ident)); err != nil {
			return fmt.Errorf("create database %q: %w", name, err)
		}
	}
	return nil
}
