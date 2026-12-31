package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/agent"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// Test-only tokens/cluster/recipe. The seed lives HERE (fixture), not in the binary.
const (
	testDeployToken = "vt_test_deploy_token"
	testAgentToken  = "vt_test_agent_token"
	testCluster     = "cluster-test"
	testRecipeRoot  = "../../deploy/example"
)

type testEvent struct {
	Stage  string
	Detail string
}

// TestDeployFlowEndToEnd boots a throwaway Postgres (testcontainers), seeds
// (fixture in this test), starts the central + a real agent (dry-run) and
// walks the full flow: POST /api/deploy -> queue -> agent (SKIP LOCKED) ->
// apply -> rollout -> done, with the event timeline.
func TestDeployFlowEndToEnd(t *testing.T) {
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		// initdb logs "ready" once and the final server again; waiting for both
		// avoids connecting during the initdb restart.
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres (testcontainers): %v", err)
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
	seedFixture(t, ctx, q)

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     testCluster,
		AgentToken:  testAgentToken,
		DryRun:      true,
		RecipeRoot:  testRecipeRoot,
		PollHold:    2 * time.Second,
	}

	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	cfg.CentralURL = ts.URL

	// agent real (dry-run) falando com a central de teste
	agentCtx, cancelAgent := context.WithCancel(ctx)
	defer cancelAgent()
	go func() { _ = agent.New(cfg).Run(agentCtx) }()

	deployID := postDeploy(t, ts.URL, testDeployToken, "staging", "testsha001")

	state, events := waitForState(t, ts.URL, deployID, 30*time.Second)
	if state != deploy.StateDone {
		t.Fatalf("deploy did not reach done: state=%q events=%v", state, events)
	}
	for _, e := range events {
		t.Logf("event: %s — %s", e.Stage, e.Detail)
	}
	if !hasStage(events, deploy.StateDone) {
		t.Errorf("timeline missing stage %q", deploy.StateDone)
	}

	// UI smoke: the server-rendered pages show the seeded data and the deploy.
	checkUIPage(t, ts.URL, "/", "acme-test")
	checkUIPage(t, ts.URL, "/clusters", "cluster-test")
	checkUIPage(t, ts.URL, "/workspaces/acme-test", "backend")
	checkUIPage(t, ts.URL, "/workspaces/acme-test/apps/backend", "staging")
	checkUIPage(t, ts.URL, "/workspaces/acme-test/apps/backend/environments/staging", "testsha001"[:8])
	checkUIPage(t, ts.URL, "/deploys/"+deployID, "done")
}

// checkUIPage fetches a UI page and asserts it renders with HTTP 200 and
// contains the expected fragment.
func checkUIPage(t *testing.T, baseURL, path, want string) {
	t.Helper()
	resp, err := http.Get(baseURL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d, expected 200", path, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !strings.Contains(string(body), want) {
		t.Errorf("GET %s: page does not contain %q", path, want)
	}
}

// seedFixture creates the test workspace/app/environment/tokens. Fixture data
// lives only here — the production binary carries no example data.
func seedFixture(t *testing.T, ctx context.Context, q *store.Queries) {
	t.Helper()

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-test", Cluster: testCluster, BaseDomain: "*.test.example.com",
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
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-test-staging", Mode: "auto",
	}); err != nil {
		t.Fatalf("seed staging: %v", err)
	}
	// zero environment_id => token is valid for all of the app's environments.
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken(testDeployToken), EnvironmentID: pgtype.UUID{},
	}); err != nil {
		t.Fatalf("seed deploy token: %v", err)
	}
	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: testCluster, AgentTokenHash: deploy.HashToken(testAgentToken), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
}

func postDeploy(t *testing.T, baseURL, token, env, sha string) string {
	t.Helper()
	body := map[string]string{
		"env": env, "sha": sha,
		"image": "registry.example.com/acme/backend", "actor": "test",
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/deploy", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST deploy: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST deploy: status %d, expected 202", resp.StatusCode)
	}
	var out struct {
		DeployID string `json:"deploy_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode POST deploy: %v", err)
	}
	if out.DeployID == "" {
		t.Fatal("POST deploy without deploy_id")
	}
	return out.DeployID
}

func waitForState(t *testing.T, baseURL, deployID string, timeout time.Duration) (string, []testEvent) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var state string
	var events []testEvent
	for time.Now().Before(deadline) {
		state, events = getDeploy(t, baseURL, deployID)
		if state == deploy.StateDone || state == deploy.StateFailed {
			return state, events
		}
		time.Sleep(300 * time.Millisecond)
	}
	return state, events
}

func getDeploy(t *testing.T, baseURL, deployID string) (string, []testEvent) {
	t.Helper()
	resp, err := http.Get(baseURL + "/api/deploy/" + deployID)
	if err != nil {
		t.Fatalf("GET deploy: %v", err)
	}
	defer resp.Body.Close()

	var out struct {
		State  string `json:"state"`
		Events []struct {
			Stage  string `json:"stage"`
			Detail string `json:"detail"`
		} `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode deploy: %v", err)
	}
	events := make([]testEvent, 0, len(out.Events))
	for _, e := range out.Events {
		events = append(events, testEvent{Stage: e.Stage, Detail: e.Detail})
	}
	return out.State, events
}

func hasStage(events []testEvent, stage string) bool {
	for _, e := range events {
		if e.Stage == stage {
			return true
		}
	}
	return false
}
