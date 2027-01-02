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

// RedisAppACLRules returns the ACL SETUSER rules for an environment's Redis
// user. The user can only touch keys and pub/sub channels under prefix, and
// the server-wide admin and destructive surface is removed:
//
//   - "reset" first, so re-applying overwrites whatever an older Verto (or a
//     manual edit) left on the user instead of accumulating rules.
//   - -@admin -@dangerous drops ACL, CONFIG, FLUSHALL, FLUSHDB, SWAPDB, DEBUG,
//     SHUTDOWN, REPLICAOF, MODULE, MIGRATE, RESTORE, MONITOR, SLOWLOG, CLIENT
//     KILL/LIST/PAUSE, KEYS, SORT and friends. ACL SETUSER therefore cannot be
//     used to widen the key pattern and nothing can wipe other tenants' data.
//   - +info is granted back: ioredis (ready check), BullMQ (version check) and
//     Sidekiq call INFO, and it is otherwise read-only.
//   - FUNCTION, SCRIPT FLUSH/KILL/DEBUG are server-global (shared function
//     library, shared script cache, SCRIPT DEBUG SYNC blocks the server), so
//     they are denied; EVAL/EVALSHA stay (BullMQ and Sidekiq are Lua based),
//     and scripts run under the caller's own key/channel permissions.
//   - RANDOMKEY and PUBSUB CHANNELS/SHARDCHANNELS/NUMPAT enumerate other
//     tenants and are not filtered by key/channel patterns, so they are denied.
//   - CLIENT TRACKING is denied: a BCAST subscriber is pushed an invalidation
//     for every key written anywhere (on Redis 7.4 and Valkey 9.1.5, including
//     databases its ACL forbids), a live feed of other tenants' key names.
//     Apps that use client-side caching must turn it off.
//
// Known limit: SCAN and PUBSUB NUMSUB are not filtered by ACL key patterns on
// Redis or Valkey, so other tenants' key names (never their values) remain
// listable in prefix mode. SCAN is required by Sidekiq and django-redis.
func RedisAppACLRules(password, prefix string) []string {
	return []string{
		"reset",
		"on",
		">" + password,
		"~" + prefix + "*",
		"&" + prefix + "*",
		"+@all",
		"-@admin",
		"-@dangerous",
		"+info",
		"-function",
		"-script|flush",
		"-script|kill",
		"-script|debug",
		"-randomkey",
		"-client|tracking",
		"-pubsub|channels",
		"-pubsub|shardchannels",
		"-pubsub|numpat",
	}
}

// RedisDefaultUserOpen reports whether the server lets an unauthenticated
// client in (the stock "default" user has no password). Per-environment ACLs
// are meaningless then: an app can skip its own credentials, or
// "AUTH default x", and is the admin. adminAddr's credentials are ignored.
func RedisDefaultUserOpen(ctx context.Context, adminAddr string) (bool, error) {
	opts, err := redisOptionsFromAddr(adminAddr)
	if err != nil {
		return false, fmt.Errorf("parse redis admin url: %w", err)
	}
	opts.Username, opts.Password = "", ""
	client := redis.NewClient(opts)
	defer client.Close()
	err = client.Ping(ctx).Err()
	switch {
	case err == nil:
		return true, nil
	case strings.Contains(err.Error(), "NOAUTH") || strings.Contains(err.Error(), "WRONGPASS"):
		return false, nil
	default:
		return false, err
	}
}

// ErrRedisDefaultUserOpen is returned, before anything is written, when the
// server lets unauthenticated clients in. The message is stable: an in-cluster
// agent relays it as text. It says how to fix the server.
var ErrRedisDefaultUserOpen = errors.New("redis server accepts unauthenticated connections: its default user has no password, " +
	"so per-environment ACL users would isolate nothing (any app could connect without credentials and be the admin). " +
	"Nothing was changed. Set a password on the server (for example `redis-server --requirepass <password>`, or " +
	"`ACL SETUSER default on >password`) and put it in the admin URL (redis://:<password>@host:port, " +
	"VERTO_REDIS_ADMIN_URL or the provider's admin URL)")

// Refusals to touch a user Verto does not own. "ACL SETUSER ... reset" rewrites
// a user completely, so it must never run against the operator's own account
// (default, the admin URL's user) or against a user some other tenant or tool
// created under the same name.
var (
	ErrRedisReservedUser = errors.New("redis user name is reserved")
	ErrRedisUserNotOwned = errors.New("redis user exists but is not managed by Verto")
)

