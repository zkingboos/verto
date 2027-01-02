package provision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// redisTestImage is the server the ACL hardening is proven against. The same
// rules must hold on Redis and Valkey.
const redisTestImage = "redis:7-alpine"

// Valkey images: 9.1 is the first release with ACL db=<id> rules, 9.0 is the
// newest that lacks them.
const (
	valkey91Image = "valkey/valkey:9.1-alpine"
	valkey90Image = "valkey/valkey:9.0-alpine"
)

// redisTestAdminPassword is the password of the test servers' default user.
// Isolation only means something when the default user is locked, so the
// fixtures mirror a real deployment (docker-compose and the example
// manifests set requirepass as well).
const redisTestAdminPassword = "admin-secret"

// startRedisContainer boots a throwaway server with the default user
// password-protected and returns its host:port.
func startRedisContainer(t *testing.T, image string) string {
	t.Helper()
	return startServerContainer(t, image, redisTestAdminPassword)
}

// startServerContainer boots a Redis or Valkey server; password "" leaves the
// default user open (the stock, insecure configuration).
func startServerContainer(t *testing.T, image, password string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()
	bin := "redis-server"
	if strings.Contains(image, "valkey") {
		bin = "valkey-server"
	}
	cmd := []string{bin}
	if password != "" {
		cmd = append(cmd, "--requirepass", password)
	}
	c, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithCmd(cmd...),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	host, err := c.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := c.MappedPort(ctx, "6379/tcp")
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s:%s", host, port.Port())
}

func redisAdminURL(addr string) string {
	return "redis://:" + redisTestAdminPassword + "@" + addr
}

func redisAs(addr, user, pass string) *redis.Client {
	return redis.NewClient(&redis.Options{Addr: addr, Username: user, Password: pass})
}

// noperm reports whether err is a Redis/Valkey ACL permission refusal.
func noperm(err error) bool {
	return err != nil && strings.Contains(err.Error(), "NOPERM")
}

// TestRedisAppUserCannotEscapeOrWipe proves, against a real server, that an
// environment's Redis user cannot widen its own access (ACL SETUSER), wipe the
// instance (FLUSHALL/FLUSHDB/SWAPDB), reconfigure or stop it (CONFIG/SHUTDOWN/
// DEBUG), or read another environment's keys, while the commands BullMQ,
// Sidekiq, ioredis and Django rely on keep working.
func TestRedisAppUserCannotEscapeOrWipe(t *testing.T) {
	for _, image := range []string{redisTestImage, valkey91Image} {
		t.Run(image, func(t *testing.T) { testRedisAppUserCannotEscapeOrWipe(t, image) })
	}
}

