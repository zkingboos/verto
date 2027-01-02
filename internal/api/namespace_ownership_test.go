package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	migrations "github.com/zkingboos/verto/db/migrations"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

func nsMustEnv(t *testing.T, q *store.Queries, ws store.Workspace, appName, envName, ns string) (store.Environment, error) {
	t.Helper()
	ctx := context.Background()
	app, err := q.GetAppByWorkspaceIDAndName(ctx, store.GetAppByWorkspaceIDAndNameParams{WorkspaceID: ws.ID, Name: appName})
	if err != nil {
		app, err = q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: ws.ID, Name: appName, Repo: "org/" + appName, RecipePath: "deploy.yaml", Image: "img"})
		if err != nil {
			t.Fatal(err)
		}
	}
	return q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: app.ID, Name: envName, Namespace: ns, Mode: "auto"})
}

func nsPool(t *testing.T, connStr string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(context.Background(), connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func nsOwner(t *testing.T, q *store.Queries, cluster, ns string) (store.GetNamespaceOwnerRow, bool) {
	t.Helper()
	o, err := q.GetNamespaceOwner(context.Background(), store.GetNamespaceOwnerParams{Cluster: cluster, Namespace: ns})
	if err != nil {
		return o, false
	}
	return o, true
}

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// TestNamespaceOwnershipRules covers the claim/release rules enforced by the
// database (unique (cluster, namespace) + triggers) and the store guards.
func TestNamespaceOwnershipRules(t *testing.T) {
	ctx := context.Background()
	q, cs := governanceDB(t)
	pool := nsPool(t, cs)
	a, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-a", Cluster: "c1", BaseDomain: "*.a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-b", Cluster: "c1", BaseDomain: "*.b.example.com"})
	other, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-c", Cluster: "c2", BaseDomain: "*.c.example.com"})
	empty, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-empty", Cluster: "c1", BaseDomain: "*.e.example.com"})

	envA, err := nsMustEnv(t, q, a, "web", "prod", "shared")
	if err != nil {
		t.Fatalf("first use claims: %v", err)
	}
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceID != a.ID {
		t.Fatalf("owner = %+v, want ws-a", o)
	}
	// DB-level DNS-1123 normalization rejects uppercase, whitespace, and invalid labels.
	for _, badNS := range []string{"Shared", " shared ", "bad_ns", "-x", "a.b", "", strings.Repeat("a", 64)} {
		if _, err := nsMustEnv(t, q, a, "web", "bad-"+fmt.Sprint(len(badNS)), badNS); !isPGCode(err, "22023") {
			t.Fatalf("invalid namespace %q: err = %v, want SQLSTATE 22023", badNS, err)
		}
	}
	// No-op UPDATE OF namespace on owner's single environment MUST keep ownership.
	if _, err := pool.Exec(ctx, "UPDATE environments SET namespace = 'shared', mode = 'manual' WHERE id = $1", envA.ID); err != nil {
		t.Fatalf("no-op namespace update: %v", err)
	}
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceID != a.ID {
		t.Fatalf("no-op UPDATE OF namespace dropped ownership: %+v", o)
	}
	// Updating to uppercase variant is rejected at DB level.
	if _, err := pool.Exec(ctx, "UPDATE environments SET namespace = 'SHARED' WHERE id = $1", envA.ID); !isPGCode(err, "22023") {
		t.Fatalf("uppercase UPDATE namespace: err = %v, want SQLSTATE 22023", err)
	}
	// Cluster change on a workspace with environments is rejected (VN002); empty succeeds.
	if _, err := pool.Exec(ctx, "UPDATE workspaces SET cluster = 'c2' WHERE id = $1", a.ID); !isPGCode(err, "VN002") {
		t.Fatalf("cluster change with envs: err = %v, want SQLSTATE VN002", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE workspaces SET cluster = 'c2' WHERE id = $1", empty.ID); err != nil {
		t.Fatalf("cluster change on empty workspace: %v", err)
	}

	// a second environment of the owner may reuse it
	if _, err := nsMustEnv(t, q, a, "web", "staging", "shared"); err != nil {
		t.Fatalf("owner reuse: %v", err)
	}
	// another workspace on the same cluster is rejected by the database
	if _, err := nsMustEnv(t, q, b, "web", "prod", "shared"); !store.IsNamespaceOwnedError(err) {
		t.Fatalf("workspace B into A's namespace: err = %v, want namespace-owned", err)
	}
	// a failed insert must not leave any environment or ownership behind
	if o, _ := nsOwner(t, q, "c1", "shared"); o.WorkspaceID != a.ID {
		t.Fatalf("owner changed after rejected insert")
	}
	ok, err := q.NamespaceAvailable(ctx, "c1", "shared", b.ID)
	if err != nil || ok {
		t.Fatalf("NamespaceAvailable(B) = %v, %v; want false", ok, err)
	}
	// the default namespace is owned like any other
	if _, err := nsMustEnv(t, q, a, "web", "d1", "default"); err != nil {
		t.Fatal(err)
	}
	if _, err := nsMustEnv(t, q, b, "web", "d1", "default"); !store.IsNamespaceOwnedError(err) {
		t.Fatalf("default namespace not protected: %v", err)
	}
	// the same name on another cluster is a different namespace
	if _, err := nsMustEnv(t, q, other, "web", "prod", "shared"); err != nil {
		t.Fatalf("other cluster: %v", err)
	}
	// changing an environment's namespace to an owned one is rejected too
	envB, err := nsMustEnv(t, q, b, "web", "prod", "b-only")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE environments SET namespace = 'shared' WHERE id = $1", envB.ID); err == nil || !strings.Contains(err.Error(), "VN001") {
		t.Fatalf("namespace edit into owned namespace: %v", err)
	}
	// deploy-time guard: the owner is fine
	if err := q.EnsureNamespaceOwnership(ctx, envA.ID); err != nil {
		t.Fatalf("owner deploy guard: %v", err)
	}

	// release: only when the LAST environment of the owner using it is gone
	if err := q.DeleteEnvironment(ctx, envA.ID); err != nil {
		t.Fatal(err)
	}
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceID != a.ID {
		t.Fatalf("namespace released while another environment still uses it")
	}
	stg, _ := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: envA.AppID, Name: "staging"})
	if err := q.DeleteEnvironment(ctx, stg.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := nsOwner(t, q, "c1", "shared"); ok {
		t.Fatal("namespace still owned after its last environment was deleted")
	}
	// now B can take it
	if _, err := nsMustEnv(t, q, b, "web", "prod2", "shared"); err != nil {
		t.Fatalf("B after release: %v", err)
	}
	if o, _ := nsOwner(t, q, "c1", "shared"); o.WorkspaceID != b.ID {
		t.Fatal("B did not become owner after release")
	}
	// deleting a workspace frees its namespaces
	if _, err := pool.Exec(ctx, "DELETE FROM workspaces WHERE id = $1", b.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := nsOwner(t, q, "c1", "shared"); ok {
		t.Fatal("namespace still owned after workspace deletion")
	}
}

// TestNamespaceOwnershipMigrationBackfill migrates a database that already
// has multiple workspaces sharing a namespace (including mixed case/whitespace),
// proves no-op UPDATE OF namespace never drops or promotes, proves
// DeleteEnvironment and DELETE FROM workspaces promote the oldest remaining
// conflicting workspace, and proves deploys are refused for non-owners.
func TestNamespaceOwnershipMigrationBackfill(t *testing.T) {
	ctx := context.Background()
	_, connStr := governanceDB(t)
	sqlDB, err := sql.Open("pgx", connStr)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	// roll back just this migration to recreate the pre-change schema
	if err := goose.DownTo(sqlDB, ".", 21); err != nil {
		t.Fatalf("down to pre-ownership schema: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mustExec := func(sqlText string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sqlText, args...); err != nil {
			t.Fatalf("%s: %v", sqlText, err)
		}
	}
	mustExec(`INSERT INTO workspaces (id, name, cluster, base_domain) VALUES
		('00000000-0000-0000-0000-00000000000a', 'old-ws', 'c1', '*.a.example.com'),
		('00000000-0000-0000-0000-00000000000b', 'new-ws', 'c1', '*.b.example.com'),
		('00000000-0000-0000-0000-00000000000c', 'solo-ws', 'c1', '*.c.example.com'),
		('00000000-0000-0000-0000-00000000000d', 'ws-3', 'c1', '*.d.example.com')`)
	mustExec(`INSERT INTO apps (id, workspace_id, name, repo, image) VALUES
		('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-00000000000a', 'app', 'o/a', 'img'),
		('00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-00000000000b', 'app', 'o/b', 'img'),
		('00000000-0000-0000-0000-0000000000c1', '00000000-0000-0000-0000-00000000000c', 'app', 'o/c', 'img'),
		('00000000-0000-0000-0000-0000000000d1', '00000000-0000-0000-0000-00000000000d', 'app', 'o/d', 'img')`)
	// new-ws uses mixed case/whitespace; ws-3 is youngest.
	mustExec(`INSERT INTO environments (id, app_id, name, namespace, created_at) VALUES
		('00000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-0000000000b1', 'prod', ' Shared ', now() - interval '2 days'),
		('00000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-0000000000a1', 'prod', 'shared',   now() - interval '10 days'),
		('00000000-0000-0000-0000-0000000000e4', '00000000-0000-0000-0000-0000000000d1', 'prod', 'shared',   now() - interval '1 day'),
		('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-0000000000c1', 'prod', 'solo',     now() - interval '5 days')`)

	if err := goose.Up(sqlDB, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	q := store.New(pool)

	owner, ok := nsOwner(t, q, "c1", "shared")
	if !ok || owner.WorkspaceName != "old-ws" {
		t.Fatalf("owner of shared = %+v, want old-ws (oldest environment)", owner)
	}
	if o, ok := nsOwner(t, q, "c1", "solo"); !ok || o.WorkspaceName != "solo-ws" {
		t.Fatalf("solo owner = %+v", o)
	}
	var envs int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM environments").Scan(&envs); err != nil || envs != 4 {
		t.Fatalf("environments after migration = %d (%v), want 4: nothing may be deleted or moved", envs, err)
	}

	conflicts, err := q.ListNamespaceConflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 2 || conflicts[0].WorkspaceName != "new-ws" || conflicts[1].WorkspaceName != "ws-3" {
		t.Fatalf("conflicts = %+v", conflicts)
	}

	// No-op UPDATE OF namespace on old-ws must NOT promote new-ws.
	mustExec(`UPDATE environments SET namespace = 'shared' WHERE id = '00000000-0000-0000-0000-0000000000e1'`)
	if o, _ := nsOwner(t, q, "c1", "shared"); o.WorkspaceName != "old-ws" {
		t.Fatalf("owner after no-op UPDATE = %+v, want old-ws", o)
	}

	newEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe2}, Valid: true}
	oldEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe1}, Valid: true}
	ws3Env := pgtype.UUID{Bytes: [16]byte{15: 0xe4}, Valid: true}
	if err := q.EnsureNamespaceOwnership(ctx, newEnv); !errors.Is(err, store.ErrNamespaceOwned) {
		t.Fatalf("conflicting env deploy guard = %v, want ErrNamespaceOwned", err)
	}
	if err := q.EnsureNamespaceOwnership(ctx, oldEnv); err != nil {
		t.Fatalf("owner env deploy guard = %v", err)
	}
	_, err = deploy.NewService(q).CreateDirect(ctx, deploy.CreateDirectInput{
		AppID: pgtype.UUID{Bytes: [16]byte{14: 0xb1, 15: 0}, Valid: true}, EnvironmentID: newEnv, EnvName: "prod", Ref: "abc1234", Image: "img:1", Cluster: "c1",
	})
	if !errors.Is(err, deploy.ErrNamespaceOwned) {
		t.Fatalf("CreateDirect into conflicting namespace = %v, want ErrNamespaceOwned", err)
	}

	// Deleting the owning WORKSPACE must promote the oldest remaining conflicting workspace (new-ws).
	mustExec(`DELETE FROM workspaces WHERE id = '00000000-0000-0000-0000-00000000000a'`)
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceName != "new-ws" {
		t.Fatalf("owner after DELETE FROM workspaces = %+v (ok=%v), want new-ws", o, ok)
	}
	if err := q.EnsureNamespaceOwnership(ctx, newEnv); err != nil {
		t.Fatalf("promoted owner deploy guard = %v", err)
	}
	if err := q.EnsureNamespaceOwnership(ctx, ws3Env); !errors.Is(err, store.ErrNamespaceOwned) {
		t.Fatalf("younger conflicting env after promotion = %v, want ErrNamespaceOwned", err)
	}

	// Deleting new-ws's last environment promotes ws-3.
	if err := q.DeleteEnvironment(ctx, newEnv); err != nil {
		t.Fatal(err)
	}
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceName != "ws-3" {
		t.Fatalf("owner after new-ws last env deleted = %+v (ok=%v), want ws-3", o, ok)
	}
	if c, _ := q.ListNamespaceConflicts(ctx); len(c) != 0 {
		t.Fatalf("conflicts after promotions = %+v", c)
	}
}

