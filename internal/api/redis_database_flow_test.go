package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// TestRedisDatabaseIsolationLifecycle runs the opt-in "one logical database per
// environment" mode against a real Valkey 9.1 with the real store: new
// environments get unique indexes, existing ones stay in prefix mode until
// switched (with the data consequences spelled out), the database limit and
// unsupported servers are refused without falling back, and teardown frees an
// index clean.
func TestRedisDatabaseIsolationLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	// 4 databases: index 0 stays with prefix mode, 1..3 are assignable.
	addr := startTestRedisServer(t, "valkey/valkey:9.1-alpine", "valkey-server", "--databases", "4")
	adminURL := "redis://:admin-secret@" + addr
	admin := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret"})
	defer admin.Close()

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "c1", BaseDomain: "*.acme.test"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: "api", Repo: "acme/api", RecipePath: "deploy.yaml", Image: "img"})
	if err != nil {
		t.Fatal(err)
	}
	newEnv := func(name string) pgtype.UUID {
		t.Helper()
		env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: name, Namespace: "acme-" + name, Mode: "auto"})
		if err != nil {
			t.Fatal(err)
		}
		return env.ID
	}
	redisOf := func(id pgtype.UUID) store.ManagedResource {
		t.Helper()
		rs, err := q.ListManagedResourcesForEnvironment(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if r.Kind == "redis" {
				return r
			}
		}
		t.Fatal("no redis resource")
		return store.ManagedResource{}
	}
	asUser := func(r store.ManagedResource, db int) *redis.Client {
		c := redis.NewClient(&redis.Options{Addr: addr, Username: r.Name, Password: r.Secret, DB: db})
		t.Cleanup(func() { c.Close() })
		return c
	}
	dbOf := func(r store.ManagedResource) int {
		if r.RedisDb == nil {
			return -1
		}
		return int(*r.RedisDb)
	}

	// --- an environment that predates the opt-in stays in prefix mode ---
	prefixMgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL})
	legacyEnv := newEnv("legacy")
	if _, err := prefixMgr.EnsureForCluster(ctx, legacyEnv, "c1", "acme", "api", "legacy"); err != nil {
		t.Fatal(err)
	}
	legacy := redisOf(legacyEnv)
	wantServer := "addr:" + addr
	if legacy.RedisIsolation != "prefix" || legacy.RedisDb != nil || legacy.RedisServer != wantServer {
		t.Fatalf("default mode = %q db=%v server=%q, want prefix/none/%q", legacy.RedisIsolation, legacy.RedisDb, legacy.RedisServer, wantServer)
	}
	if err := asUser(legacy, 0).Set(ctx, legacy.Name+":cart", "3 items", 0).Err(); err != nil {
		t.Fatal(err)
	}
	// Precondition for fix (5): before any database-mode env exists, the
	// prefix user can still SELECT 1.
	legacyOpenConn := asUser(legacy, 1)
	if err := legacyOpenConn.Ping(ctx).Err(); err != nil {
		t.Fatalf("precondition: unpinned prefix user should reach db 1 before DB mode starts: %v", err)
	}

	// --- opt in: new environments get their own database, no prefix ---
	mgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL, RedisIsolation: "database"})
	envA, envB := newEnv("a"), newEnv("b")
	for _, id := range []pgtype.UUID{envA, envB} {
		name := map[bool]string{true: "a", false: "b"}[id == envA]
		if _, err := mgr.EnsureForCluster(ctx, id, "c1", "acme", "api", name); err != nil {
			t.Fatalf("provision %s: %v", name, err)
		}
	}
	// Fix (5): the existing prefix user was pinned to db 0 IMMEDIATELY when
	// envA was allocated (no reconcile needed). Even its open connection in db
	// 1 is now refused.
	if err := legacyOpenConn.Set(ctx, legacy.Name+":pollute", "bad", 0).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
		t.Errorf("prefix user open conn in db 1 wrote after first DB env allocated: %v", err)
	}
	if err := asUser(legacy, 0).Do(ctx, "SELECT", 1).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
		t.Errorf("prefix user SELECT 1 succeeded before reconcile: %v", err)
	}
	a, b := redisOf(envA), redisOf(envB)
	if a.RedisIsolation != "database" || dbOf(a) != 1 || dbOf(b) != 2 {
		t.Fatalf("indexes: a=%s/%d b=%s/%d, want database 1 and 2", a.RedisIsolation, dbOf(a), b.RedisIsolation, dbOf(b))
	}
	if a.RedisServer != wantServer {
		t.Errorf("redis_server = %q, want %q", a.RedisServer, wantServer)
	}
	if u := mgr.ValuesFor([]store.ManagedResource{a}).RedisURL; !strings.HasSuffix(u, "/1") {
		t.Errorf("REDIS_URL %q must select the environment's database", u)
	}
	if u := mgr.ValuesFor([]store.ManagedResource{legacy}).RedisURL; !strings.HasSuffix(u, "/0") {
		t.Errorf("prefix environment REDIS_URL %q changed", u)
	}
	ca, cb := asUser(a, 1), asUser(b, 2)
	if err := ca.Set(ctx, "session", "a", 0).Err(); err != nil {
		t.Fatalf("unprefixed write in own database: %v", err)
	}
	if err := cb.Set(ctx, "session", "b", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if got, _ := ca.Get(ctx, "session").Result(); got != "a" {
		t.Errorf("a reads %q, want its own value", got)
	}
	for _, args := range [][]any{{"SELECT", 2}, {"SELECT", 0}, {"FLUSHALL"}, {"SWAPDB", 1, 2}, {"MOVE", "session", 2}, {"COPY", "session", "s", "DB", 2}} {
		if err := ca.Do(ctx, args...).Err(); err == nil || !strings.Contains(err.Error(), "No permissions") && !strings.Contains(err.Error(), "NOPERM") {
			t.Errorf("a %v: want permission error, got %v", args, err)
		}
	}

	// --- existing environments stay in prefix mode; they are pinned to db 0 ---
	if n, err := mgr.ReconcileRedisACLs(ctx); err != nil || n != 3 {
		t.Fatalf("reconcile = %d, %v", n, err)
	}
	if again := redisOf(legacyEnv); again.RedisIsolation != "prefix" || again.RedisDb != nil {
		t.Errorf("reconcile changed an existing environment's mode: %s/%v", again.RedisIsolation, again.RedisDb)
	}
	cl := asUser(legacy, 0)
	if got, err := cl.Get(ctx, legacy.Name+":cart").Result(); err != nil || got != "3 items" {
		t.Errorf("prefix environment lost access to its data: %q %v", got, err)
	}
	if err := cl.Do(ctx, "SELECT", 1).Err(); err == nil {
		t.Error("prefix environment can SELECT a database-mode index")
	}
	// reconcile restores a widened database user
	if err := admin.Do(ctx, "ACL", "SETUSER", a.Name, "alldbs").Err(); err != nil {
		t.Fatal(err)
	}
	if err := ca.Do(ctx, "SELECT", 2).Err(); err != nil {
		t.Fatalf("precondition: widened user should reach db 2: %v", err)
	}
	if _, err := mgr.ReconcileRedisACLs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ca.Do(ctx, "SELECT", 2).Err(); err == nil {
		t.Error("reconcile did not restore the db=1 binding")
	}

	// --- switching an existing environment: explicit, and data is not moved ---
	if !strings.Contains(provision.RedisSwitchWarning, "does not move any data") {
		t.Fatal("switch warning must state that no data moves")
	}
	switched, err := mgr.SwitchRedisIsolation(ctx, legacy, "c1", "acme", "api", "legacy", "database")
	if err != nil {
		t.Fatalf("switch to database: %v", err)
	}
	if switched.RedisIsolation != "database" || dbOf(switched) != 3 {
		t.Fatalf("switched = %s/%d, want database/3", switched.RedisIsolation, dbOf(switched))
	}
	if u := mgr.ValuesFor([]store.ManagedResource{switched}).RedisURL; !strings.HasSuffix(u, "/3") {
		t.Errorf("REDIS_URL after switch = %q", u)
	}
	cs := asUser(switched, 3)
	if n, _ := cs.DBSize(ctx).Result(); n != 0 {
		t.Errorf("new database holds %d keys; nothing is migrated", n)
	}
	if err := cl.Get(ctx, legacy.Name+":cart").Err(); err == nil {
		t.Error("switched environment still reads its old prefixed keys in database 0")
	}
	if got, err := admin.Get(ctx, legacy.Name+":cart").Result(); err != nil || got != "3 items" {
		t.Errorf("old keys must stay in database 0 untouched: %q %v", got, err)
	}
	if err := cs.Set(ctx, "fresh", "1", 0).Err(); err != nil {
		t.Fatal(err)
	}

	// --- the database limit is enforced, and nothing is left behind ---
	envFull := newEnv("full")
	_, err = mgr.EnsureForCluster(ctx, envFull, "c1", "acme", "api", "full")
	if err == nil || !strings.Contains(err.Error(), "no free logical database") {
		t.Fatalf("fourth database-mode env on a 4-database server: %v", err)
	}
	if rs, _ := q.ListManagedResourcesForEnvironment(ctx, envFull); len(rs) != 0 {
		t.Errorf("a failed allocation left %d managed resource row(s)", len(rs))
	}
	if list, _ := admin.Do(ctx, "ACL", "LIST").StringSlice(); strings.Contains(strings.Join(list, "\n"), "acme_api_full") {
		t.Error("a failed allocation left a Redis user behind")
	}

	// --- switching back deletes the database's keys and frees the index ---
	back, err := mgr.SwitchRedisIsolation(ctx, switched, "c1", "acme", "api", "legacy", "prefix")
	if err != nil {
		t.Fatalf("switch back: %v", err)
	}
	if back.RedisIsolation != "prefix" || back.RedisDb != nil || back.RedisServer != wantServer {
		t.Fatalf("after switch back: %s/%v/%q, want prefix/nil/%q", back.RedisIsolation, back.RedisDb, back.RedisServer, wantServer)
	}
	if n, err := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret", DB: 3}).DBSize(ctx).Result(); err != nil || n != 0 {
		t.Errorf("database 3 after switching back holds %d keys, %v", n, err)
	}
	if got, err := asUser(back, 0).Get(ctx, back.Name+":cart").Result(); err != nil || got != "3 items" {
		t.Errorf("prefixed keys are reachable again after switching back: %q %v", got, err)
	}

	// --- teardown flushes the database; the freed index is handed out clean ---
	if err := mgr.Teardown(ctx, []store.ManagedResource{a}); err != nil {
		t.Fatal(err)
	}
	if n, _ := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret", DB: 1}).DBSize(ctx).Result(); n != 0 {
		t.Errorf("database 1 after teardown holds %d keys", n)
	}
	if err := ca.Ping(ctx).Err(); err == nil {
		t.Error("torn-down user still authenticates")
	}
	if err := q.DeleteManagedResource(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureForCluster(ctx, envFull, "c1", "acme", "api", "full"); err != nil {
		t.Fatalf("after teardown a database is free again: %v", err)
	}
	if got := redisOf(envFull); dbOf(got) != 1 {
		t.Errorf("reused index = %d, want 1", dbOf(got))
	}

	// --- a dirty index is skipped, never handed to a new environment ---
	fullRes := redisOf(envFull)
	if err := mgr.Teardown(ctx, []store.ManagedResource{fullRes}); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteManagedResource(ctx, fullRes.ID); err != nil {
		t.Fatal(err)
	}
	orphan := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret", DB: 1})
	if err := orphan.Set(ctx, "leftover", "from-someone-else", 0).Err(); err != nil {
		t.Fatal(err)
	}
	envDirty := newEnv("dirty")
	if _, err := mgr.EnsureForCluster(ctx, envDirty, "c1", "acme", "api", "dirty"); err == nil {
		// 1 is dirty, 2 is b, 3 is free after switch-back: must pick 3
		if got := dbOf(redisOf(envDirty)); got != 3 {
			t.Errorf("dirty index handed out: got %d, want 3", got)
		}
	} else {
		t.Fatalf("provision with a dirty index: %v", err)
	}
	if got, _ := orphan.Get(ctx, "leftover").Result(); got != "from-someone-else" {
		t.Errorf("the orphaned keys were touched: %q", got)
	}

	// --- the same switch through the UI route ---
	dirtyRes := redisOf(envDirty)
	if err := mgr.Teardown(ctx, []store.ManagedResource{dirtyRes}); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteManagedResource(ctx, dirtyRes.ID); err != nil {
		t.Fatal(err)
	}
	if err := orphan.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Addr: ":0", DatabaseURL: connStr, Cluster: "c1", DryRun: true, RedisAdminURL: adminURL}
	ts := httptest.NewServer(NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: t.TempDir()}).Routes())
	t.Cleanup(ts.Close)
	envPath := "/workspaces/acme/apps/api/environments/legacy"
	post := func(form url.Values) (int, string) {
		t.Helper()
		resp, err := http.Post(ts.URL+envPath+"/redis-isolation", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, readAll(t, resp)
	}
	if code, body := post(url.Values{"mode": {"database"}}); code != http.StatusBadRequest || !strings.Contains(body, "does not move any data") {
		t.Errorf("switch without confirmation = %d %q, want 400 spelling out the data consequences", code, body)
	}
	if got := redisOf(legacyEnv); got.RedisIsolation != "prefix" {
		t.Fatalf("an unconfirmed switch changed the mode to %s", got.RedisIsolation)
	}
	if code, body := post(url.Values{"mode": {"tenant"}, "confirm": {"1"}}); code != http.StatusBadRequest {
		t.Errorf("bogus mode = %d %q", code, body)
	}
	if code, body := post(url.Values{"mode": {"database"}, "confirm": {"1"}}); code != http.StatusOK {
		t.Fatalf("confirmed switch = %d %q", code, body)
	}
	if got := redisOf(legacyEnv); got.RedisIsolation != "database" || dbOf(got) != 1 {
		t.Fatalf("after UI switch: %s/%d, want database/1", got.RedisIsolation, dbOf(got))
	}
	page := requirePage(t, getPage(t, ts.URL+envPath), "EnvironmentPage")
	if res := propJSON(t, page, "resources"); !strings.Contains(res, `"Isolation":"database"`) || !strings.Contains(res, `"Database":1`) ||
		!strings.Contains(res, "FLUSHDB") {
		t.Errorf("environment page does not show the mode and the way back: %s", res)
	}
	if code, body := post(url.Values{"mode": {"prefix"}, "confirm": {"1"}}); code != http.StatusOK {
		t.Fatalf("confirmed switch back = %d %q", code, body)
	}
	if got := redisOf(legacyEnv); got.RedisIsolation != "prefix" || got.RedisDb != nil {
		t.Errorf("after switching back: %s/%v", got.RedisIsolation, got.RedisDb)
	}
}