func testRedisAppUserCannotEscapeOrWipe(t *testing.T, image string) {
	ctx := context.Background()
	addr := startRedisContainer(t, image)
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()

	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "acme_api_staging", "pw-staging", "acme_api_staging:"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "acme_api_prod", "pw-prod", "acme_api_prod:"); err != nil {
		t.Fatal(err)
	}
	// Sentinels written by the admin: the victim's key, and one outside every
	// tenant prefix. They must survive every attack below.
	if err := admin.Set(ctx, "acme_api_prod:secret", "prod-data", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := admin.Set(ctx, "unowned:key", "keep", 0).Err(); err != nil {
		t.Fatal(err)
	}

	app := redisAs(addr, "acme_api_staging", "pw-staging")
	defer app.Close()
	do := func(args ...any) error { return app.Do(ctx, args...).Err() }

	t.Run("normal use works", func(t *testing.T) {
		must := func(name string, err error) {
			t.Helper()
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		must("PING", do("PING"))
		must("SELECT 0", do("SELECT", 0))
		must("INFO (ioredis ready check, BullMQ, Sidekiq)", do("INFO"))
		must("INFO server", do("INFO", "server"))
		must("CLIENT SETNAME (BullMQ)", do("CLIENT", "SETNAME", "bull:worker"))
		must("CLIENT SETINFO (redis-py)", do("CLIENT", "SETINFO", "LIB-NAME", "redis-py"))
		must("HELLO 3", do("HELLO", "3"))
		must("SET EX", do("SET", "acme_api_staging:cache:a", "1", "EX", 60))
		must("GET", do("GET", "acme_api_staging:cache:a"))
		must("HSET", do("HSET", "acme_api_staging:h", "f", "v"))
		must("ZADD", do("ZADD", "acme_api_staging:z", 1, "m"))
		must("LPUSH", do("LPUSH", "acme_api_staging:q", "job"))
		must("BRPOP (Sidekiq)", do("BRPOP", "acme_api_staging:q", 1))
		must("XADD (BullMQ events)", do("XADD", "acme_api_staging:s", "*", "k", "v"))
		must("XREAD BLOCK", do("XREAD", "COUNT", 1, "BLOCK", 10, "STREAMS", "acme_api_staging:s", "0"))
		must("SCAN MATCH (django-redis, Sidekiq)", do("SCAN", 0, "MATCH", "acme_api_staging:*", "COUNT", 100))
		must("EXPIRE", do("EXPIRE", "acme_api_staging:cache:a", 30))
		must("DEL", do("DEL", "acme_api_staging:cache:a"))
		_, txErr := app.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, "acme_api_staging:tx", "1", 0)
			p.Incr(ctx, "acme_api_staging:ctr")
			return nil
		})
		must("MULTI/EXEC", txErr)
		// Lua on its own keys (BullMQ and Sidekiq are Lua based), both EVAL
		// and the EVALSHA path ioredis/redis-py use.
		script := redis.NewScript(`return redis.call('SET', KEYS[1], ARGV[1])`)
		must("EVAL/EVALSHA", script.Run(ctx, app, []string{"acme_api_staging:lua"}, "x").Err())
		must("SCRIPT LOAD", do("SCRIPT", "LOAD", "return 1"))
		must("PUBLISH own channel", do("PUBLISH", "acme_api_staging:events", "hi"))

		sub := app.Subscribe(ctx, "acme_api_staging:events")
		defer sub.Close()
		if _, err := sub.Receive(ctx); err != nil {
			t.Errorf("SUBSCRIBE own channel: %v", err)
		}
		psub := app.PSubscribe(ctx, "acme_api_staging:*")
		defer psub.Close()
		if _, err := psub.Receive(ctx); err != nil {
			t.Errorf("PSUBSCRIBE own pattern: %v", err)
		}
	})

	t.Run("cannot widen own access", func(t *testing.T) {
		for _, args := range [][]any{
			{"ACL", "SETUSER", "acme_api_staging", "~*", "+@all", "allchannels"},
			{"ACL", "SETUSER", "acme_api_prod", "nopass"},
			{"ACL", "SETUSER", "brandnew", "on", "nopass", "~*", "+@all"},
			{"ACL", "DELUSER", "acme_api_prod"},
			{"ACL", "LIST"},
			{"ACL", "GETUSER", "default"},
			{"ACL", "LOG"},
			{"AUTH", "default", ""},   // the default user must not be open
			{"AUTH", "default", "pw"}, // nor guessable
		} {
			err := do(args...)
			if err == nil {
				t.Errorf("%v succeeded", args)
			}
			if args[0] == "ACL" && !noperm(err) {
				t.Errorf("%v: want NOPERM, got %v", args, err)
			}
		}
		// The key pattern is still intact after the attempts.
		if err := do("GET", "acme_api_prod:secret"); !noperm(err) {
			t.Errorf("read another environment's key: got %v, want NOPERM", err)
		}
	})

	t.Run("cannot wipe or reconfigure the instance", func(t *testing.T) {
		for _, args := range [][]any{
			{"FLUSHALL"},
			{"FLUSHALL", "ASYNC"},
			{"FLUSHDB"},
			{"FLUSHDB", "SYNC"},
			{"SWAPDB", 0, 1},
			{"CONFIG", "GET", "*"},
			{"CONFIG", "SET", "maxmemory", "1"},
			{"CONFIG", "REWRITE"},
			{"CONFIG", "RESETSTAT"},
			{"SHUTDOWN", "NOSAVE"},
			{"SAVE"},
			{"BGSAVE"},
			{"BGREWRITEAOF"},
			{"REPLICAOF", "127.0.0.1", 1},
			{"SLAVEOF", "NO", "ONE"},
			{"MODULE", "LIST"},
			{"MONITOR"},
			{"SLOWLOG", "GET"},
			{"LATENCY", "LATEST"},
			{"KEYS", "*"},
			{"MIGRATE", "127.0.0.1", 1, "acme_api_staging:h", 0, 100},
			{"CLIENT", "LIST"},
			{"CLIENT", "KILL", "ID", 1},
			{"CLIENT", "PAUSE", 1000},
			{"CLIENT", "TRACKING", "ON", "BCAST"},
			{"FUNCTION", "FLUSH"},
			{"FUNCTION", "LOAD", "#!lua name=x\nredis.register_function('f', function() return 1 end)"},
			{"SCRIPT", "FLUSH"},
			{"SCRIPT", "KILL"},
			{"SCRIPT", "DEBUG", "SYNC"},
			{"RANDOMKEY"},
			{"CLIENT", "TRACKING", "ON", "BCAST"},
			{"PUBSUB", "CHANNELS"},
			{"PUBSUB", "NUMPAT"},
		} {
			if err := do(args...); !noperm(err) {
				t.Errorf("%v: want NOPERM, got %v", args, err)
			}
		}
	})

	t.Run("cannot reach another environment", func(t *testing.T) {
		for _, args := range [][]any{
			{"GET", "acme_api_prod:secret"},
			{"SET", "acme_api_prod:secret", "pwned"},
			{"DEL", "acme_api_prod:secret"},
			{"GET", "unowned:key"},
			{"PUBLISH", "acme_api_prod:events", "spoof"},
			{"EVAL", "return redis.call('GET', 'acme_api_prod:secret')", 0},
			{"RENAME", "acme_api_staging:h", "acme_api_prod:h"},
			{"COPY", "acme_api_prod:secret", "acme_api_staging:stolen"},
		} {
			if err := do(args...); !noperm(err) && (err == nil || !strings.Contains(err.Error(), "No permissions")) {
				t.Errorf("%v: want permission error, got %v", args, err)
			}
		}
		other := app.Subscribe(ctx, "acme_api_prod:events")
		defer other.Close()
		if _, err := other.Receive(ctx); err == nil {
			t.Error("subscribed to another environment's channel")
		}
		// SCAN and EXISTS cannot be denied without breaking Sidekiq and
		// django-redis; values and channels must still be unreachable.
	})

	t.Run("nothing was damaged", func(t *testing.T) {
		if got, err := admin.Get(ctx, "acme_api_prod:secret").Result(); err != nil || got != "prod-data" {
			t.Errorf("victim key = %q, %v", got, err)
		}
		if got, err := admin.Get(ctx, "unowned:key").Result(); err != nil || got != "keep" {
			t.Errorf("unowned key = %q, %v", got, err)
		}
		if err := admin.Do(ctx, "ACL", "GETUSER", "acme_api_prod").Err(); err != nil {
			t.Errorf("victim user vanished: %v", err)
		}
		// Re-authenticate fresh: the staging user's pattern is unchanged.
		fresh := redisAs(addr, "acme_api_staging", "pw-staging")
		defer fresh.Close()
		if err := fresh.Get(ctx, "acme_api_prod:secret").Err(); !noperm(err) {
			t.Errorf("fresh connection reads victim key: %v", err)
		}
	})
}

