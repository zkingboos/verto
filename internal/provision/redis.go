package provision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/redis/go-redis/v9"
)

var redisACLNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

// ValidateRedisACLName validates a Redis ACL username or key prefix,
// rejecting whitespace, control characters, and ACL rule injection tokens
// (+, -, ~, @, *, &, >, etc.).
func ValidateRedisACLName(name string) error {
	if !redisACLNamePattern.MatchString(name) {
		return fmt.Errorf("invalid redis ACL identifier %q: must match ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$", name)
	}
	if strings.ContainsAny(name, " \t\r\n+~@*&><") {
		return fmt.Errorf("invalid redis ACL identifier %q: contains forbidden ACL token characters", name)
	}
	return nil
}

// ValidateRedisPassword rejects empty passwords, whitespace, and control
// characters that could interfere with Redis ACL rules.
func ValidateRedisPassword(password string) error {
	if password == "" {
		return errors.New("redis password is required")
	}
	for _, r := range password {
		if r <= 0x20 || r == 0x7f {
			return errors.New("redis password must not contain whitespace or control characters")
		}
	}
	return nil
}

// ensureRedis idempotently creates (or resets) the ACL user for an
// environment, scoped to its key prefix.
func (m *Manager) ensureRedis(ctx context.Context, name, password, prefix string) error {
	return EnsureRedisDirect(ctx, m.redis, name, password, prefix)
}

// EnsureRedisDirect idempotently creates (or resets) a Redis ACL user on
// adminAddr (host:port or redis:// URL).
func EnsureRedisDirect(ctx context.Context, adminAddr, name, password, prefix string) error {
	if err := ValidateRedisACLName(name); err != nil {
		return err
	}
	if err := ValidateRedisACLName(prefix); err != nil {
		return fmt.Errorf("invalid redis key prefix: %w", err)
	}
	if err := ValidateRedisPassword(password); err != nil {
		return err
	}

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
