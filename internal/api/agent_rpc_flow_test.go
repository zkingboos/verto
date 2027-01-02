package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestAgentRPCFlowEndToEnd walks the outbound-only agent RPC path: the UI
// queues health/logs/secrets/cluster commands, a fake agent long-polls the
// claim endpoint and posts results, and the environment/pod/clusters pages
// render the snapshots (pod health + events, current and previous container
// logs, live secret names/keys without values, cluster nodes/workloads/events
// filtered to workspace namespaces).
func TestAgentRPCFlowEndToEnd(t *testing.T) {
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

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-rpc", Cluster: "rpc-cluster", BaseDomain: "*.rpc.example.com",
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
		AppID: app.ID, Name: "staging", Namespace: "acme-rpc-staging", Mode: "auto",
	}); err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	version := "v0.1.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "rpc-cluster", AgentTokenHash: deploy.HashToken("vt_rpc_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "other-cluster", AgentTokenHash: deploy.HashToken("vt_other_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed other agent: %v", err)
	}

	cfg := config.Config{Addr: ":0", DatabaseURL: connStr, Cluster: "rpc-cluster", DryRun: true, PollHold: 300 * time.Millisecond}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: t.TempDir()})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	agentCtx, cancelAgent := context.WithCancel(context.Background())
	t.Cleanup(cancelAgent)
	go runFakeRPCAgent(t, agentCtx, ts.URL, "vt_rpc_agent", "rpc-cluster")

	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	post := func(path string, form map[string]string) *http.Response {
		t.Helper()
		body, _ := json.Marshal(form)
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("POST %s status = %d, want 303", path, resp.StatusCode)
		}
		return resp
	}
	envPath := "/workspaces/acme-rpc/apps/backend/environments/staging"

	// 1. Environment health refresh via the agent.
	post(envPath+"/health/refresh", nil)
	page := getPage(t, ts.URL+envPath)
	envPage := requirePage(t, page, "EnvironmentPage")
	health := propJSON(t, envPage, "health")
	for _, want := range []string{
		"api-abc123", "Running", "1/1", "node-1", "Started container api",
	} {
		if !strings.Contains(health, want) {
			t.Errorf("environment health prop missing %q: %s", want, health)
		}
	}

	// 2. Pod page: current logs, then previous (crash) container logs.
	podPage := getPage(t, ts.URL+envPath+"/pods/api-abc123?container=api")
	pod := requirePage(t, podPage, "PodPage")
	podProps := propJSON(t, pod, "p")
	if !strings.Contains(podProps, "CURRENT LOG LINE") || !strings.Contains(podProps, `"Container":"api"`) ||
		!strings.Contains(podProps, `"Containers":["api"]`) {
		t.Errorf("pod page missing current logs: %s", podProps)
	}
	prevPage := getPage(t, ts.URL+envPath+"/pods/api-abc123?container=api&previous=1")
	prev := requirePage(t, prevPage, "PodPage")
	prevProps := propJSON(t, prev, "p")
	if !strings.Contains(prevProps, "PREVIOUS LOG LINE") || !strings.Contains(prevProps, `"Previous":true`) {
		t.Errorf("pod page missing previous logs: %s", prevProps)
	}
	followPage := getPage(t, ts.URL+envPath+"/pods/api-abc123?container=api&follow=1")
	follow := requirePage(t, followPage, "PodPage")
	if follow.Props["refresh"] != true || !strings.Contains(propJSON(t, follow, "p"), "CURRENT LOG LINE") ||
		!strings.Contains(propJSON(t, follow, "p"), `"Follow":true`) {
		t.Errorf("pod page missing follow refresh/current logs: %s", followPage)
	}

	// 3. Live secrets refresh via the agent (names/keys only).
	post(envPath+"/secrets/refresh", nil)
	page = getPage(t, ts.URL+envPath)
	envPage = requirePage(t, page, "EnvironmentPage")
	secrets := propJSON(t, envPage, "secrets")
	for _, want := range []string{"LiveItems", "stripe", "Opaque", "api_key"} {
		if !strings.Contains(secrets, want) {
			t.Errorf("environment secrets prop missing %q: %s", want, secrets)
		}
	}
	if strings.Contains(page, "super-secret-value") {
		t.Error("live secrets leaked a value")
	}

	// 4. Cluster snapshot: nodes shown; workloads/events only for workspace namespaces.
	post("/clusters/rpc-cluster/sync", nil)
	clusters := getPage(t, ts.URL+"/clusters")
	clustersPage := requirePage(t, clusters, "ClustersPage")
	agents := propJSON(t, clustersPage, "agents")
	for _, want := range []string{"node-1", "control-plane", "v1.30.0+k3s1", `"Kind":"Deployment"`, `"Name":"api"`, "acme-rpc-staging", "pulled image"} {
		if !strings.Contains(agents, want) {
			t.Errorf("clusters agents prop missing %q: %s", want, agents)
		}
	}
	for _, secret := range []string{"foreign app", "foreign event message", "other-ws-staging"} {
		if strings.Contains(clusters, secret) {
			t.Errorf("clusters page leaked another workspace's data %q", secret)
		}
	}

	// 5. Another cluster's agent cannot complete this cluster's command.
	cmd, err := srv.cmds.Enqueue(ctx, "rpc-cluster", agentrpc.KindCluster, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"result": map[string]any{"nodes": []any{}}})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/agent/commands/"+deploy.UUIDString(cmd.ID)+"/result", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer vt_other_agent")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-cluster result status = %d, want 403", resp.StatusCode)
	}
}