// TestRedisACLReapplyHardensExistingUser proves the upgrade path: a user
// created by an older Verto with +@all is overwritten (not merged) when the
// provisioner re-applies it, already-open connections keep working with the
// new, narrower rules, and the password/prefix follow the latest call.
func TestRedisDefaultUserOpenDetection(t *testing.T) {
	ctx := context.Background()
	locked := startRedisContainer(t, redisTestImage)
	if open, err := RedisDefaultUserOpen(ctx, redisAdminURL(locked)); err != nil || open {
		t.Errorf("password-protected server: open=%v err=%v, want closed", open, err)
	}
	// A stock server (no requirepass) is what makes isolation void.
	ctxRun := context.Background()
	c, err := testcontainers.Run(ctxRun, redisTestImage,
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	host, _ := c.Host(ctxRun)
	port, _ := c.MappedPort(ctxRun, "6379/tcp")
	openAddr := host + ":" + port.Port()
	if open, err := RedisDefaultUserOpen(ctx, openAddr); err != nil || !open {
		t.Errorf("stock server: open=%v err=%v, want open", open, err)
	}
}

func TestRedisACLReapplyHardensExistingUser(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, redisTestImage)
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()

	// What the pre-hardening provisioner created.
	if err := admin.Do(ctx, "ACL", "SETUSER", "legacy_app", "on", ">old-pw", "~legacy_app:*", "+@all").Err(); err != nil {
		t.Fatal(err)
	}
	old := redisAs(addr, "legacy_app", "old-pw")
	defer old.Close()
	if err := old.Do(ctx, "CONFIG", "GET", "maxmemory").Err(); err != nil {
		t.Fatalf("precondition: legacy user should be able to run CONFIG, got %v", err)
	}
	if err := old.Set(ctx, "legacy_app:k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}

	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "legacy_app", "old-pw", "legacy_app:"); err != nil {
		t.Fatal(err)
	}
	// Run it again: idempotent.
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "legacy_app", "old-pw", "legacy_app:"); err != nil {
		t.Fatal(err)
	}

	// The already-open connection (no reconnect) is now restricted...
	for _, args := range [][]any{{"CONFIG", "GET", "maxmemory"}, {"FLUSHALL"}, {"ACL", "SETUSER", "legacy_app", "~*"}} {
		if err := old.Do(ctx, args...).Err(); !noperm(err) {
			t.Errorf("%v on pre-existing connection: want NOPERM, got %v", args, err)
		}
	}
	// ...and still does its job and keeps its data.
	if got, err := old.Get(ctx, "legacy_app:k").Result(); err != nil || got != "v" {
		t.Errorf("GET after re-apply = %q, %v", got, err)
	}

	// The ACL describes exactly the current rules: no leftover +@all.
	info, err := admin.Do(ctx, "ACL", "GETUSER", "legacy_app").Result()
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprint(info); !strings.Contains(s, "-@admin") || !strings.Contains(s, "-@dangerous") {
		t.Errorf("user definition lacks the admin/dangerous denies: %s", s)
	}

	// Rotating the password through the same call replaces the old one.
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "legacy_app", "new-pw", "legacy_app:"); err != nil {
		t.Fatal(err)
	}
	if err := redisAs(addr, "legacy_app", "old-pw").Ping(ctx).Err(); err == nil {
		t.Error("old password still authenticates after rotation")
	}
	if err := redisAs(addr, "legacy_app", "new-pw").Ping(ctx).Err(); err != nil {
		t.Errorf("new password: %v", err)
	}
}

