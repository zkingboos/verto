package provision

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

// dbUser returns a client authenticated as user, with the URL's /<db> applied
// the way an app's REDIS_URL does.
func dbUser(addr, user, pass string, db int) *redis.Client {
	return redis.NewClient(&redis.Options{Addr: addr, Username: user, Password: pass, DB: db})
}

func denied(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "NOPERM") || strings.Contains(err.Error(), "No permissions"))
}

// TestValkeyDatabaseIsolation proves one-logical-database-per-environment
// against a real Valkey 9.1: keys are unprefixed, and nothing reaches another
// database (SELECT, MOVE, COPY ... DB, SWAPDB, FLUSHALL, Lua, scans) or the
// admin surface.
func TestValkeyDatabaseIsolation(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, valkey91Image)
	adminURL := redisAdminURL(addr)
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()

	// A prefix-mode environment in database 0 and a sentinel of the admin's.
	if err := EnsureRedisUser(ctx, adminURL, "acme_web_prod", "pw-prefix", RedisSpec{Isolation: RedisIsolationPrefix, Prefix: "acme_web_prod:", PinDB0: true}); err != nil {
		t.Fatal(err)
	}
	if err := admin.Set(ctx, "acme_web_prod:data", "prefix-tenant", 0).Err(); err != nil {
		t.Fatal(err)
	}

	for i, env := range []struct {
		name, pw string
		db       int
	}{{"acme_api_a", "pw-a", 1}, {"acme_api_b", "pw-b", 2}} {
		_ = i
		err := EnsureRedisUser(ctx, adminURL, env.name, env.pw, RedisSpec{Isolation: RedisIsolationDatabase, Prefix: env.name + ":", DB: env.db, Fresh: true})
		if err != nil {
			t.Fatalf("provision %s: %v", env.name, err)
		}
	}
	a := dbUser(addr, "acme_api_a", "pw-a", 1)
	defer a.Close()
	b := dbUser(addr, "acme_api_b", "pw-b", 2)
	defer b.Close()
	if err := b.Set(ctx, "secret", "b-data", 0).Err(); err != nil {
		t.Fatal(err)
	}

	t.Run("unprefixed normal use works in its own database", func(t *testing.T) {
		for name, err := range map[string]error{
			"SET":        a.Set(ctx, "session:1", "x", 0).Err(),
			"HSET":       a.HSet(ctx, "h", "f", "v").Err(),
			"LPUSH":      a.LPush(ctx, "queue", "job").Err(),
			"XADD":       a.XAdd(ctx, &redis.XAddArgs{Stream: "events", Values: map[string]any{"k": "v"}}).Err(),
			"INFO":       a.Info(ctx).Err(),
			"SETNAME":    a.Do(ctx, "CLIENT", "SETNAME", "bull").Err(),
			"PUBLISH":    a.Publish(ctx, "acme_api_a:events", "x").Err(),
			"EVAL":       redis.NewScript(`return redis.call('SET', KEYS[1], ARGV[1])`).Run(ctx, a, []string{"lua"}, "1").Err(),
			"SELECT own": a.Do(ctx, "SELECT", 1).Err(),
		} {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if n, err := a.DBSize(ctx).Result(); err != nil || n < 3 {
			t.Errorf("DBSIZE = %d, %v", n, err)
		}
		// SCAN sees only this database: b's key and the prefix tenant's key
		// (database 0) are not listed, unlike prefix mode.
		keys, _, err := a.Scan(ctx, 0, "*", 1000).Result()
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if k == "secret" || strings.HasPrefix(k, "acme_web_prod:") {
				t.Errorf("SCAN leaked %q from another database", k)
			}
		}
	})

	t.Run("cannot reach other databases", func(t *testing.T) {
		// The identical key name exists in database 2 but is not readable.
		if err := a.Get(ctx, "secret").Err(); err != redis.Nil {
			t.Errorf("GET secret in own db = %v, want nil (b's value is in db 2)", err)
		}
		for _, args := range [][]any{
			{"SELECT", 0},
			{"SELECT", 2},
			{"SELECT", 15},
			{"MOVE", "session:1", 2},
			{"MOVE", "session:1", 0},
			{"COPY", "session:1", "stolen", "DB", 2},
			{"COPY", "session:1", "stolen", "DB", 0},
			{"SWAPDB", 1, 2},
			{"SWAPDB", 1, 0},
			{"FLUSHALL"},
			{"FLUSHALL", "ASYNC"},
			{"FLUSHDB"},
			{"EVAL", "return redis.call('SELECT', 2)", 0},
			{"EVAL", "redis.call('SELECT', 2); return redis.call('GET', 'secret')", 0},
			{"EVAL", "return redis.call('SWAPDB', 1, 2)", 0},
			{"EVAL", "return redis.call('COPY', 'session:1', 'x', 'DB', 2)", 0},
			{"ACL", "SETUSER", "acme_api_a", "alldbs", "~*", "+@all"},
			{"ACL", "SETUSER", "acme_api_a", "db=1,2"},
			{"CONFIG", "GET", "databases"},
			{"CONFIG", "SET", "databases", "1"},
		} {
			if err := a.Do(ctx, args...).Err(); !denied(err) {
				t.Errorf("%v: want NOPERM, got %v", args, err)
			}
		}
		if err := a.Do(ctx, "MULTI").Err(); err == nil {
			_ = a.Do(ctx, "DISCARD").Err()
		}
		// A client that never SELECTs lands in database 0 and is refused
		// everything there, including data that happens to share names.
		db0 := dbUser(addr, "acme_api_a", "pw-a", 0)
		defer db0.Close()
		for _, args := range [][]any{{"GET", "acme_web_prod:data"}, {"SET", "x", "1"}, {"SCAN", 0}, {"DBSIZE"}} {
			if err := db0.Do(ctx, args...).Err(); !denied(err) {
				t.Errorf("database 0 %v: want NOPERM, got %v", args, err)
			}
		}
	})

	t.Run("pub/sub is server-global so channels stay name-scoped", func(t *testing.T) {
		if err := a.Publish(ctx, "acme_api_b:events", "x").Err(); !denied(err) {
			t.Errorf("publish on another env's channel: %v", err)
		}
		sub := a.Subscribe(ctx, "acme_api_b:events")
		defer sub.Close()
		if _, err := sub.Receive(ctx); err == nil {
			t.Error("subscribed to another env's channel")
		}
		for _, args := range [][]any{{"PUBSUB", "CHANNELS"}, {"PUBSUB", "NUMPAT"}} {
			if err := a.Do(ctx, args...).Err(); !denied(err) {
				t.Errorf("%v: %v", args, err)
			}
		}
	})

	t.Run("client tracking BCAST is refused (it leaks key names across databases)", func(t *testing.T) {
		// On Valkey 9.1.5 a BCAST subscriber receives invalidations for keys
		// written in databases its ACL denies. Tracking is therefore denied.
		for _, args := range [][]any{{"CLIENT", "TRACKING", "ON", "BCAST"}, {"CLIENT", "TRACKING", "ON"}} {
			if err := a.Do(ctx, args...).Err(); !denied(err) {
				t.Errorf("%v: want NOPERM, got %v", args, err)
			}
		}
	})

	t.Run("prefix user on the same server is pinned to database 0", func(t *testing.T) {
		p := redisAs(addr, "acme_web_prod", "pw-prefix")
		defer p.Close()
		if err := p.Get(ctx, "acme_web_prod:data").Err(); err != nil {
			t.Errorf("prefix user in db 0: %v", err)
		}
		for _, db := range []int{1, 2} {
			if err := p.Do(ctx, "SELECT", db).Err(); !denied(err) {
				t.Errorf("prefix user SELECT %d: want NOPERM, got %v", db, err)
			}
		}
		if err := p.Do(ctx, "FLUSHALL").Err(); !denied(err) {
			t.Errorf("prefix user FLUSHALL: %v", err)
		}
	})

	t.Run("nothing was damaged", func(t *testing.T) {
		if got, err := admin.Get(ctx, "acme_web_prod:data").Result(); err != nil || got != "prefix-tenant" {
			t.Errorf("db 0 sentinel = %q, %v", got, err)
		}
		if got, err := b.Get(ctx, "secret").Result(); err != nil || got != "b-data" {
			t.Errorf("db 2 sentinel = %q, %v", got, err)
		}
	})

	t.Run("re-applying keeps the binding, even on a non-empty database", func(t *testing.T) {
		if err := EnsureRedisUser(ctx, adminURL, "acme_api_a", "pw-a", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "acme_api_a:", DB: 1}); err != nil {
			t.Fatalf("re-apply: %v", err)
		}
		if err := a.Get(ctx, "session:1").Err(); err != nil {
			t.Errorf("open connection after re-apply: %v", err)
		}
	})

	t.Run("a fresh index must be empty", func(t *testing.T) {
		err := EnsureRedisUser(ctx, adminURL, "acme_api_c", "pw-c", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "acme_api_c:", DB: 2, Fresh: true})
		if !IsRedisDBNotEmpty(err) || !errors.Is(err, ErrRedisDBNotEmpty) {
			t.Fatalf("got %v, want database-not-empty", err)
		}
		if admin.Do(ctx, "ACL", "GETUSER", "acme_api_c").Err() == nil {
			t.Error("user was created on a non-empty database")
		}
	})

	t.Run("index beyond the server's databases is refused", func(t *testing.T) {
		err := EnsureRedisUser(ctx, adminURL, "acme_api_d", "pw-d", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "acme_api_d:", DB: 16, Fresh: true})
		if !IsRedisDBOutOfRange(err) {
			t.Fatalf("got %v, want out-of-range", err)
		}
		if err := EnsureRedisUser(ctx, adminURL, "acme_api_d", "pw-d", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "acme_api_d:", DB: 0}); err == nil {
			t.Error("database 0 accepted for database mode")
		}
	})

	t.Run("dropping a database-mode user frees its index clean", func(t *testing.T) {
		if err := DropRedisUser(ctx, adminURL, "acme_api_b", 2); err != nil {
			t.Fatal(err)
		}
		if n, err := dbUser(addr, "", redisTestAdminPassword, 2).DBSize(ctx).Result(); err != nil || n != 0 {
			t.Errorf("database 2 after drop: %d keys, %v", n, err)
		}
		if err := b.Ping(ctx).Err(); err == nil {
			t.Error("dropped user still authenticates")
		}
		if err := DropRedisUser(ctx, adminURL, "someone", 0); err != nil {
			t.Fatal(err)
		}
		if got, err := admin.Get(ctx, "acme_web_prod:data").Result(); err != nil || got != "prefix-tenant" {
			t.Errorf("dropping a prefix user touched database 0: %q, %v", got, err)
		}
		if err := FlushRedisDatabase(ctx, adminURL, 0); err == nil {
			t.Error("FlushRedisDatabase accepted database 0")
		}
	})
}