// TestRedisDatabaseIsolationSharedPhysicalServer verifies fix (4): registering
// the same Valkey server both as VERTO_REDIS_ADMIN_URL and as an external
// provider (even via a different URL form or alias like localhost vs 127.0.0.1)
// never assigns the same logical database to two tenants.
func TestRedisDatabaseIsolationSharedPhysicalServer(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, _ := pg.ConnectionString(ctx, "sslmode=disable")
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	addr := startTestRedisServer(t, "valkey/valkey:9.1-alpine", "valkey-server", "--databases", "8")
	adminURL := "redis://:admin-secret@" + addr
	// Register the exact same Valkey under two different provider registrations
	// plus the central VERTO_REDIS_ADMIN_URL.
	wsCentral, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-central", Cluster: "c-central", BaseDomain: "*.c.test"})
	wsExt, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-ext", Cluster: "c-ext", BaseDomain: "*.e.test"})
	wsAlias, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-alias", Cluster: "c-alias", BaseDomain: "*.a.test"})
	appCentral, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: wsCentral.ID, Name: "api", Repo: "a/1", RecipePath: "d.yaml", Image: "img"})
	appExt, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: wsExt.ID, Name: "api", Repo: "a/2", RecipePath: "d.yaml", Image: "img"})
	appAlias, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: wsAlias.ID, Name: "api", Repo: "a/3", RecipePath: "d.yaml", Image: "img"})
	envCentral, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: appCentral.ID, Name: "prod", Namespace: "ns-c", Mode: "auto"})
	envExt, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: appExt.ID, Name: "prod", Namespace: "ns-e", Mode: "auto"})
	envAlias, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: appAlias.ID, Name: "prod", Namespace: "ns-a", Mode: "auto"})

	_, err = q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "ext-same-addr", Kind: services.KindRedis, Scope: services.ScopeExternal,
		TargetMode: services.TargetOnly, TargetClusters: []string{"c-ext"},
		Endpoint: addr, Column9: []byte(`{"admin_url":"` + adminURL + `/0"}`),
		Column10: []byte(`{"redis_isolation":"database"}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	aliasAddr := strings.Replace(addr, "localhost", "127.0.0.1", 1)
	if aliasAddr == addr {
		aliasAddr = strings.Replace(addr, "127.0.0.1", "localhost", 1)
	}
	_, err = q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "ext-alias", Kind: services.KindRedis, Scope: services.ScopeExternal,
		TargetMode: services.TargetOnly, TargetClusters: []string{"c-alias"},
		Endpoint: aliasAddr, Column9: []byte(`{"admin_url":"redis://:admin-secret@` + aliasAddr + `"}`),
		Column10: []byte(`{"redis_isolation":"database"}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	mgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL, RedisIsolation: "database"})
	r1, err := mgr.EnsureForCluster(ctx, envCentral.ID, "c-central", "ws-central", "api", "prod")
	if err != nil {
		t.Fatalf("central: %v", err)
	}
	r2, err := mgr.EnsureForCluster(ctx, envExt.ID, "c-ext", "ws-ext", "api", "prod")
	if err != nil {
		t.Fatalf("ext-same-addr: %v", err)
	}
	r3, err := mgr.EnsureForCluster(ctx, envAlias.ID, "c-alias", "ws-alias", "api", "prod")
	if err != nil {
		t.Fatalf("ext-alias: %v", err)
	}
	d1, d2, d3 := int(*r1[0].RedisDb), int(*r2[0].RedisDb), int(*r3[0].RedisDb)
	if d1 == d2 || d1 == d3 || d2 == d3 {
		t.Fatalf("shared Valkey assigned duplicate databases: central=%d ext=%d alias=%d", d1, d2, d3)
	}
	if r1[0].RedisServer != r2[0].RedisServer {
		t.Errorf("central and ext-same-addr got different server keys: %q vs %q", r1[0].RedisServer, r2[0].RedisServer)
	}
	// Tenants cannot see each other's unprefixed keys.
	c1 := redis.NewClient(&redis.Options{Addr: addr, Username: r1[0].Name, Password: r1[0].Secret, DB: d1})
	c2 := redis.NewClient(&redis.Options{Addr: addr, Username: r2[0].Name, Password: r2[0].Secret, DB: d2})
	c3 := redis.NewClient(&redis.Options{Addr: addr, Username: r3[0].Name, Password: r3[0].Secret, DB: d3})
	defer c1.Close()
	defer c2.Close()
	defer c3.Close()
	if err := c1.Set(ctx, "victim-secret", "A-DATA", 0).Err(); err != nil {
		t.Fatal(err)
	}
	for label, c := range map[string]*redis.Client{"ext": c2, "alias": c3} {
		if err := c.Get(ctx, "victim-secret").Err(); err != redis.Nil {
			t.Errorf("%s read central's key: %v", label, err)
		}
	}
}

