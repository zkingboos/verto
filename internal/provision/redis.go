package provision

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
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
	return redisACLRules(password, RedisSpec{Isolation: RedisIsolationPrefix, Prefix: prefix})
}

// redisACLRules builds the rule list for spec (see RedisAppACLRules for the
// command policy, which is identical in both modes).
//
// Database mode replaces the key prefix with the Valkey 9.1 rule db=<id>: keys
// are unprefixed (~*) but every command, SELECT, MOVE, COPY ... DB, SWAPDB,
// FLUSHALL and Lua redis.call('SELECT') is refused outside that database.
// Pub/sub channels are server-global and not partitioned by database, so they
// stay scoped to the environment's name prefix in both modes.
func redisACLRules(password string, spec RedisSpec) []string {
	keys, db := "~"+spec.Prefix+"*", ""
	switch {
	case spec.Isolation == RedisIsolationDatabase:
		keys, db = "~*", "db="+strconv.Itoa(spec.DB)
	case spec.PinDB0:
		db = "db=0"
	}
	rules := []string{
		"reset",
		"on",
		">" + password,
		keys,
		"&" + spec.Prefix + "*",
	}
	if db != "" {
		rules = append(rules, db)
	}
	return append(rules,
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
	)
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
// (database mode). When re-applying an existing database-mode user (!Fresh),
// "~*" with Verto's exact "&<prefix>*" channel pattern is also accepted so
// reconcile can repair drift such as a manual "alldbs". A missing user is fine
// (it will be created). Anything else is somebody else's account.
func redisUserOwnedByVerto(ctx context.Context, client *redis.Client, name string, spec RedisSpec) error {
	list, err := client.Do(ctx, "ACL", "LIST").StringSlice()
	if err != nil {
		return fmt.Errorf("acl list: %w", err)
	}
	wantPrefixKey := "~" + spec.Prefix + "*"
	wantChan := "&" + spec.Prefix + "*"
	for _, line := range list {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "user" || fields[1] != name {
			continue
		}
		var keys []string
		hasDB, hasOwnChan := false, false
		for _, f := range fields[2:] {
			switch {
			case strings.HasPrefix(f, "db="):
				hasDB = true
			case f == wantChan:
				hasOwnChan = true
			case strings.HasPrefix(f, "~"), strings.HasPrefix(f, "%"), f == "allkeys", strings.HasPrefix(f, "("):
				keys = append(keys, f)
			}
		}
		driftedDB := spec.Isolation == RedisIsolationDatabase && !spec.Fresh && hasOwnChan && len(keys) == 1 && keys[0] == "~*"
		if len(keys) == 1 && (keys[0] == wantPrefixKey || keys[0] == "~*" && hasDB || driftedDB) {
			return nil
		}
		return fmt.Errorf("%w: %q has key access %v, not the %q scope Verto sets; refusing to overwrite it. "+
			"Rename the environment, or delete that Redis user if it is a leftover",
			ErrRedisUserNotOwned, name, keys, spec.Prefix+"*")
	}
	return nil
}

// IsRedisDefaultUserOpen reports whether err (possibly relayed as text by an
// agent) is the open-default-user refusal.
func IsRedisDefaultUserOpen(err error) bool {
	return err != nil && strings.Contains(err.Error(), "redis server accepts unauthenticated connections")
}

// Isolation modes for an environment's Redis user.
const (
	// RedisIsolationPrefix confines the user to keys and channels under
	// "<name>:" in database 0 (works on Redis and Valkey 7+).
	RedisIsolationPrefix = "prefix"
	// RedisIsolationDatabase confines the user to one logical database with
	// the Valkey 9.1 ACL rule db=<id>; keys are not prefixed.
	RedisIsolationDatabase = "database"
)

// RedisSpec describes the isolation applied to one environment's user.
type RedisSpec struct {
	Isolation string // RedisIsolationPrefix (default) or RedisIsolationDatabase
	// Prefix is "<name>:". It scopes keys in prefix mode and pub/sub channels
	// in both modes.
	Prefix string
	// DB is the logical database index in database mode (>= 1; database 0 is
	// kept for prefix-mode environments).
	DB int
	// PinDB0 pins a prefix-mode user to database 0 when the server supports
	// db=<id> rules. Without it a prefix user could SELECT an index that
	// belongs to a database-mode environment and write prefixed keys into it.
	PinDB0 bool
	// Fresh marks a just-allocated database index: it must be empty, or the
	// call fails with ErrRedisDBNotEmpty so the caller can pick another. Not
	// set when re-applying a user that already owns the index.
	Fresh bool
	// FlushDB >= 1 empties that logical database after the user is applied.
	// Used when leaving database mode: the new rules cut the user off from
	// the index first, then its data is deleted so the index is reusable.
	FlushDB int
}

// Errors returned for database mode. The messages are stable substrings: an
// in-cluster agent reports them as text, and the central matches them with
// the Is* helpers below.
var (
	ErrRedisDatabaseACLUnsupported = errors.New("redis server does not support database ACLs (db=<id>; requires Valkey 9.1+)")
	ErrRedisDBNotEmpty             = errors.New("redis database not empty")
	ErrRedisDBOutOfRange           = errors.New("redis database out of range")
)

// IsRedisDBNotEmpty reports whether err (possibly relayed as text by an agent)
// says the chosen logical database already holds keys.
func IsRedisDBNotEmpty(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrRedisDBNotEmpty.Error())
}

