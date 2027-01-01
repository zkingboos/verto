package api

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/store"
)

// TestRLSWorkspaceIsolation proves migration 0009: workspace_id is
// denormalized and filled by triggers on inserts, and a restricted role
// (member of verto_tenant) sees and writes only the workspace set by
// store.WithWorkspaceScope, failing closed when no scope is set or when a
// write targets another workspace. Owner-mode connections keep bypassing RLS.
func TestRLSWorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	ownerPool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(ownerPool.Close)
	q := store.New(ownerPool)

	// Seed two workspaces with apps/environments/resources/variables/domains/
	// deploys/events via the owner connection (RLS bypassed). The new
	// workspace_id columns are filled by the BEFORE INSERT triggers.
	seed := func(wsName, appName, envName, domain string) (ws store.Workspace, env store.Environment, res store.ManagedResource) {
		t.Helper()
		ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
			Name: wsName, Cluster: "rls-cluster-" + wsName, BaseDomain: "*." + wsName + ".example.com",
		})
		if err != nil {
			t.Fatalf("seed workspace %s: %v", wsName, err)
		}
		app, err := q.CreateApp(ctx, store.CreateAppParams{
			WorkspaceID: ws.ID, Name: appName, Repo: "example/" + appName,
			RecipePath: "deploy.yaml", Image: "registry.example.com/acme/" + appName,
		})
		if err != nil {
			t.Fatalf("seed app %s: %v", appName, err)
		}
		env, err = q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
			AppID: app.ID, Name: envName, Namespace: wsName + "-" + appName + "-" + envName, Mode: "auto",
		})
		if err != nil {
			t.Fatalf("seed env %s: %v", envName, err)
		}
		if env.WorkspaceID != ws.ID {
			t.Errorf("trigger did not fill environments.workspace_id (got %v, want %v)", env.WorkspaceID, ws.ID)
		}
		res, err = q.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: env.ID, Kind: "postgres", Name: wsName + "_" + envName, Secret: "secret-" + wsName,
		})
		if err != nil {
			t.Fatalf("seed resource %s: %v", wsName, err)
		}
		if res.WorkspaceID != ws.ID {
			t.Errorf("trigger did not fill managed_resources.workspace_id")
		}
		if _, err := q.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
			EnvironmentID: env.ID, Key: "APP_NAME", Value: wsName,
		}); err != nil {
			t.Fatalf("seed variable: %v", err)
		}
		if _, err := q.CreateEnvironmentDomain(ctx, store.CreateEnvironmentDomainParams{
			EnvironmentID: env.ID, Host: domain, Path: "/",
		}); err != nil {
			t.Fatalf("seed domain: %v", err)
		}
		actor := "ci"
		dep, err := q.CreateDeploy(ctx, store.CreateDeployParams{
			AppID: app.ID, EnvironmentID: env.ID, Sha: wsName + "-sha", Image: "registry.example.com/acme/" + appName + ":1",
			Actor: &actor,
		})
		if err != nil {
			t.Fatalf("seed deploy: %v", err)
		}
		detail := "event-" + wsName
		if err := q.AddDeployEvent(ctx, store.AddDeployEventParams{DeployID: dep.ID, Stage: "rollout", Detail: &detail}); err != nil {
			t.Fatalf("seed deploy event: %v", err)
		}
		return ws, env, res
	}
	wsA, envA, _ := seed("acme-a", "app-a", "staging", "a.example.com")
	_, envB, resB := seed("acme-b", "app-b", "staging", "b.example.com")

	// Restricted login role that inherits the migration's verto_tenant group.
	if _, err := ownerPool.Exec(ctx, "CREATE ROLE rls_tester LOGIN PASSWORD 'rls_pw'"); err != nil {
		t.Fatalf("create restricted role: %v", err)
	}
	if _, err := ownerPool.Exec(ctx, "GRANT verto_tenant TO rls_tester"); err != nil {
		t.Fatalf("grant tenant role: %v", err)
	}
	u, err := url.Parse(connStr)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("rls_tester", "rls_pw")
	u.RawQuery = "sslmode=disable"
	rlsConn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect as restricted role: %v", err)
	}
	t.Cleanup(func() { _ = rlsConn.Close(context.Background()) })
	rq := store.New(rlsConn)

	// 1. No scope: policies fail closed (no rows visible).
	if rows, err := rq.ListWorkspaces(ctx); err != nil || len(rows) != 0 {
		t.Errorf("unscoped ListWorkspaces = %d, %v (want 0, nil)", len(rows), err)
	}
	if rows, err := rq.ListManagedResourcesForEnvironment(ctx, envA.ID); err != nil || len(rows) != 0 {
		t.Errorf("unscoped resources = %d, %v (want 0, nil)", len(rows), err)
	}
	if _, err := rq.CreateManagedResource(ctx, store.CreateManagedResourceParams{
		EnvironmentID: envA.ID, Kind: "redis", Name: "unscoped", Secret: "x",
	}); err == nil {
		t.Error("unscoped insert succeeded; RLS should reject writes without scope")
	}

	// 2. Scoped to workspace A.
	err = store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		workspaces, err := tq.ListWorkspaces(ctx)
		if err != nil {
			return err
		}
		if len(workspaces) != 1 || workspaces[0].Name != "acme-a" {
			t.Errorf("scoped workspaces = %+v", workspaces)
		}
		if _, err := tq.GetWorkspaceByName(ctx, "acme-b"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetWorkspaceByName(acme-b) err = %v, want ErrNoRows", err)
		}
		apps, err := tq.ListAppsForWorkspace(ctx, "acme-a")
		if err != nil || len(apps) != 1 || apps[0].Name != "app-a" {
			t.Errorf("ListAppsForWorkspace(acme-a) = %+v, %v", apps, err)
		}
		if appsB, err := tq.ListAppsForWorkspace(ctx, "acme-b"); err != nil || len(appsB) != 0 {
			t.Errorf("ListAppsForWorkspace(acme-b) leaked rows = %+v, %v", appsB, err)
		}
		resA, err := tq.ListManagedResourcesForEnvironment(ctx, envA.ID)
		if err != nil || len(resA) != 1 || resA[0].Name != "acme-a_staging" {
			t.Errorf("resources envA = %+v, %v", resA, err)
		}
		if resBrows, err := tq.ListManagedResourcesForEnvironment(ctx, envB.ID); err != nil || len(resBrows) != 0 {
			t.Errorf("resources envB leaked = %+v, %v", resBrows, err)
		}
		varsB, err := tq.ListEnvironmentVariablesForEnvironment(ctx, envB.ID)
		if err != nil || len(varsB) != 0 {
			t.Errorf("variables envB leaked = %+v, %v", varsB, err)
		}
		domainsB, err := tq.ListEnvironmentDomainsForEnvironment(ctx, envB.ID)
		if err != nil || len(domainsB) != 0 {
			t.Errorf("domains envB leaked = %+v, %v", domainsB, err)
		}
		deploysA, err := tq.ListDeploysForWorkspace(ctx, store.ListDeploysForWorkspaceParams{Name: "acme-a", Limit: 10})
		if err != nil || len(deploysA) != 1 || deploysA[0].AppName != "app-a" {
			t.Errorf("deploys acme-a = %+v, %v", deploysA, err)
		}
		if deploysB, err := tq.ListDeploysForWorkspace(ctx, store.ListDeploysForWorkspaceParams{Name: "acme-b", Limit: 10}); err != nil || len(deploysB) != 0 {
			t.Errorf("deploys acme-b leaked = %+v, %v", deploysB, err)
		}
		eventsA, err := tq.ListDeployEventsForWorkspace(ctx, store.ListDeployEventsForWorkspaceParams{Name: "acme-a", Limit: 10})
		if err != nil || len(eventsA) != 1 {
			t.Errorf("events acme-a = %+v, %v", eventsA, err)
		}
		eventsB, err := tq.ListDeployEventsForWorkspace(ctx, store.ListDeployEventsForWorkspaceParams{Name: "acme-b", Limit: 10})
		if err != nil || len(eventsB) != 0 {
			t.Errorf("events acme-b leaked = %+v, %v", eventsB, err)
		}

		// Write inside scope A succeeds (trigger derives workspace_id from env).
		created, err := tq.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: envA.ID, Kind: "redis", Name: "scoped-ok", Secret: "s",
		})
		if err != nil {
			t.Errorf("scoped insert into envA failed: %v", err)
		} else if created.WorkspaceID != wsA.ID {
			t.Errorf("scoped insert workspace_id = %v, want %v", created.WorkspaceID, wsA.ID)
		}
		if _, err := tq.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
			EnvironmentID: envA.ID, Key: "CACHE", Value: "redis",
		}); err != nil {
			t.Errorf("scoped variable insert failed: %v", err)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("scoped A callback: %v", err)
	}

	// Writes targeting workspace B from scope A are rejected by WITH CHECK; each
	// expected failure runs in its own scoped transaction because a policy
	// violation aborts the current transaction.
	if err := store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		_, err := tq.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: envB.ID, Kind: "redis", Name: "cross", Secret: "x",
		})
		return err
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Errorf("cross-workspace resource insert err = %v, want RLS violation", err)
	}
	if err := store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		_, err := tq.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
			EnvironmentID: envB.ID, Key: "CROSS", Value: "x",
		})
		return err
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Errorf("cross-workspace variable insert err = %v, want RLS violation", err)
	}
	if err := store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		_, err := tq.CreateDeploy(ctx, store.CreateDeployParams{
			AppID: envB.AppID, EnvironmentID: envB.ID, Sha: "cross", Image: "x",
		})
		return err
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "row-level security") {
		t.Errorf("cross-workspace deploy insert err = %v, want RLS violation", err)
	}
	// Cross-workspace delete matches zero rows and does not error.
	if err := store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		return tq.DeleteManagedResource(ctx, resB.ID)
	}); err != nil {
		t.Errorf("cross-workspace delete returned error: %v", err)
	}

	// 3. Scope is transaction-local: cleared after the transaction.
	if rows, err := rq.ListWorkspaces(ctx); err != nil || len(rows) != 0 {
		t.Errorf("post-scope ListWorkspaces = %d, %v (want 0, nil)", len(rows), err)
	}
	// Owner mode still sees both workspaces and B's untouched resource.
	all, err := q.ListWorkspaces(ctx)
	if err != nil || len(all) != 2 {
		t.Errorf("owner ListWorkspaces = %d, %v", len(all), err)
	}
	if rows, err := q.ListManagedResourcesForEnvironment(ctx, envB.ID); err != nil || len(rows) != 1 {
		t.Errorf("owner resources envB = %d, %v (cross-workspace delete must not affect it)", len(rows), err)
	}

	// 4. Callback error rolls back writes and clears scope.
	scopeErr := errors.New("boom")
	err = store.WithWorkspaceScope(ctx, rlsConn, wsA.ID, func(tq *store.Queries) error {
		if _, err := tq.CreateManagedResource(ctx, store.CreateManagedResourceParams{
			EnvironmentID: envA.ID, Kind: "s3", Name: "rolled-back", Secret: "x",
		}); err != nil {
			return err
		}
		return scopeErr
	})
	if !errors.Is(err, scopeErr) {
		t.Errorf("callback error = %v, want %v", err, scopeErr)
	}
	if rows, err := q.ListManagedResourcesForEnvironment(ctx, envA.ID); err != nil || len(rows) != 2 {
		t.Errorf("rolled-back insert persisted: %d rows, %v (want 2: postgres+redis)", len(rows), err)
	}
	if scope, err := rq.CurrentWorkspaceScope(ctx); err != nil || scope != "" {
		t.Errorf("scope after rollback = %q, %v", scope, err)
	}
}