// TestRedisRefusesOpenDefaultUser: on a server whose default user has no
// password, per-environment ACLs isolate nothing, so provisioning is refused
// with a message saying how to fix it, before anything is written: no new
// user, and an existing user is neither changed nor wiped. Removing users
// (teardown) still works.
func TestRedisRefusesOpenDefaultUser(t *testing.T) {
	ctx := context.Background()
	addr := startServerContainer(t, redisTestImage, "") // stock: no requirepass
	admin := redis.NewClient(&redis.Options{Addr: addr})
	defer admin.Close()

	// A user an older Verto provisioned (+@all) that predates this refusal.
	if err := admin.Do(ctx, "ACL", "SETUSER", "old_env", "on", ">old-pw", "~old_env:*", "+@all").Err(); err != nil {
		t.Fatal(err)
	}
	before, err := admin.Do(ctx, "ACL", "GETUSER", "old_env").Result()
	if err != nil {
		t.Fatal(err)
	}

	for name, run := range map[string]func() error{
		"new user": func() error {
			return EnsureRedisDirect(ctx, addr, "new_env", "pw", "new_env:")
		},
		"existing user (reconcile)": func() error {
			return EnsureRedisDirect(ctx, addr, "old_env", "old-pw", "old_env:")
		},
		"with credentials in the admin URL": func() error {
			// the server does not require them, which is the problem
			return EnsureRedisDirect(ctx, "redis://:whatever@"+addr, "new_env", "pw", "new_env:")
		},
	} {
		err := run()
		if !errors.Is(err, ErrRedisDefaultUserOpen) || !IsRedisDefaultUserOpen(err) {
			t.Errorf("%s: got %v, want the open-default-user refusal", name, err)
			continue
		}
		for _, want := range []string{"default user has no password", "requirepass", "redis://:<password>@host:port", "Nothing was changed"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: message lacks %q: %v", name, want, err)
			}
		}
	}

	if admin.Do(ctx, "ACL", "GETUSER", "new_env").Err() == nil {
		t.Error("a user was created on an open server")
	}
	after, err := admin.Do(ctx, "ACL", "GETUSER", "old_env").Result()
	if err != nil {
		t.Fatalf("existing user vanished: %v", err)
	}
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("existing user was changed:\nbefore %v\nafter  %v", before, after)
	}
	old := redisAs(addr, "old_env", "old-pw")
	defer old.Close()
	if err := old.Set(ctx, "old_env:k", "v", 0).Err(); err != nil {
		t.Errorf("existing user no longer works: %v", err)
	}

	// Teardown is not blocked by the refusal.
	if err := DropRedisDirect(ctx, addr, "old_env"); err != nil {
		t.Fatalf("drop on an open server: %v", err)
	}
	if admin.Do(ctx, "ACL", "GETUSER", "old_env").Err() == nil {
		t.Error("drop left the user behind")
	}
}

