// Package browser implements the built-in read/write browsers for the
// workspace shared services: PostgreSQL SQL console (using the environment's
// role, never the admin/superuser), Redis keys/values (using the environment's
// ACL user) and S3 buckets/objects (using the environment's scoped key).
package browser

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const maxSQLRows = 200

// SQLResult is the outcome of one SQL console statement.
type SQLResult struct {
	Columns    []string
	Rows       [][]string
	CommandTag string
	Truncated  bool
}

// PostgresQuery runs sql on dsn and returns up to maxSQLRows result rows.
// dsn carries the environment's role/database credentials, never the admin.
func PostgresQuery(ctx context.Context, dsn, sql string) (SQLResult, error) {
	sql = strings.TrimSpace(sql)
	if sql == "" {
		return SQLResult{}, fmt.Errorf("SQL statement is required")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return SQLResult{}, fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(ctx)

	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return SQLResult{}, err
	}
	defer rows.Close()
	result := SQLResult{}
	for _, f := range rows.FieldDescriptions() {
		result.Columns = append(result.Columns, string(f.Name))
	}
	for rows.Next() {
		if len(result.Rows) >= maxSQLRows {
			result.Truncated = true
			break
		}
		vals, err := rows.Values()
		if err != nil {
			return SQLResult{}, err
		}
		row := make([]string, len(vals))
		for i, v := range vals {
			row[i] = formatPGValue(v)
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return SQLResult{}, err
	}
	result.CommandTag = rows.CommandTag().String()
	return result, nil
}

func formatPGValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		if utf8.Valid(x) {
			return string(x)
		}
		return `\x` + hex.EncodeToString(x)
	case time.Time:
		return x.Format(time.RFC3339)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}
