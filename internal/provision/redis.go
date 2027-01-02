package provision

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// ensureRedis idempotently creates (or resets) the ACL user for an
// environment, scoped to its key prefix.
func (m *Manager) ensureRedis(ctx context.Context, name, password, prefix string) error {
	return EnsureRedisDirect(ctx, m.redis, name, password, prefix)
}

// EnsureRedisDirect idempotently creates (or resets) a Redis ACL user on
// adminAddr (host:port or redis:// URL).
func EnsureRedisDirect(ctx context.Context, adminAddr, name, password, prefix string) error {
	opts, err := redisOptionsFromAddr(adminAddr)
	if err != nil {
		return fmt.Errorf("parse redis admin url: %w", err)
	}
	client := redis.NewClient(opts)
	defer client.Close()

	if err := client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("connect redis admin: %w", err)
	}
	// ACL SETUSER is idempotent: it replaces the user definition. The user is
	// limited to its own key prefix and enabled with its password.
	cmd := client.ACLSetUser(ctx, name,
		"on",
		">"+password,
		"~"+prefix+"*",
		"+@all",
	)
	if cmd.Err() != nil {
		return fmt.Errorf("acl setuser %q: %w", name, cmd.Err())
	}
	return nil
}