// TestRedisDatabaseIsolationRefusesUnsupportedServer: opting in on a server
// that cannot enforce db=<id> fails the environment's Redis provisioning. It
// never creates a prefix-only (or any) user as a fallback, and never records
// a resource.
func TestRedisDatabaseIsolationRefusesUnsupportedServer(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, _ := pg.ConnectionString(ctx, "sslmode=disable")
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	ws, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "c1", BaseDomain: "*.acme.test"})
	app, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: "api", Repo: "acme/api", RecipePath: "deploy.yaml", Image: "img"})

	for _, tc := range []struct{ image, bin string }{
		{"valkey/valkey:9.0-alpine", "valkey-server"},
		{"redis:7-alpine", "redis-server"},
	} {
		t.Run(tc.image, func(t *testing.T) {
			addr := startTestRedisServer(t, tc.image, tc.bin)
			mgr := provision.NewManager(q, provision.Config{RedisAdminURL: "redis://:admin-secret@" + addr, RedisIsolation: "database"})
			env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: strings.NewReplacer(":", "", "/", "", ".", "").Replace(tc.bin), Namespace: "ns-" + tc.bin, Mode: "auto"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.EnsureForCluster(ctx, env.ID, "c1", "acme", "api", env.Name)
			if err == nil || !provision.IsRedisDatabaseACLUnsupported(err) {
				t.Fatalf("got %v, want a database-ACL-unsupported refusal", err)
			}
			if rs, _ := q.ListManagedResourcesForEnvironment(ctx, env.ID); len(rs) != 0 {
				t.Errorf("refusal recorded %d resource row(s)", len(rs))
			}
			admin := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret"})
			defer admin.Close()
			list, _ := admin.Do(ctx, "ACL", "LIST").StringSlice()
			if strings.Contains(strings.Join(list, "\n"), "acme_api_") {
				t.Errorf("a user was created on an unsupported server: %v", list)
			}
		})
	}
}

