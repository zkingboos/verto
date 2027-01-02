package api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestSecretsInventoryFlowEndToEnd checks that the environment panel lists the
// recipe's Secret and SealedSecret names and keys without ever exposing their
// values, shows the Verto-injected keys, and links the latest deployed commit.
func TestSecretsInventoryFlowEndToEnd(t *testing.T) {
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
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeRoot, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `apiVersion: v1
kind: Secret
metadata:
  name: stripe
stringData:
  api_key: super-secret-plain-value
---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: db-creds
spec:
  encryptedData:
    password: encrypted-sealed-blob
    username: encrypted-user-blob
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
`
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy", "app.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-secrets", Cluster: "secrets-cluster", BaseDomain: "*.secrets.example.com",
	})
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "backend", Repo: "example/backend",
		RecipePath: "deploy.yaml", Image: "registry.example.com/acme/backend",
	})
	if err != nil {
		t.Fatalf("seed app: %v", err)
	}
	env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-secrets-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	if _, err := q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID: app.ID, EnvironmentID: env.ID, Sha: sha, Image: "registry.example.com/acme/backend",
	}); err != nil {
		t.Fatalf("seed deploy: %v", err)
	}
	if _, err := q.UpsertEnvironmentVariable(ctx, store.UpsertEnvironmentVariableParams{
		EnvironmentID: env.ID, Key: "LOG_LEVEL", Value: "info",
	}); err != nil {
		t.Fatalf("seed variable: %v", err)
	}

	cfg := config.Config{Addr: ":0", DatabaseURL: connStr, Cluster: "secrets-cluster", DryRun: true, RecipeRoot: recipeRoot, PollHold: 2 * time.Second}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: recipeRoot})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	body := getPage(t, ts.URL+"/workspaces/acme-secrets/apps/backend/environments/staging")
	envPage := requirePage(t, body, "EnvironmentPage")
	type secretItem struct {
		Kind string
		Name string
		Keys string
	}
	secrets := decodeProp[struct {
		Items        []secretItem
		InjectedKeys []string
		CommitURL    string
	}](t, envPage, "secrets")
	items := map[string]secretItem{}
	for _, it := range secrets.Items {
		items[it.Name] = it
	}
	if it, ok := items["stripe"]; !ok || it.Kind != "Secret" || it.Keys != "api_key" {
		t.Errorf("stripe secret item = %+v, ok=%v", it, ok)
	}
	if it, ok := items["db-creds"]; !ok || it.Kind != "SealedSecret" || it.Keys != "password, username" {
		t.Errorf("db-creds secret item = %+v, ok=%v", it, ok)
	}
	injected := map[string]bool{}
	for _, k := range secrets.InjectedKeys {
		injected[k] = true
	}
	if !injected["LOG_LEVEL"] {
		t.Errorf("injected keys = %v, want LOG_LEVEL", secrets.InjectedKeys)
	}
	wantCommit := "https://github.com/example/backend/commit/" + sha
	if secrets.CommitURL != wantCommit {
		t.Errorf("commit url = %q, want %q", secrets.CommitURL, wantCommit)
	}
	for _, secret := range []string{"super-secret-plain-value", "encrypted-sealed-blob", "encrypted-user-blob"} {
		if strings.Contains(body, secret) {
			t.Errorf("environment page leaked secret content %q", secret)
		}
	}
}