// runFakeRPCAgent long-polls the command claim endpoint and replies with
// deterministic kubectl-like results for the kinds the test exercises.
func runFakeRPCAgent(t *testing.T, ctx context.Context, baseURL, token, cluster string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	now := time.Now().UTC().Format(time.RFC3339)
	for {
		if ctx.Err() != nil {
			return
		}
		claimBody, _ := json.Marshal(map[string]string{"cluster": cluster})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/agent/commands/claim", bytes.NewReader(claimBody))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			continue
		}
		var cmd struct {
			ID      string          `json:"id"`
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		_ = json.NewDecoder(resp.Body).Decode(&cmd)
		resp.Body.Close()

		var result any
		switch cmd.Kind {
		case agentrpc.KindHealth:
			result = agentrpc.HealthResult{
				Pods: []agentrpc.PodInfo{{
					Name: "api-abc123", Phase: "Running", Ready: "1/1", Restarts: 2,
					Node: "node-1", IP: "10.0.0.5", Containers: []string{"api"}, CreatedAt: now,
				}},
				Deployments: []agentrpc.DeploymentInfo{{Name: "api", Ready: "1/1", Updated: 1, Available: 1}},
				Events: []agentrpc.EventInfo{{
					Type: "Normal", Reason: "Started", Object: "Pod/api-abc123",
					Message: "Started container api", When: now,
				}},
			}
		case agentrpc.KindLogs:
			var p agentrpc.LogsPayload
			_ = json.Unmarshal(cmd.Payload, &p)
			if p.Previous {
				result = agentrpc.LogsResult{Text: "PREVIOUS LOG LINE\n", Pod: p.Pod, Container: p.Container, Previous: true}
			} else {
				result = agentrpc.LogsResult{Text: "CURRENT LOG LINE\n", Pod: p.Pod, Container: p.Container}
			}
		case agentrpc.KindSecrets:
			result = agentrpc.SecretsResult{Secrets: []agentrpc.SecretInfo{{
				Name: "stripe", Type: "Opaque", Keys: []string{"api_key"}, CreatedAt: now,
			}}}
		case agentrpc.KindCluster:
			result = agentrpc.ClusterResult{
				Nodes: []agentrpc.NodeInfo{{
					Name: "node-1", Ready: true, Roles: "control-plane", Version: "v1.30.0+k3s1",
					CPU: "4", Memory: "8Gi", CreatedAt: now,
				}},
				Workloads: []agentrpc.WorkloadInfo{
					{Kind: "Deployment", Namespace: "acme-rpc-staging", Name: "api", Ready: "1/1", CreatedAt: now},
					{Kind: "Deployment", Namespace: "other-ws-staging", Name: "foreign app", Ready: "1/1", CreatedAt: now},
				},
				Events: []agentrpc.EventInfo{
					{Namespace: "acme-rpc-staging", Type: "Normal", Reason: "Pulled", Object: "Pod/api-abc123", Message: "pulled image", When: now},
					{Namespace: "other-ws-staging", Type: "Normal", Reason: "Pulled", Object: "Pod/foreign", Message: "foreign event message", When: now},
				},
			}
		default:
			result = map[string]any{}
		}
		resBytes, _ := json.Marshal(result)
		postBody, _ := json.Marshal(map[string]any{"result": json.RawMessage(resBytes)})
		resReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
			baseURL+"/api/agent/commands/"+cmd.ID+"/result", bytes.NewReader(postBody))
		if err != nil {
			return
		}
		resReq.Header.Set("Authorization", "Bearer "+token)
		resReq.Header.Set("Content-Type", "application/json")
		resResp, err := client.Do(resReq)
		if err == nil {
			resResp.Body.Close()
		}
	}
}