// IsRedisDBOutOfRange reports whether err says the index is beyond the
// server's `databases` limit.
func IsRedisDBOutOfRange(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrRedisDBOutOfRange.Error())
}

// IsRedisDatabaseACLUnsupported reports whether err says the server cannot
// enforce db=<id> rules.
func IsRedisDatabaseACLUnsupported(err error) bool {
	return err != nil && strings.Contains(err.Error(), "does not support database ACLs")
}

// EnsureRedisDirect idempotently creates (or resets) a prefix-mode Redis ACL
// user on adminAddr (host:port or redis:// URL).
func EnsureRedisDirect(ctx context.Context, adminAddr, name, password, prefix string) error {
	return EnsureRedisUser(ctx, adminAddr, name, password, RedisSpec{Isolation: RedisIsolationPrefix, Prefix: prefix})
}

func (spec RedisSpec) validate() error {
	if err := ValidateRedisACLName(spec.Prefix); err != nil {
		return fmt.Errorf("invalid redis key prefix: %w", err)
	}
	switch spec.Isolation {
	case "", RedisIsolationPrefix:
		if spec.DB != 0 {
			return errors.New("redis prefix isolation does not take a database index")
		}
	case RedisIsolationDatabase:
		if spec.DB < 1 {
			return errors.New("redis database isolation needs a database index >= 1 (database 0 is reserved for prefix mode)")
		}
	default:
		return fmt.Errorf("unknown redis isolation %q", spec.Isolation)
	}
	return nil
}

// EnsureRedisUser idempotently creates (or rewrites) the ACL user for an
// environment on adminAddr (host:port or redis:// URL).
//
// In database mode it refuses, and never falls back to an unisolated or
// prefix-only user, when the server cannot enforce db=<id>, when its default
// user is unauthenticated (refused in both modes),
// when the index is beyond the server's `databases`,
// or, for a Fresh index, when it already holds keys.
// After applying, it authenticates as the user and confirms that SELECT on
// another database is refused, removing the user if it is not.
func EnsureRedisUser(ctx context.Context, adminAddr, name, password string, spec RedisSpec) error {
	if err := ValidateRedisACLName(name); err != nil {
		return err
	}
	if err := spec.validate(); err != nil {
		return err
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
	opts.DB = 0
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
	if err := redisUserOwnedByVerto(ctx, client, name, spec); err != nil {
		return err
	}

	if spec.Isolation == RedisIsolationDatabase {
		if err := checkDatabaseMode(ctx, client, name, spec.DB, spec.Fresh); err != nil {
			return err
		}
	} else if spec.PinDB0 {
		// Only pin when the server can; otherwise the user keeps the prefix
		// rules alone (database mode is refused on such a server anyway).
		ok, _, err := redisSupportsDatabaseACL(ctx, client)
		if err != nil {
			return err
		}
		spec.PinDB0 = ok
	}
	// ACL SETUSER applies every rule atomically, so re-running it on a live
	// user swaps the definition in place with no window where the user is
	// unrestricted or locked out. The rule list begins with "reset", so a user
	// provisioned by an older Verto (+@all) is overwritten rather than merged.
	if err := client.ACLSetUser(ctx, name, redisACLRules(password, spec)...).Err(); err != nil {
		return fmt.Errorf("acl setuser %q (Redis/Valkey 7.0+ is required for the hardened ACL rules): %w", name, err)
	}

	if spec.Isolation == RedisIsolationDatabase {
		if err := verifyDatabaseBinding(ctx, opts, name, password, spec.DB); err != nil {
			// Only drop a user we just created, or one that failed isolation
			// verification (could SELECT another database). A transient error
			// while re-applying an existing user must not cause an outage.
			if spec.Fresh || IsRedisDatabaseACLUnsupported(err) {
				_ = client.ACLDelUser(ctx, name).Err()
			}
			return err
		}
	}
	if spec.FlushDB >= 1 {
		if err := FlushRedisDatabase(ctx, adminAddr, spec.FlushDB); err != nil {
			return err
		}
	}
	return nil
}

// checkDatabaseMode runs the refusals that must hold before a database-mode
// user is written.
func checkDatabaseMode(ctx context.Context, client *redis.Client, name string, db int, fresh bool) error {
	ok, version, err := redisSupportsDatabaseACL(ctx, client)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w (server reports %s)", ErrRedisDatabaseACLUnsupported, version)
	}
	limit, err := redisDatabaseCount(ctx, client)
	if err != nil {
		return err
	}
	if db >= limit {
		return fmt.Errorf("%w: index %d but the server has %d databases (raise `databases` in its config)", ErrRedisDBOutOfRange, db, limit)
	}
	if !fresh {
		return nil // re-applying the user that already owns this database
	}
	// Server-side claim check: catches two registrations pointing at the same
	// physical server via different hostnames/aliases, or a second Verto
	// instance sharing this Valkey server.
	list, err := client.Do(ctx, "ACL", "LIST").StringSlice()
	if err != nil {
		return fmt.Errorf("acl list: %w", err)
	}
	want := "db=" + strconv.Itoa(db)
	for _, line := range list {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "user" || fields[1] == name {
			continue
		}
		for _, f := range fields[2:] {
			if f == want {
				return fmt.Errorf("%w: database %d is already bound to Redis user %q", ErrRedisDBNotEmpty, db, fields[1])
			}
		}
	}
	opts := *client.Options()
	opts.DB = db
	dbClient := redis.NewClient(&opts)
	defer dbClient.Close()
	n, err := dbClient.DBSize(ctx).Result()
	if err != nil {
		return fmt.Errorf("dbsize of database %d: %w", db, err)
	}
	if n != 0 {
		return fmt.Errorf("%w: database %d holds %d keys already", ErrRedisDBNotEmpty, db, n)
	}
	return nil
}