// TestNamespaceOwnershipConcurrency exercises concurrent create/delete and
// swap races under PostgreSQL READ COMMITTED isolation.
func TestNamespaceOwnershipConcurrency(t *testing.T) {
	ctx := context.Background()
	q, cs := governanceDB(t)
	pool := nsPool(t, cs)
	a, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-a", Cluster: "c1", BaseDomain: "*.a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "ws-b", Cluster: "c1", BaseDomain: "*.b.example.com"})
	appA, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: a.ID, Name: "web", Repo: "o/a", RecipePath: "deploy.yaml", Image: "img"})
	appB, _ := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: b.ID, Name: "web", Repo: "o/b", RecipePath: "deploy.yaml", Image: "img"})

	assertInvariant := func(ns string) {
		t.Helper()
		var wsCount int
		if err := pool.QueryRow(ctx, "SELECT count(DISTINCT workspace_id) FROM environments WHERE namespace = $1", ns).Scan(&wsCount); err != nil {
			t.Fatal(err)
		}
		if wsCount > 1 {
			t.Fatalf("namespace %q has environments from %d distinct workspaces simultaneously", ns, wsCount)
		}
		var envWS pgtype.UUID
		err := pool.QueryRow(ctx, "SELECT workspace_id FROM environments WHERE namespace = $1 LIMIT 1", ns).Scan(&envWS)
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		o, ok := nsOwner(t, q, "c1", ns)
		if !ok || o.WorkspaceID != envWS {
			t.Fatalf("namespace %q has live environment for %v but owner is %+v (ok=%v)", ns, envWS, o, ok)
		}
	}

	// Race 1: B creates while A deletes its last env (shared and default).
	for _, ns := range []string{"race-shared", "default"} {
		for i := range 25 {
			envA, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
				AppID: appA.ID, Name: fmt.Sprintf("a-%d", i), Namespace: ns, Mode: "auto",
			})
			if err != nil {
				t.Fatalf("seed %s/%d: %v", ns, i, err)
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_ = q.DeleteEnvironment(ctx, envA.ID)
			}()
			go func() {
				defer wg.Done()
				<-start
				_, _ = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
					AppID: appB.ID, Name: fmt.Sprintf("b-%d", i), Namespace: ns, Mode: "auto",
				})
			}()
			close(start)
			wg.Wait()
			assertInvariant(ns)
			_, _ = pool.Exec(ctx, "DELETE FROM environments WHERE namespace = $1", ns)
		}
	}

	// Race 2: A creates env2 while deleting env1 and B simultaneously tries to claim.
	for i := range 25 {
		const ns = "race-orphan"
		env1, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
			AppID: appA.ID, Name: fmt.Sprintf("e1-%d", i), Namespace: ns, Mode: "auto",
		})
		if err != nil {
			t.Fatalf("seed orphan %d: %v", i, err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			_, _ = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
				AppID: appA.ID, Name: fmt.Sprintf("e2-%d", i), Namespace: ns, Mode: "auto",
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = q.DeleteEnvironment(ctx, env1.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _ = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
				AppID: appB.ID, Name: fmt.Sprintf("b-%d", i), Namespace: ns, Mode: "auto",
			})
		}()
		close(start)
		wg.Wait()
		assertInvariant(ns)
		_, _ = pool.Exec(ctx, "DELETE FROM environments WHERE namespace = $1", ns)
	}

	// Race 3: concurrent UPDATE swapping namespaces (must not deadlock).
	envX, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: appA.ID, Name: "swap-1", Namespace: "swap-a", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	envY, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{AppID: appB.ID, Name: "swap-2", Namespace: "swap-b", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = pool.Exec(ctx, "UPDATE environments SET namespace = 'swap-b' WHERE id = $1", envX.ID)
	}()
	go func() {
		defer wg.Done()
		_, _ = pool.Exec(ctx, "UPDATE environments SET namespace = 'swap-a' WHERE id = $1", envY.ID)
	}()
	wg.Wait()
	assertInvariant("swap-a")
	assertInvariant("swap-b")
}