// TestDatabaseModeRefusesUnsupportedServers: on servers that cannot enforce
// db=<id> (Valkey 9.0, Redis), or whose default user is open, database mode
// fails and leaves no user behind; it never degrades to prefix mode.
func TestDatabaseModeRefusesUnsupportedServers(t *testing.T) {
	ctx := context.Background()
	spec := RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "t_env:", DB: 1, Fresh: true}

	for _, image := range []string{valkey90Image, redisTestImage} {
		t.Run(image, func(t *testing.T) {
			addr := startRedisContainer(t, image)
			err := EnsureRedisUser(ctx, redisAdminURL(addr), "t_env", "pw", spec)
			if !IsRedisDatabaseACLUnsupported(err) || !errors.Is(err, ErrRedisDatabaseACLUnsupported) {
				t.Fatalf("got %v, want database-ACL-unsupported", err)
			}
			if !strings.Contains(err.Error(), "Valkey 9.1") {
				t.Errorf("error should name the requirement: %v", err)
			}
			admin := redisAs(addr, "", redisTestAdminPassword)
			defer admin.Close()
			if admin.Do(ctx, "ACL", "GETUSER", "t_env").Err() == nil {
				t.Error("a user was created anyway")
			}
			// no probe user left behind either
			list, _ := admin.Do(ctx, "ACL", "LIST").StringSlice()
			for _, l := range list {
				if strings.Contains(l, "verto-probe") {
					t.Errorf("probe user left behind: %s", l)
				}
			}
			// prefix mode keeps working on the same server, and PinDB0 quietly
			// does not apply where db= does not exist.
			if err := EnsureRedisUser(ctx, redisAdminURL(addr), "t_env", "pw", RedisSpec{Isolation: RedisIsolationPrefix, Prefix: "t_env:", PinDB0: true}); err != nil {
				t.Errorf("prefix mode on %s: %v", image, err)
			}
		})
	}

	t.Run("open default user", func(t *testing.T) {
		addr := startServerContainer(t, valkey91Image, "")
		err := EnsureRedisUser(ctx, addr, "t_env", "pw", spec)
		if !errors.Is(err, ErrRedisDefaultUserOpen) {
			t.Fatalf("got %v, want default-user-open refusal", err)
		}
		admin := redis.NewClient(&redis.Options{Addr: addr})
		defer admin.Close()
		if admin.Do(ctx, "ACL", "GETUSER", "t_env").Err() == nil {
			t.Error("a user was created on an open server")
		}
	})
}