// TestRedisDatabasePendingRowDoesNotBypassPinning verifies PR62-F1: a pending
// database-mode row (redis_db IS NULL) left by a concurrent or interrupted
// creation must NOT cause pinPrefixUsersIfFirstDB to skip pinning existing
// prefix-mode users on the server.
func TestRedisDatabasePendingRowDoesNotBypassPinning(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"), postgres.WithUsername("verto"), postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, _ := pg.ConnectionString(ctx, "sslmode=disable")
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	addr := startTestRedisServer(t, "valkey/valkey:9.1-alpine", "valkey-server")
	adminURL := "redis://:admin-secret@" + addr
	admin := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret"})
	defer admin.Close()

	ws, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "c1", BaseDomain: "*.acme.test"})
	app, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: "api", Repo: "acme/api", RecipePath: "deploy.yaml", Image: "img"})

	// Existing unpinned prefix-mode env.
	prefEnv, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "pref", Namespace: "ns-pref", Mode: "auto"})
	prefMgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL, RedisIsolation: "prefix"})
	prefRes, err := prefMgr.EnsureForCluster(ctx, prefEnv.ID, "c1", "acme", "api", "pref")
	if err != nil {
		t.Fatal(err)
	}
	// Precondition: unpinned prefix user can SELECT 1.
	prefClient := redis.NewClient(&redis.Options{Addr: addr, Username: prefRes[0].Name, Password: prefRes[0].Secret})
	defer prefClient.Close()
	if err := prefClient.Do(ctx, "SELECT", 1).Err(); err != nil {
		t.Fatalf("precondition: unpinned prefix user should SELECT 1: %v", err)
	}

	// Simulate a pending row from a concurrent or crashed first-DB creation.
	pendingEnv, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "pending", Namespace: "ns-pending", Mode: "auto"})
	pendingRes, err := q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
		EnvironmentID: pendingEnv.ID, Kind: "redis", Name: "acme_api_pending", Secret: "pw-pending", Ref: addr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		"UPDATE managed_resources SET redis_isolation = 'database', redis_db = NULL, redis_server = $2 WHERE id = $1",
		pendingRes.ID, prefRes[0].RedisServer,
	); err != nil {
		t.Fatal(err)
	}

	// Provisioning db1 must NOT skip pinning because pending has redis_db IS NULL.
	db1Env, _ := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "db1", Namespace: "ns-db1", Mode: "auto"})
	dbMgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL, RedisIsolation: "database"})
	if _, err := dbMgr.EnsureForCluster(ctx, db1Env.ID, "c1", "acme", "api", "db1"); err != nil {
		t.Fatalf("EnsureForCluster(db1): %v", err)
	}
	if err := prefClient.Do(ctx, "SELECT", 1).Err(); err == nil {
		t.Fatal("prefix user can still SELECT 1 after db1 was allocated with a pending row present")
	}
}