// TestNamespaceOwnershipRLS verifies verto_tenant grants, RLS isolation,
// non-leaking NamespaceAvailable, and that verto.restore_mode cannot be abused
// by a restricted role.
func TestNamespaceOwnershipRLS(t *testing.T) {
	ctx := context.Background()
	q, cs := governanceDB(t)
	pool := nsPool(t, cs)
	wsA, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "rls-a", Cluster: "c1", BaseDomain: "*.a.example.com"})
	wsB, _ := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "rls-b", Cluster: "c1", BaseDomain: "*.b.example.com"})
	envA, err := nsMustEnv(t, q, wsA, "web", "prod", "ns-a")
	if err != nil {
		t.Fatal(err)
	}
	envB, err := nsMustEnv(t, q, wsB, "web", "prod", "ns-b")
	if err != nil {
		t.Fatal(err)
	}
	// Force a conflicting environment in wsA referencing ns-b.
	_, err = pool.Exec(ctx, "SET session_replication_role = replica")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "INSERT INTO environments (app_id, workspace_id, name, namespace, mode) VALUES ($1, $2, 'conflict', 'ns-b', 'auto')", envA.AppID, wsA.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "SET session_replication_role = origin")
	if err != nil {
		t.Fatal(err)
	}
	var conflictEnvID pgtype.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM environments WHERE workspace_id = $1 AND name = 'conflict'", wsA.ID).Scan(&conflictEnvID); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, "CREATE ROLE ns_rls_user LOGIN PASSWORD 'pw'"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "GRANT verto_tenant TO ns_rls_user"); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(cs)
	u.User = url.UserPassword("ns_rls_user", "pw")
	u.RawQuery = "sslmode=disable"
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	if err := store.WithWorkspaceScope(ctx, conn, wsA.ID, func(tq *store.Queries) error {
		if ok, err := tq.NamespaceAvailable(ctx, "c1", "ns-b", wsA.ID); err != nil || ok {
			t.Errorf("NamespaceAvailable(ns-b) = %v, %v; want false, nil", ok, err)
		}
		if ok, err := tq.NamespaceAvailable(ctx, "c1", "ns-a", wsA.ID); err != nil || !ok {
			t.Errorf("NamespaceAvailable(ns-a) = %v, %v; want true, nil", ok, err)
		}
		if _, err := tq.GetNamespaceOwner(ctx, store.GetNamespaceOwnerParams{Cluster: "c1", Namespace: "ns-a"}); err != nil {
			t.Errorf("GetNamespaceOwner(ns-a): %v", err)
		}
		if _, err := tq.GetNamespaceOwner(ctx, store.GetNamespaceOwnerParams{Cluster: "c1", Namespace: "ns-b"}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetNamespaceOwner(ns-b) leaked = %v, want ErrNoRows", err)
		}
		if err := tq.EnsureNamespaceOwnership(ctx, envA.ID); err != nil {
			t.Errorf("EnsureNamespaceOwnership(envA): %v", err)
		}
		if err := tq.EnsureNamespaceOwnership(ctx, conflictEnvID); !errors.Is(err, store.ErrNamespaceOwned) {
			t.Errorf("EnsureNamespaceOwnership(conflict) = %v, want ErrNamespaceOwned", err)
		}
		if rows, err := tq.ListNamespaceConflicts(ctx); err != nil || len(rows) != 0 {
			t.Errorf("ListNamespaceConflicts under RLS = %d, %v; want 0, nil", len(rows), err)
		}
		if err := tq.ClaimNamespace(ctx, store.ClaimNamespaceParams{Cluster: "c1", Namespace: "ns-b", WorkspaceID: wsA.ID}); err != nil {
			t.Errorf("ClaimNamespace no-op under RLS: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify restricted role CANNOT bypass verto_claim_namespace with verto.restore_mode = 'on'.
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('verto.workspace_id', $1, true)", deploy.UUIDString(wsA.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL verto.restore_mode = 'on'"); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, "INSERT INTO environments (app_id, workspace_id, name, namespace, mode) VALUES ($1, $2, 'bypass', 'ns-b', 'auto')", envA.AppID, wsA.ID)
	if !store.IsNamespaceOwnedError(err) {
		t.Fatalf("verto_tenant bypassed trigger via verto.restore_mode: err = %v (envB=%v)", err, envB.ID)
	}
}

// TestNamespaceOwnershipHTTP drives the UI forms, read-side endpoints, RBAC
// conflict visibility, deploy API (token + OIDC), and agent poll claim time
// as workspace B against a namespace owned by workspace A.
func TestNamespaceOwnershipHTTP(t *testing.T) {
	ctx := context.Background()
	q, cs := governanceDB(t)
	pool := nsPool(t, cs)
	f := seedGovernance(t, q) // acme owns acme-web/acme-api; globex is empty
	gh := multiGitHub(t, nil)

	k1 := newRSATestKey(t, "ns-k1")
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encodeTestJWKS(k1))
	}))
	defer jwksSrv.Close()

	cfg := envAuthConfig(gh)
	cfg.OIDCIssuer = oidc.DefaultIssuer
	cfg.OIDCJWKSURL = jwksSrv.URL
	cfg.OIDCAudience = cfg.PublicURL
	srv, ts := governanceServer(t, q, cfg)
	admin := as(t, ts.URL, 1, "root")

	globexApp, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: f.otherWS.ID, Name: "shop", Repo: "globex/shop", RecipePath: "deploy.yaml", Image: "img"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(path string, form url.Values) reply {
		return admin.post(path, form)
	}
	base := "/workspaces/globex/apps/shop/environments"

	// preview (UI confirm step) and create both refuse A's namespace
	for _, p := range []string{base + "/preview", base} {
		r := create(p, url.Values{"name": {"prod"}, "namespace": {"acme-web"}, "mode": {"auto"}})
		if r.status != http.StatusBadRequest || !strings.Contains(r.body, "already owned by another workspace") {
			t.Errorf("POST %s into owned namespace = %d %q", p, r.status, r.body)
		}
	}
	// invalid DNS label
	for _, ns := range []string{"Bad_NS", "-x", "a.b", strings.Repeat("a", 64)} {
		r := create(base, url.Values{"name": {"prod"}, "namespace": {ns}})
		if r.status != http.StatusBadRequest || !strings.Contains(r.body, "invalid namespace") {
			t.Errorf("namespace %q = %d %q, want invalid namespace", ns, r.status, r.body)
		}
	}
	// a free namespace works and is then owned by globex
	if r := create(base, url.Values{"name": {"prod"}, "namespace": {"globex-shop"}}); r.status != http.StatusSeeOther {
		t.Fatalf("free namespace = %d %s", r.status, r.body)
	}
	if o, ok := nsOwner(t, q, "dev-a", "globex-shop"); !ok || o.WorkspaceID != f.otherWS.ID {
		t.Fatalf("globex did not claim its namespace: %+v", o)
	}
	globexEnv, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: globexApp.ID, Name: "prod"})
	if err != nil {
		t.Fatal(err)
	}

	// Seed completed live health and secrets snapshots for acme-web.
	cmds := agentrpc.New(q)
	hRow, err := cmds.Enqueue(ctx, "dev-a", agentrpc.KindHealth, agentrpc.HealthPayload{Namespace: "acme-web"})
	if err != nil {
		t.Fatal(err)
	}
	hRes, _ := json.Marshal(agentrpc.HealthResult{Pods: []agentrpc.PodInfo{{Name: "secret-pod-xyz", Phase: "Running", Ready: "1/1", Containers: []string{"web"}}}})
	if _, err := cmds.Complete(ctx, hRow.ID, hRes, ""); err != nil {
		t.Fatal(err)
	}
	sRow, err := cmds.Enqueue(ctx, "dev-a", agentrpc.KindSecrets, agentrpc.SecretsPayload{Namespace: "acme-web"})
	if err != nil {
		t.Fatal(err)
	}
	sRes, _ := json.Marshal(agentrpc.SecretsResult{Secrets: []agentrpc.SecretInfo{{Name: "secret-item-xyz", Type: "Opaque", Keys: []string{"TOKEN"}}}})
	if _, err := cmds.Complete(ctx, sRow.ID, sRes, ""); err != nil {
		t.Fatal(err)
	}

	// Force the legacy conflict in the database.
	if _, err := pool.Exec(ctx, "ALTER TABLE environments DISABLE TRIGGER verto_claim_namespace"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE environments SET namespace = 'acme-web' WHERE id = $1", globexEnv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE environments ENABLE TRIGGER verto_claim_namespace"); err != nil {
		t.Fatal(err)
	}
	conflicts, _ := q.ListNamespaceConflicts(ctx)
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v", conflicts)
	}

	// Conflicting environment page warns AND withholds live pods/secrets from acme-web.
	r := admin.get("/workspaces/globex/apps/shop/environments/prod")
	if r.status != http.StatusOK || !strings.Contains(r.body, "belongs to another workspace") {
		t.Errorf("conflicting environment page = %d, missing warning", r.status)
	}
	if strings.Contains(r.body, "secret-pod-xyz") || strings.Contains(r.body, "secret-item-xyz") {
		t.Errorf("conflicting environment page leaked acme-web live pod/secret data")
	}
	// Read-side endpoints refuse conflicting non-owner environments with 409.
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/workspaces/globex/apps/shop/environments/prod/health/refresh"},
		{http.MethodPost, "/workspaces/globex/apps/shop/environments/prod/secrets/refresh"},
		{http.MethodGet, "/workspaces/globex/apps/shop/environments/prod/pods/secret-pod-xyz"},
		{http.MethodGet, "/workspaces/globex/apps/shop/environments/prod/metrics/cpu"},
	} {
		var rep reply
		if ep.method == http.MethodPost {
			rep = admin.post(ep.path, nil)
		} else {
			rep = admin.get(ep.path)
		}
		if rep.status != http.StatusConflict {
			t.Errorf("%s %s = %d %q, want 409", ep.method, ep.path, rep.status, rep.body)
		}
	}

	// Owner page shows globex/shop/prod to super admin, but hides it from a scoped user.
	if r := admin.get("/workspaces/acme/apps/web/environments/prod"); r.status != http.StatusOK || !strings.Contains(r.body, "globex/shop/prod") {
		t.Errorf("owner environment page does not list the conflicting environment for super admin")
	}
	grantProject(t, q, f.dev.ID, f.appX.ID, rbac.ProjectRead)
	scoped := as(t, ts.URL, 2, "dev")
	if r := scoped.get("/workspaces/acme/apps/web/environments/prod"); r.status != http.StatusOK {
		t.Fatalf("scoped owner env page = %d", r.status)
	} else {
		if strings.Contains(r.body, "globex/shop/prod") {
			t.Errorf("scoped user learned unauthorized workspace name globex/shop/prod")
		}
		if !strings.Contains(r.body, "1 other environment in another workspace") {
			t.Errorf("scoped user missing generic conflict count")
		}
	}

	// UI deploy refused with 409.
	if r := admin.post("/workspaces/globex/apps/shop/environments/prod/deploy", url.Values{"ref": {"abc1234"}, "image": {"img:1"}}); r.status != http.StatusConflict {
		t.Errorf("UI deploy into owned namespace = %d %q, want 409", r.status, r.body)
	}

	// Static deploy token POST /api/deploy refused with 403.
	plainTok, tokHash, err := deploy.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: globexApp.ID, EnvironmentID: globexEnv.ID, TokenHash: tokHash,
	}); err != nil {
		t.Fatal(err)
	}
	postAPIDeploy := func(bearerToken string) *http.Response {
		b, _ := json.Marshal(map[string]string{"env": "prod", "sha": "abc1234", "image": "img:1"})
		req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := postAPIDeploy(plainTok)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("token POST /api/deploy = %d %q, want 403", resp.StatusCode, string(body))
	}

	// OIDC JWT POST /api/deploy refused with 403.
	if _, err := q.CreateOIDCTrustPolicy(ctx, store.CreateOIDCTrustPolicyParams{
		AppID: globexApp.ID, EnvironmentID: globexEnv.ID,
		Repository: "globex/shop", RefPattern: "refs/heads/main", GithubEnvironment: "prod", Actor: "octocat",
	}); err != nil {
		t.Fatal(err)
	}
	jwtTok := signTestOIDCJWT(t, k1, map[string]any{
		"iss":         oidc.DefaultIssuer,
		"aud":         cfg.PublicURL,
		"sub":         "repo:globex/shop:environment:prod",
		"repository":  "globex/shop",
		"ref":         "refs/heads/main",
		"environment": "prod",
		"actor":       "octocat",
		"exp":         time.Now().Add(5 * time.Minute).Unix(),
		"iat":         time.Now().Unix(),
	})
	resp = postAPIDeploy(jwtTok)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("OIDC POST /api/deploy = %d %q, want 403", resp.StatusCode, string(body))
	}

	var pending int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM deploys d JOIN environments e ON e.id = d.environment_id WHERE e.workspace_id = $1", f.otherWS.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("deploys enqueued for the conflicting environment = %d (%v)", pending, err)
	}

	// Claim-time refusal: clear earlier fixture deploys, insert a pre-existing
	// pending deploy directly for the conflicting env, then poll as agent.
	if _, err := pool.Exec(ctx, "UPDATE deploys SET state = 'done'"); err != nil {
		t.Fatal(err)
	}
	staleDep, err := q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID: globexApp.ID, EnvironmentID: globexEnv.ID, Sha: "deadbeef", Image: "img:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	agTok, agHash, err := deploy.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{Cluster: "dev-a", AgentTokenHash: agHash}); err != nil {
		t.Fatal(err)
	}
	_ = srv
	pollReq := mustReq(t, http.MethodPost, ts.URL+"/api/agent/poll", bytes.NewReader([]byte(`{"cluster":"dev-a"}`)))
	pollReq.Header.Set("Authorization", "Bearer "+agTok)
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatal(err)
	}
	pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusNoContent {
		t.Fatalf("agent poll on conflicting pending deploy = %d, want 204", pollResp.StatusCode)
	}
	detail, err := q.GetDeployDetail(ctx, staleDep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != deploy.StateFailed {
		t.Fatalf("conflicting deploy state after claim = %q, want failed", detail.State)
	}
	events, err := q.ListDeployEvents(ctx, staleDep.ID)
	if err != nil || len(events) == 0 || !strings.Contains(derefStrPtr(events[len(events)-1].Detail), "owned by another workspace") {
		t.Fatalf("conflicting deploy events = %+v (%v), want failed ownership event", events, err)
	}
}

func derefStrPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
