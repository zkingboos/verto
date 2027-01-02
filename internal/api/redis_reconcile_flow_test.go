package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// TestRedisACLReconcileHardensExistingUsers is the upgrade path for Redis
// users provisioned before the admin/destructive commands were removed: the
// users are recorded in managed_resources with +@all on the server, and one
// reconcile pass (run at central startup) rewrites them in place, through both
// the central admin Redis and an external service provider.
func TestRedisACLReconcileHardensExistingUsers(t *testing.T) {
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

	redisC, err := testcontainers.Run(ctx, "redis:7-alpine",
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithCmd("redis-server", "--requirepass", "admin-secret"),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatalf("start redis: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(redisC) })
	host, _ := redisC.Host(ctx)
	port, _ := redisC.MappedPort(ctx, "6379/tcp")
	addr := host + ":" + port.Port()
	adminURL := "redis://:admin-secret@" + addr

	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "acme", Cluster: "c1", BaseDomain: "*.acme.test"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "api", Repo: "acme/api", RecipePath: "deploy.yaml", Image: "img",
	})
	if err != nil {
		t.Fatal(err)
	}
	admin := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret"})
	defer admin.Close()

	// Two environments with a user exactly as the old provisioner made it.
	provider, err := q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "shared-redis", Kind: services.KindRedis, Scope: services.ScopeExternal,
		TargetMode: services.TargetAll, TargetClusters: []string{},
		Endpoint: addr, Column9: []byte(`{"admin_url":"` + adminURL + `"}`), Column10: []byte(`{}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	seed := func(envName, secret string, viaProvider bool) string {
		t.Helper()
		env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
			AppID: app.ID, Name: envName, Namespace: "acme-" + envName, Mode: "auto",
		})
		if err != nil {
			t.Fatal(err)
		}
		name := "acme_api_" + envName
		if err := admin.Do(ctx, "ACL", "SETUSER", name, "on", ">"+secret, "~"+name+":*", "+@all").Err(); err != nil {
			t.Fatal(err)
		}
		p := store.CreateManagedResourceParams{EnvironmentID: env.ID, Kind: "redis", Name: name, Secret: secret, Ref: name + ":*"}
		if viaProvider {
			p.ProviderID, p.ProviderScope, p.ProviderName = provider.ID, services.ScopeExternal, provider.Name
		}
		if _, err := q.CreateManagedResource(ctx, p); err != nil {
			t.Fatal(err)
		}
		return name
	}
	legacy := seed("legacy", "pw-legacy", false)
	external := seed("external", "pw-external", true)

	for name, secret := range map[string]string{legacy: "pw-legacy", external: "pw-external"} {
		c := redis.NewClient(&redis.Options{Addr: addr, Username: name, Password: secret})
		if err := c.Do(ctx, "FLUSHALL", "ASYNC").Err(); err != nil {
			t.Fatalf("precondition: %s should start with +@all, got %v", name, err)
		}
		c.Close()
	}

	prov := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL})
	n, err := prov.ReconcileRedisACLs(ctx)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n != 2 {
		t.Fatalf("re-applied %d users, want 2", n)
	}

	for name, secret := range map[string]string{legacy: "pw-legacy", external: "pw-external"} {
		c := redis.NewClient(&redis.Options{Addr: addr, Username: name, Password: secret})
		for _, args := range [][]any{{"FLUSHALL"}, {"FLUSHDB"}, {"CONFIG", "GET", "*"}, {"ACL", "SETUSER", name, "~*"}} {
			if err := c.Do(ctx, args...).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
				t.Errorf("%s %v after reconcile: want NOPERM, got %v", name, args, err)
			}
		}
		// Credentials are untouched and the user still works in its prefix.
		if err := c.Set(ctx, name+":k", "v", 0).Err(); err != nil {
			t.Errorf("%s set within prefix after reconcile: %v", name, err)
		}
		if err := c.Set(ctx, "other:k", "v", 0).Err(); err == nil {
			t.Errorf("%s wrote outside its prefix", name)
		}
		c.Close()
	}

	// Idempotent: a second pass changes nothing and still succeeds.
	if n, err := prov.ReconcileRedisACLs(ctx); err != nil || n != 2 {
		t.Fatalf("second reconcile = %d, %v", n, err)
	}

	// A server whose default user has no password is refused, and the users on
	// it are left exactly as they are (not re-applied, not wiped).
	openAddr := startTestOpenRedis(t)
	openProv, err := q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "open-redis", Kind: services.KindRedis, Scope: services.ScopeExternal,
		TargetMode: services.TargetOnly, TargetClusters: []string{"elsewhere"},
		Endpoint: openAddr, Column9: []byte(`{"admin_url":"` + openAddr + `"}`), Column10: []byte(`{}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	openEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "open", Namespace: "acme-open", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	openAdmin := redis.NewClient(&redis.Options{Addr: openAddr})
	defer openAdmin.Close()
	if err := openAdmin.Do(ctx, "ACL", "SETUSER", "acme_api_open", "on", ">pw-open", "~acme_api_open:*", "+@all").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
		EnvironmentID: openEnv.ID, Kind: "redis", Name: "acme_api_open", Secret: "pw-open", Ref: openAddr,
		ProviderID: openProv.ID, ProviderScope: services.ScopeExternal, ProviderName: openProv.Name,
	}); err != nil {
		t.Fatal(err)
	}
	n, err = prov.ReconcileRedisACLs(ctx)
	if n != 2 || err == nil || !provision.IsRedisDefaultUserOpen(err) || !strings.Contains(err.Error(), "acme/api/open") {
		t.Fatalf("reconcile with an open server: n=%d err=%v, want 2 re-applied and the refusal naming the environment", n, err)
	}
	openUser := redis.NewClient(&redis.Options{Addr: openAddr, Username: "acme_api_open", Password: "pw-open"})
	defer openUser.Close()
	if err := openUser.Set(ctx, "acme_api_open:k", "v", 0).Err(); err != nil {
		t.Errorf("the user on the open server stopped working: %v", err)
	}
	if err := openUser.Do(ctx, "CONFIG", "GET", "maxmemory").Err(); err != nil {
		t.Errorf("the open server's user was modified (CONFIG should still work for the untouched +@all user): %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE service_providers SET enabled = false WHERE id = $1`, openProv.ID); err != nil {
		t.Fatal(err)
	}

	// A resource whose provider was disabled is reported, not silently skipped
	// and not re-applied against some other server.
	if _, err := pool.Exec(ctx, `UPDATE service_providers SET enabled = false WHERE id = $1`, provider.ID); err != nil {
		t.Fatal(err)
	}
	n, err = prov.ReconcileRedisACLs(ctx)
	if err == nil || !strings.Contains(err.Error(), "disabled or removed") || n != 1 {
		t.Fatalf("with provider disabled: n=%d err=%v, want 1 applied and a disabled-provider error", n, err)
	}
}