// TestRedisAdminURLParseErrorRedacted verifies malformed admin URLs never leak
// embedded passwords through returned errors (which are logged by the
// reconciler and relayed back from in-cluster agents).
func TestRedisAdminURLParseErrorRedacted(t *testing.T) {
	ctx := context.Background()
	const secret = "S3cr3tPw"
	badURLs := []string{
		"redis://:" + secret + "%zz@127.0.0.1:16380",
		"redis://:" + secret + "@127.0.0.1:notaport",
		"redis://:" + secret + "@[invalid",
		"rediss://admin:" + secret + "%zz@127.0.0.1:6380",
	}
	for _, raw := range badURLs {
		if _, err := redisOptionsFromAddr(raw); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("redisOptionsFromAddr(%q) = %v, want redacted error", raw, err)
		}
		if _, err := RedisDefaultUserOpen(ctx, raw); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("RedisDefaultUserOpen(%q) = %v, want redacted error", raw, err)
		}
		if err := EnsureRedisDirect(ctx, raw, "acme_api_prod", "pw", "acme_api_prod:"); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("EnsureRedisDirect(%q) = %v, want redacted error", raw, err)
		}
		if err := DropRedisDirect(ctx, raw, "acme_api_prod"); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("DropRedisDirect(%q) = %v, want redacted error", raw, err)
		}
	}
}

// TestRedisRefusesReservedAndUnownedUsers verifies that "ACL SETUSER ... reset"
// and "ACL DELUSER" never touch the default user, the admin URL's user, probe
// users, or any pre-existing user whose ACL shape does not match Verto's.
func TestRedisRefusesReservedAndUnownedUsers(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, redisTestImage)
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()

	// Create a dedicated operator admin user (non-default username).
	const adminUser = "verto_admin"
	const adminUserPW = "verto-admin-pw"
	if err := admin.Do(ctx, "ACL", "SETUSER", adminUser, "on", ">"+adminUserPW, "~*", "&*", "+@all").Err(); err != nil {
		t.Fatal(err)
	}
	namedAdminURL := "redis://" + adminUser + ":" + adminUserPW + "@" + addr

	// Reserved names refused by EnsureRedisDirect and DropRedisDirect.
	for _, tc := range []struct {
		name  string
		url   string
		user  string
		check func() error
	}{
		{"default", redisAdminURL(addr), "default", func() error {
			return redisAs(addr, "default", redisTestAdminPassword).Ping(ctx).Err()
		}},
		{"admin username", namedAdminURL, adminUser, func() error {
			return redisAs(addr, adminUser, adminUserPW).Ping(ctx).Err()
		}},
		{"probe prefix", redisAdminURL(addr), "verto-probe-1234", func() error { return nil }},
	} {
		err := EnsureRedisDirect(ctx, tc.url, tc.user, "attacker-pw", tc.user+":")
		if !errors.Is(err, ErrRedisReservedUser) || !IsRedisUserConflict(err) {
			t.Errorf("Ensure(%s): got %v, want ErrRedisReservedUser", tc.name, err)
		}
		err = DropRedisDirect(ctx, tc.url, tc.user)
		if !errors.Is(err, ErrRedisReservedUser) || !IsRedisUserConflict(err) {
			t.Errorf("Drop(%s): got %v, want ErrRedisReservedUser", tc.name, err)
		}
		if err := tc.check(); err != nil {
			t.Errorf("%s login broken after refused ensure/drop: %v", tc.name, err)
		}
	}

	// Pre-existing users not shaped like Verto's must never be reset.
	unowned := map[string][]string{
		"op_allkeys":  {"on", ">op-pw", "~*", "+@all"},
		"op_other":    {"on", ">op-pw", "~other:*", "+ping", "+get"},
		"op_two_pats": {"on", ">op-pw", "~op_two_pats:*", "~extra:*", "+ping", "+get"},
		"op_readonly": {"on", ">op-pw", "%R~op_readonly:*", "+ping", "+get"},
		"op_nokeys":   {"on", ">op-pw", "-@all", "+ping"},
	}
	for user, rules := range unowned {
		args := append([]any{"ACL", "SETUSER", user}, toAny(rules)...)
		if err := admin.Do(ctx, args...).Err(); err != nil {
			t.Fatalf("seed %s: %v", user, err)
		}
		before, err := admin.Do(ctx, "ACL", "GETUSER", user).Result()
		if err != nil {
			t.Fatal(err)
		}
		err = EnsureRedisDirect(ctx, redisAdminURL(addr), user, "new-pw", user+":")
		if !errors.Is(err, ErrRedisUserNotOwned) || !IsRedisUserConflict(err) {
			t.Errorf("Ensure(%s): got %v, want ErrRedisUserNotOwned", user, err)
		}
		err = DropRedisDirect(ctx, redisAdminURL(addr), user)
		if !errors.Is(err, ErrRedisUserNotOwned) || !IsRedisUserConflict(err) {
			t.Errorf("Drop(%s): got %v, want ErrRedisUserNotOwned", user, err)
		}
		after, err := admin.Do(ctx, "ACL", "GETUSER", user).Result()
		if err != nil {
			t.Fatalf("%s vanished: %v", user, err)
		}
		if fmt.Sprint(before) != fmt.Sprint(after) {
			t.Errorf("%s was modified:\nbefore %v\nafter  %v", user, before, after)
		}
		if err := redisAs(addr, user, "op-pw").Ping(ctx).Err(); err != nil {
			t.Errorf("%s original password stopped working: %v", user, err)
		}
	}

	// A Verto-owned user can still be dropped, and dropping a missing user is idempotent.
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "verto_owned_drop", "owned-pw", "verto_owned_drop:"); err != nil {
		t.Fatalf("Ensure(verto_owned_drop): %v", err)
	}
	if err := DropRedisDirect(ctx, redisAdminURL(addr), "verto_owned_drop"); err != nil {
		t.Fatalf("Drop(verto_owned_drop): %v", err)
	}
	if err := DropRedisDirect(ctx, redisAdminURL(addr), "verto_owned_drop"); err != nil {
		t.Fatalf("Drop(missing): %v", err)
	}
}

