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
	"github.com/zkingboos/verto/internal/agentrpc"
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

	// Colliding names created via Ensure get distinct ACL users so neither
	// locks the other out, and workspace/app/env sanitizing to "default" does
	// not touch the server's built-in default account.
	envDash, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "feature-x", Namespace: "acme-fx-1", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	envUnder, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "feature_x", Namespace: "acme-fx-2", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := prov.Ensure(ctx, envDash.ID, "acme", "api", "feature-x")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := prov.Ensure(ctx, envUnder.ID, "acme", "api", "feature_x")
	if err != nil {
		t.Fatal(err)
	}
	if r1[0].Name == r2[0].Name {
		t.Fatalf("colliding envs got the same redis user name %q", r1[0].Name)
	}
	for _, r := range []store.ManagedResource{r1[0], r2[0]} {
		c := redis.NewClient(&redis.Options{Addr: addr, Username: r.Name, Password: r.Secret})
		if err := c.Set(ctx, r.Name+":ok", "1", 0).Err(); err != nil {
			t.Errorf("redis user %s stopped working after second env provisioned: %v", r.Name, err)
		}
		c.Close()
	}

	defWS, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "default", Cluster: "c1", BaseDomain: "*.def.test"})
	if err != nil {
		t.Fatal(err)
	}
	defApp, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: defWS.ID, Name: "-", Repo: "def/a", RecipePath: "d.yaml", Image: "img"})
	if err != nil {
		t.Fatal(err)
	}
	defEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: defApp.ID, Name: "-", Namespace: "def-env", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defRes, err := prov.Ensure(ctx, defEnv.ID, "default", "-", "-")
	if err != nil {
		t.Fatal(err)
	}
	if defRes[0].Name == "default" {
		t.Fatalf("env sanitizing to default reused reserved user name")
	}
	if err := admin.Ping(ctx).Err(); err != nil {
		t.Fatalf("operator default account broken after default/-/- ensure: %v", err)
	}

	// Existing rows sharing one ACL user name on the same server are refused
	// by ReconcileRedisACLs rather than resetting and locking one out.
	col1Env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "col-one", Namespace: "acme-col-1", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	col2Env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "col-two", Namespace: "acme-col-2", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Do(ctx, "ACL", "SETUSER", "shared_col_user", "on", ">pw-col-1", "~shared_col_user:*", "+@all").Err(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env    store.Environment
		secret string
	}{{col1Env, "pw-col-1"}, {col2Env, "pw-col-2"}} {
		if _, err := q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: tc.env.ID, Kind: "redis", Name: "shared_col_user", Secret: tc.secret, Ref: "shared_col_user:*",
		}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = prov.ReconcileRedisACLs(ctx)
	if err == nil || !strings.Contains(err.Error(), "shared by") {
		t.Fatalf("reconcile with colliding legacy rows: err=%v, want shared-name refusal", err)
	}
	// Original password still works because neither row was re-applied.
	colClient := redis.NewClient(&redis.Options{Addr: addr, Username: "shared_col_user", Password: "pw-col-1"})
	defer colClient.Close()
	if err := colClient.Ping(ctx).Err(); err != nil {
		t.Errorf("colliding legacy user password was overwritten: %v", err)
	}

	// Malformed admin URL on an external provider never leaks its password
	// into the error logged by RunRedisACLReconciler.
	const leakedPW = "S3cr3tReconcilePw"
	badProv, err := q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "bad-url-redis", Kind: services.KindRedis, Scope: services.ScopeExternal,
		TargetMode: services.TargetOnly, TargetClusters: []string{"nowhere"},
		Endpoint: "127.0.0.1:1", Column9: []byte(`{"admin_url":"redis://:` + leakedPW + `%zz@127.0.0.1:1"}`), Column10: []byte(`{}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	badEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: "badurl", Namespace: "acme-badurl", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
		EnvironmentID: badEnv.ID, Kind: "redis", Name: "acme_api_badurl", Secret: "pw-bad", Ref: "127.0.0.1:1",
		ProviderID: badProv.ID, ProviderScope: services.ScopeExternal, ProviderName: badProv.Name,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = prov.ReconcileRedisACLs(ctx)
	if err == nil || strings.Contains(err.Error(), leakedPW) {
		t.Fatalf("reconcile with bad admin URL leaked password or succeeded: %v", err)
	}

	// In-cluster Redis provider: a deterministic per-environment refusal on an
	// alphabetically-earlier environment (aaa-bad named "default") must be
	// reported without skipping later healthy environments on the same cluster.
	icWS, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "icws", Cluster: "c-ic", BaseDomain: "*.ic.test"})
	if err != nil {
		t.Fatal(err)
	}
	icApp, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: icWS.ID, Name: "api", Repo: "ic/api", RecipePath: "d.yaml", Image: "img"})
	if err != nil {
		t.Fatal(err)
	}
	icProv, err := q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name: "incluster-redis", Kind: services.KindRedis, Scope: services.ScopeInCluster, ClusterName: "c-ic",
		TargetMode: services.TargetOnly, TargetClusters: []string{"c-ic"},
		Endpoint: "redis.default.svc:6379", Column9: []byte(`{}`), Column10: []byte(`{}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ envName, userName string }{
		{"aaa-bad", "default"},
		{"zzz-good", "icws_api_zzz_good"},
	} {
		e, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
			AppID: icApp.ID, Name: tc.envName, Namespace: "ic-" + tc.envName, Mode: "auto",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: e.ID, Kind: "redis", Name: tc.userName, Secret: "pw-ic", Ref: tc.userName + ":*",
			ProviderID: icProv.ID, ProviderScope: services.ScopeInCluster, ProviderName: icProv.Name,
		}); err != nil {
			t.Fatal(err)
		}
	}
	icProvMgr := provision.NewManager(q, provision.Config{RedisAdminURL: adminURL}).
		WithAgentRPC(agentrpc.New(q)).
		WithRPCTimeout(150 * time.Millisecond)
	_, err = icProvMgr.ReconcileRedisACLs(ctx)
	if err == nil || !strings.Contains(err.Error(), "aaa-bad") || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("in-cluster reconcile: err=%v, want reserved refusal for aaa-bad", err)
	}
	var cmdCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM agent_commands WHERE cluster = $1", "c-ic").Scan(&cmdCount); err != nil {
		t.Fatal(err)
	}
	if cmdCount != 1 {
		t.Fatalf("in-cluster reconcile enqueued %d agent commands for c-ic, want 1 (zzz-good must still be attempted)", cmdCount)
	}
}