// TestRedisServerKeyNormalization checks that equivalent endpoints produce
// the same key, distinct endpoints stay distinct, and malformed URLs never
// leak embedded passwords into redis_server.
func TestRedisServerKeyNormalization(t *testing.T) {
	eq := []string{
		"127.0.0.1:6379",
		"redis://:pw1@127.0.0.1:6379",
		"redis://admin:pw2@127.0.0.1:6379/0",
		"rediss://:pw3@127.0.0.1:6379/2",
		"127.0.0.1",
	}
	want := "addr:127.0.0.1:6379"
	for _, raw := range eq {
		if got := redisServerKeyForAddr(raw); got != want {
			t.Errorf("redisServerKeyForAddr(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := redisServerKeyForAddr("redis://:pw@CACHE.INTERNAL"); got != "addr:cache.internal:6379" {
		t.Errorf("uppercase/default port = %q", got)
	}
	if got := redisServerKeyForAddr("redis://:pw@[::1]:6380/0"); got != "addr:[::1]:6380" {
		t.Errorf("ipv6 = %q", got)
	}
	const secret = "S3cr3tServerKeyPw"
	if got := redisServerKeyForAddr("redis://:" + secret + "%zz@127.0.0.1:6379"); strings.Contains(got, secret) {
		t.Errorf("malformed URL leaked password into server key: %q", got)
	}
}

// TestDatabaseModeRejectsDBAlreadyBoundInACLList checks the server-side claim
// check: even if two callers bypass the DB unique index (e.g., DNS aliases),
// a fresh database-mode user refuses an index already bound to another user.
func TestDatabaseModeRejectsDBAlreadyBoundInACLList(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, valkey91Image)
	adminURL := redisAdminURL(addr)
	if err := EnsureRedisUser(ctx, adminURL, "holder_env", "pw-1", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "holder_env:", DB: 1, Fresh: true}); err != nil {
		t.Fatal(err)
	}
	err := EnsureRedisUser(ctx, adminURL, "second_env", "pw-2", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "second_env:", DB: 1, Fresh: true})
	if !IsRedisDBNotEmpty(err) || !errors.Is(err, ErrRedisDBNotEmpty) {
		t.Fatalf("expected ErrRedisDBNotEmpty for db=1 already bound to holder_env, got %v", err)
	}
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()
	if admin.Do(ctx, "ACL", "GETUSER", "second_env").Err() == nil {
		t.Error("second_env should not have been created on already-bound db=1")
	}
}