func TestShouldSkipClusterOnReconcileError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"reserved user", fmt.Errorf("%w: default", ErrRedisReservedUser), false},
		{"unowned user", fmt.Errorf("%w: op_allkeys", ErrRedisUserNotOwned), false},
		{"shared name", errors.New(`redis user "shared" is shared by 1 other environment(s)`), false},
		{"validation", errors.New("invalid redis acl name"), false},
		{"agent timeout", errors.New("in-cluster redis provision timed out waiting for agent on c1"), true},
		{"wait error", errors.New("wait in-cluster redis provision on c1: boom"), true},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"default user open", ErrRedisDefaultUserOpen, true},
		{"connect redis admin", errors.New("connect redis admin: dial tcp refused"), true},
	} {
		if got := shouldSkipClusterOnReconcileError(tc.err); got != tc.want {
			t.Errorf("%s: shouldSkipClusterOnReconcileError(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// TestRedisClientTrackingBcastDenied verifies that a tenant cannot subscribe
// to CLIENT TRACKING ON BCAST and receive invalidation pushes carrying other
// tenants' key names.
func TestRedisClientTrackingBcastDenied(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, redisTestImage)
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "tenant_a", "pw-a", "tenant_a:"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureRedisDirect(ctx, redisAdminURL(addr), "tenant_b", "pw-b", "tenant_b:"); err != nil {
		t.Fatal(err)
	}
	a := redis.NewClient(&redis.Options{Addr: addr, Username: "tenant_a", Password: "pw-a", Protocol: 3})
	defer a.Close()
	if err := a.Do(ctx, "CLIENT", "TRACKING", "ON", "BCAST").Err(); !noperm(err) {
		t.Fatalf("CLIENT TRACKING ON BCAST: want NOPERM, got %v", err)
	}
	// Even with a prefix filter on its own namespace it stays denied.
	if err := a.Do(ctx, "CLIENT", "TRACKING", "ON", "BCAST", "PREFIX", "tenant_b:").Err(); !noperm(err) {
		t.Fatalf("CLIENT TRACKING ON BCAST PREFIX: want NOPERM, got %v", err)
	}
	b := redisAs(addr, "tenant_b", "pw-b")
	defer b.Close()
	if err := b.Set(ctx, "tenant_b:leak-key-name", "secret", 0).Err(); err != nil {
		t.Fatal(err)
	}
}