// redisSupportsDatabaseACL probes the server for real: it creates a throwaway
// user with a db= rule. Servers that do not know the rule (Redis of any
// version, Valkey before 9.1) reject it. version is only for the message.
func redisSupportsDatabaseACL(ctx context.Context, client *redis.Client) (ok bool, version string, err error) {
	version = redisServerVersion(ctx, client)
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return false, version, err
	}
	probe := "verto-probe-" + hex.EncodeToString(rnd[:])
	setErr := client.ACLSetUser(ctx, probe, "reset", "off", "db=1").Err()
	_ = client.ACLDelUser(ctx, probe).Err()
	if setErr == nil {
		return true, version, nil
	}
	if strings.Contains(setErr.Error(), "Error in ACL SETUSER modifier") || strings.Contains(setErr.Error(), "Syntax error") {
		return false, version, nil
	}
	return false, version, fmt.Errorf("probe database ACL support: %w", setErr)
}

func redisServerVersion(ctx context.Context, client *redis.Client) string {
	info, err := client.Info(ctx, "server").Result()
	if err != nil {
		return "unknown version"
	}
	var redisV, valkeyV string
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "valkey_version:"):
			valkeyV = strings.TrimPrefix(line, "valkey_version:")
		case strings.HasPrefix(line, "redis_version:"):
			redisV = strings.TrimPrefix(line, "redis_version:")
		}
	}
	if valkeyV != "" {
		return "Valkey " + valkeyV
	}
	if redisV != "" {
		return "Redis " + redisV
	}
	return "unknown version"
}

func redisDatabaseCount(ctx context.Context, client *redis.Client) (int, error) {
	res, err := client.ConfigGet(ctx, "databases").Result()
	if err != nil {
		return 0, fmt.Errorf("read databases limit: %w", err)
	}
	n, err := strconv.Atoi(res["databases"])
	if err != nil || n < 1 {
		return 0, fmt.Errorf("unexpected databases limit %q", res["databases"])
	}
	return n, nil
}

// verifyDatabaseBinding authenticates as the new user and checks the binding
// holds: its own database works, every other one is refused.
func verifyDatabaseBinding(ctx context.Context, adminOpts *redis.Options, name, password string, db int) error {
	opts := *adminOpts
	opts.Username, opts.Password, opts.DB = name, password, db
	opts.DisableIdentity = true
	c := redis.NewClient(&opts)
	defer c.Close()
	if err := c.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("verify database user %q: %w", name, err)
	}
	other := 0
	if db == 0 {
		other = 1
	}
	if err := c.Do(ctx, "SELECT", other).Err(); err == nil {
		return fmt.Errorf("%w: user %q could SELECT database %d", ErrRedisDatabaseACLUnsupported, name, other)
	} else if !strings.Contains(err.Error(), "NOPERM") {
		return fmt.Errorf("verify database user %q select %d: %w", name, other, err)
	}
	return nil
}