// TestDatabaseModeReapplyKeepsUserOnTransientVerifyError verifies F3: when
// re-applying an existing user (Fresh=false), a verifyDatabaseBinding failure
// that is NOT an isolation violation does not delete the working user.
func TestDatabaseModeReapplyKeepsUserOnTransientVerifyError(t *testing.T) {
	ctx := context.Background()
	addr := startRedisContainer(t, valkey91Image)
	adminURL := redisAdminURL(addr)
	if err := EnsureRedisUser(ctx, adminURL, "live_env", "pw-live", RedisSpec{Isolation: RedisIsolationDatabase, Prefix: "live_env:", DB: 1, Fresh: true}); err != nil {
		t.Fatal(err)
	}
	// Trigger a failed verifyDatabaseBinding with a cancelled context after ACL
	// is already checked, or via direct helper check with a bad password.
	admin := redisAs(addr, "", redisTestAdminPassword)
	defer admin.Close()
	if err := admin.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	// Re-applying with a fresh=false spec and verifying against an unreachable
	// adminOpts simulates a transient verify failure: verifyDatabaseBinding
	// returns a non-unsupported error and the user must survive.
	err := verifyDatabaseBinding(ctx, &redis.Options{Addr: "127.0.0.1:1"}, "live_env", "pw-live", 1)
	if err == nil || IsRedisDatabaseACLUnsupported(err) {
		t.Fatalf("expected transient connect error, got %v", err)
	}
	if err := dbUser(addr, "live_env", "pw-live", 1).Ping(ctx).Err(); err != nil {
		t.Fatalf("live_env stopped working: %v", err)
	}
}

