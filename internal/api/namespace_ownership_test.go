package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	migrations "github.com/zkingboos/verto/db/migrations"
	"github.com/zkingboos/verto/internal/deploy"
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

	envA, err := nsMustEnv(t, q, a, "web", "prod", "shared")
	if err != nil {
		t.Fatalf("first use claims: %v", err)
	}
	if o, ok := nsOwner(t, q, "c1", "shared"); !ok || o.WorkspaceID != a.ID {
		t.Fatalf("owner = %+v, want ws-a", o)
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
	// deploy-time guard: the owner is fine, B's forged environment is not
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
// has two workspaces sharing a namespace (from before this change) and proves
// the backfill: the oldest environment's workspace owns it, nothing is deleted
// or moved, and the other workspace's deploys are refused.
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
		('00000000-0000-0000-0000-00000000000c', 'solo-ws', 'c1', '*.c.example.com')`)
	mustExec(`INSERT INTO apps (id, workspace_id, name, repo, image) VALUES
		('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-00000000000a', 'app', 'o/a', 'img'),
		('00000000-0000-0000-0000-0000000000b1', '00000000-0000-0000-0000-00000000000b', 'app', 'o/b', 'img'),
		('00000000-0000-0000-0000-0000000000c1', '00000000-0000-0000-0000-00000000000c', 'app', 'o/c', 'img')`)
	// new-ws inserted first but its environment is the YOUNGER one.
	mustExec(`INSERT INTO environments (id, app_id, name, namespace, created_at) VALUES
		('00000000-0000-0000-0000-0000000000e2', '00000000-0000-0000-0000-0000000000b1', 'prod', 'shared', now() - interval '1 day'),
		('00000000-0000-0000-0000-0000000000e1', '00000000-0000-0000-0000-0000000000a1', 'prod', 'shared', now() - interval '10 days'),
		('00000000-0000-0000-0000-0000000000e3', '00000000-0000-0000-0000-0000000000c1', 'prod', 'solo',   now() - interval '5 days')`)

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
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM environments").Scan(&envs); err != nil || envs != 3 {
		t.Fatalf("environments after migration = %d (%v), want 3: nothing may be deleted or moved", envs, err)
	}
	var moved string
	if err := pool.QueryRow(ctx, "SELECT namespace FROM environments WHERE id = '00000000-0000-0000-0000-0000000000e2'").Scan(&moved); err != nil || moved != "shared" {
		t.Fatalf("conflicting environment namespace = %q (%v), want unchanged", moved, err)
	}

	conflicts, err := q.ListNamespaceConflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].WorkspaceName != "new-ws" || conflicts[0].OwnerWorkspaceName != "old-ws" || conflicts[0].Namespace != "shared" {
		t.Fatalf("conflicts = %+v", conflicts)
	}

	newEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe2}, Valid: true}
	oldEnv := pgtype.UUID{Bytes: [16]byte{15: 0xe1}, Valid: true}
	if err := q.EnsureNamespaceOwnership(ctx, newEnv); !errors.Is(err, store.ErrNamespaceOwned) {
		t.Fatalf("conflicting env deploy guard = %v, want ErrNamespaceOwned", err)
	}
	if err := q.EnsureNamespaceOwnership(ctx, oldEnv); err != nil {
		t.Fatalf("owner env deploy guard = %v", err)
	}
	// the service refuses to enqueue for the conflicting environment
	_, err = deploy.NewService(q).CreateDirect(ctx, deploy.CreateDirectInput{
		AppID: pgtype.UUID{Bytes: [16]byte{14: 0xb1, 15: 0}, Valid: true}, EnvironmentID: newEnv, EnvName: "prod", Ref: "abc1234", Image: "img:1", Cluster: "c1",
	})
	if !errors.Is(err, deploy.ErrNamespaceOwned) {
		t.Fatalf("CreateDirect into conflicting namespace = %v, want ErrNamespaceOwned", err)
	}
	// when the owner's last environment goes away, the oldest remaining
	// environment's workspace inherits the namespace and the conflict is gone
	if err := q.DeleteEnvironment(ctx, oldEnv); err != nil {
		t.Fatal(err)
	}
	if o, _ := nsOwner(t, q, "c1", "shared"); o.WorkspaceName != "new-ws" {
		t.Fatalf("owner after old-ws released = %+v, want new-ws", o)
	}
	if err := q.EnsureNamespaceOwnership(ctx, newEnv); err != nil {
		t.Fatalf("promoted owner deploy guard = %v", err)
	}
	if c, _ := q.ListNamespaceConflicts(ctx); len(c) != 0 {
		t.Fatalf("conflicts after owner released = %+v", c)
	}
}

// TestNamespaceOwnershipHTTP drives the UI forms and the deploy API as
// workspace B against a namespace owned by workspace A.
func TestNamespaceOwnershipHTTP(t *testing.T) {
	ctx := context.Background()
	q, cs := governanceDB(t)
	pool := nsPool(t, cs)
	f := seedGovernance(t, q) // acme owns acme-web/acme-api; globex is empty
	gh := multiGitHub(t, nil)
	_, ts := governanceServer(t, q, envAuthConfig(gh))
	admin := as(t, ts.URL, 1, "root")

	globexApp, err := q.CreateApp(ctx, store.CreateAppParams{WorkspaceID: f.otherWS.ID, Name: "shop", Repo: "o/shop", RecipePath: "deploy.yaml", Image: "img"})
	if err != nil {
		t.Fatal(err)
	}
	_ = globexApp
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
	// a stale/forged request: force the conflict in the database (as legacy data
	// would) and check deploy enqueue (API + UI) and claim time both refuse.
	if _, err := pool.Exec(ctx, "ALTER TABLE environments DISABLE TRIGGER verto_claim_namespace"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE environments SET namespace = 'acme-web' WHERE name = 'prod' AND workspace_id = $1", f.otherWS.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE environments ENABLE TRIGGER verto_claim_namespace"); err != nil {
		t.Fatal(err)
	}
	conflicts, _ := q.ListNamespaceConflicts(ctx)
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v", conflicts)
	}
	if r := admin.get("/workspaces/globex/apps/shop/environments/prod"); r.status != http.StatusOK || !strings.Contains(r.body, "belongs to another workspace") {
		t.Errorf("conflicting environment page = %d, missing warning", r.status)
	}
	if r := admin.get("/workspaces/acme/apps/web/environments/prod"); r.status != http.StatusOK || !strings.Contains(r.body, "globex/shop/prod") {
		t.Errorf("owner environment page does not list the conflicting environment")
	}
	if r := admin.post("/workspaces/globex/apps/shop/environments/prod/deploy", url.Values{"ref": {"abc1234"}, "image": {"img:1"}}); r.status != http.StatusConflict {
		t.Errorf("UI deploy into owned namespace = %d %q, want 409", r.status, r.body)
	}
	var pending int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM deploys d JOIN environments e ON e.id = d.environment_id WHERE e.workspace_id = $1", f.otherWS.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("deploys enqueued for the conflicting environment = %d (%v)", pending, err)
	}
}