// IsRedisUserConflict reports whether err (possibly relayed as text by an
// agent) is a reserved-name or not-owned refusal.
func IsRedisUserConflict(err error) bool {
	return err != nil && (strings.Contains(err.Error(), ErrRedisReservedUser.Error()) ||
		strings.Contains(err.Error(), ErrRedisUserNotOwned.Error()))
}

// checkRedisUserReserved refuses reserved names before anything is sent.
func checkRedisUserReserved(name, adminUser string) error {
	switch {
	case name == "default":
		return fmt.Errorf("%w: %q is the server's built-in account", ErrRedisReservedUser, name)
	case adminUser != "" && name == adminUser:
		return fmt.Errorf("%w: %q is the admin user Verto itself connects as", ErrRedisReservedUser, name)
	case strings.HasPrefix(name, redisProbeUserPrefix):
		return fmt.Errorf("%w: names starting with %q are used for capability probes", ErrRedisReservedUser, redisProbeUserPrefix)
	}
	return nil
}

const redisProbeUserPrefix = "verto-probe-"

// redisUserOwnedByVerto reports whether an existing user has the shape Verto
// gives its users: exactly one key pattern, either "~<prefix>*" (prefix mode,
// and every user an older Verto created) or "~*" together with a db= rule
// (database mode). A missing user is fine (it will be created). Anything else
// is somebody else's account.
func redisUserOwnedByVerto(ctx context.Context, client *redis.Client, name, prefix string) error {
	list, err := client.Do(ctx, "ACL", "LIST").StringSlice()
	if err != nil {
		return fmt.Errorf("acl list: %w", err)
	}
	for _, line := range list {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "user" || fields[1] != name {
			continue
		}
		var keys []string
		hasDB := false
		for _, f := range fields[2:] {
			switch {
			case strings.HasPrefix(f, "db="):
				hasDB = true
			case strings.HasPrefix(f, "~"), strings.HasPrefix(f, "%"), f == "allkeys", strings.HasPrefix(f, "("):
				keys = append(keys, f)
			}
		}
		if len(keys) == 1 && (keys[0] == "~"+prefix+"*" || keys[0] == "~*" && hasDB) {
			return nil
		}
		return fmt.Errorf("%w: %q has key access %v, not the %q scope Verto sets; refusing to overwrite it. "+
			"Rename the environment, or delete that Redis user if it is a leftover",
			ErrRedisUserNotOwned, name, keys, prefix+"*")
	}
	return nil
}

// IsRedisDefaultUserOpen reports whether err (possibly relayed as text by an
// agent) is the open-default-user refusal.
func IsRedisDefaultUserOpen(err error) bool {
	return err != nil && strings.Contains(err.Error(), "redis server accepts unauthenticated connections")
}

// ensureRedis idempotently creates (or resets) the ACL user for an
// environment, scoped to its key prefix and stripped of admin commands.
func (m *Manager) ensureRedis(ctx context.Context, name, password, prefix string) error {
	return EnsureRedisDirect(ctx, m.redisAdmin, name, password, prefix)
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
	if err := checkRedisUserReserved(name, opts.Username); err != nil {
		return err
	}
	client := redis.NewClient(opts)
	defer client.Close()

	if err := client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("connect redis admin: %w", err)
	}
	// Refuse before touching anything: existing users stay exactly as they
	// are, and no new one is created, on a server where ACLs cannot isolate.
	open, err := RedisDefaultUserOpen(ctx, adminAddr)
	if err != nil {
		return fmt.Errorf("check redis default user: %w", err)
	}
	if open {
		return ErrRedisDefaultUserOpen
	}
	if err := redisUserOwnedByVerto(ctx, client, name, prefix); err != nil {
		return err
	}
	// ACL SETUSER applies every rule atomically, so re-running it on a live
	// user swaps the definition in place with no window where the user is
	// unrestricted or locked out. The rule list begins with "reset", so a user
	// provisioned by an older Verto (+@all) is overwritten rather than merged.
	if err := client.ACLSetUser(ctx, name, RedisAppACLRules(password, prefix)...).Err(); err != nil {
		return fmt.Errorf("acl setuser %q (Redis/Valkey 7.0+ is required for the hardened ACL rules): %w", name, err)
	}
	return nil
}