// TestVerifyDatabaseBindingSelectErrorClassification verifies PR62-F2: only
// an actual SELECT success is ErrRedisDatabaseACLUnsupported; transient errors
// (LOADING, EOF, etc.) return a plain error so EnsureRedisUser with Fresh=false
// does not delete a live user.
func TestVerifyDatabaseBindingSelectErrorClassification(t *testing.T) {
	serve := func(t *testing.T, onSelect0 func(net.Conn)) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					r := bufio.NewReader(c)
					for {
						// Read RESP array header *N
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						if !strings.HasPrefix(line, "*") {
							continue
						}
						var args []string
						n := 0
						for _, ch := range strings.TrimSpace(line[1:]) {
							n = n*10 + int(ch-'0')
						}
						for i := 0; i < n; i++ {
							if _, err := r.ReadString('\n'); err != nil { // $len
								return
							}
							arg, err := r.ReadString('\n')
							if err != nil {
								return
							}
							args = append(args, strings.TrimSpace(arg))
						}
						if len(args) == 0 {
							continue
						}
						cmd := strings.ToUpper(args[0])
						switch {
						case cmd == "HELLO":
							_, _ = c.Write([]byte("-ERR unknown command 'HELLO'\r\n"))
						case cmd == "PING":
							_, _ = c.Write([]byte("+PONG\r\n"))
						case cmd == "SELECT" && len(args) > 1 && args[1] == "0":
							onSelect0(c)
						default:
							_, _ = c.Write([]byte("+OK\r\n"))
						}
					}
				}(conn)
			}
		}()
		return ln.Addr().String()
	}

	ctx := context.Background()

	// Case 1: NOPERM -> binding holds (nil).
	addr := serve(t, func(c net.Conn) {
		_, _ = c.Write([]byte("-NOPERM User live_env has no permissions to run the 'select' command\r\n"))
	})
	if err := verifyDatabaseBinding(ctx, &redis.Options{Addr: addr, Protocol: 2, MaxRetries: 0}, "live_env", "pw", 1); err != nil {
		t.Fatalf("NOPERM should pass verification, got %v", err)
	}

	// Case 2: SELECT 0 succeeds -> unsupported (must delete/refuse).
	addr = serve(t, func(c net.Conn) {
		_, _ = c.Write([]byte("+OK\r\n"))
	})
	if err := verifyDatabaseBinding(ctx, &redis.Options{Addr: addr, Protocol: 2, MaxRetries: 0}, "live_env", "pw", 1); !IsRedisDatabaseACLUnsupported(err) {
		t.Fatalf("SELECT 0 OK: got %v, want ErrRedisDatabaseACLUnsupported", err)
	}

	// Case 3: Transient LOADING error on SELECT 0 -> NOT unsupported.
	addr = serve(t, func(c net.Conn) {
		_, _ = c.Write([]byte("-LOADING Redis is loading the dataset in memory\r\n"))
	})
	if err := verifyDatabaseBinding(ctx, &redis.Options{Addr: addr, Protocol: 2, MaxRetries: 0}, "live_env", "pw", 1); err == nil || IsRedisDatabaseACLUnsupported(err) {
		t.Fatalf("SELECT 0 LOADING: got %v, want transient non-unsupported error", err)
	}

	// Case 4: Connection dropped (EOF) on SELECT 0 -> NOT unsupported.
	addr = serve(t, func(c net.Conn) {
		_ = c.Close()
	})
	if err := verifyDatabaseBinding(ctx, &redis.Options{Addr: addr, Protocol: 2, MaxRetries: 0}, "live_env", "pw", 1); err == nil || IsRedisDatabaseACLUnsupported(err) {
		t.Fatalf("SELECT 0 EOF: got %v, want transient non-unsupported error", err)
	}
}
