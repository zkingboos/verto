package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/services"
	"github.com/zkingboos/verto/internal/store"
)

// TestLayeredServicesAndInClusterProvisioningEndToEnd verifies the 2-layer
// service provider model end-to-end:
//  1. CRUD + secret masking for External (all / all_excluding / only) and
//     In-Cluster service providers (and rejection of credentials on in-cluster).
//  2. RLS defense-in-depth: restricted verto_tenant role cannot read
//     service_providers.
//  3. Issue #37 in-cluster agent provisioning & deprovisioning via outbound
//     agent RPC (central never stores in-cluster data-plane admin credentials).
//  4. Container registry targeting (all_excluding) for both on-demand
//     sync_registry_secret commands and deploy-time imagePullSecrets wiring.
//  5. Monitoring provider resolution (in-cluster override > external > env)
//     serving PromQL metrics on the environment page.
func TestLayeredServicesAndInClusterProvisioningEndToEnd(t *testing.T) {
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

	// Seed two clusters + agents.
	ver := "v0.1.0"
	for _, c := range []struct{ name, tok string }{
		{"cluster-a", "vt_agent_a"},
		{"cluster-b", "vt_agent_b"},
	} {
		if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
			Cluster: c.name, AgentTokenHash: deploy.HashToken(c.tok), Version: &ver,
		}); err != nil {
			t.Fatalf("seed agent %s: %v", c.name, err)
		}
	}

	// Seed workspace + app on cluster-a and cluster-b.
	wsA, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-a", Cluster: "cluster-a", BaseDomain: "*.acme.example.com",
	})
	if err != nil {
		t.Fatalf("seed wsA: %v", err)
	}
	appA, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: wsA.ID, Name: "api", Repo: "acme/api",
		RecipePath: "deploy.yaml", Image: "registry.acme.example.com/acme/api",
	})
	if err != nil {
		t.Fatalf("seed appA: %v", err)
	}
	wsB, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-b", Cluster: "cluster-b", BaseDomain: "*.acme.example.com",
	})
	if err != nil {
		t.Fatalf("seed wsB: %v", err)
	}
	appB, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: wsB.ID, Name: "api", Repo: "acme/api",
		RecipePath: "deploy.yaml", Image: "registry.acme.example.com/acme/api",
	})
	if err != nil {
		t.Fatalf("seed appB: %v", err)
	}
	envB, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: appB.ID, Name: "prod", Namespace: "acme-b-prod", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed envB: %v", err)
	}

	// Write a minimal recipe for deploy-time registry pull secret verification.
	recipeDir := t.TempDir()
	deployManifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
spec:
  template:
    spec:
      containers:
        - name: api
          image: registry.acme.example.com/acme/api:latest
`
	if err := os.WriteFile(filepath.Join(recipeDir, "deploy.yaml"), []byte(deployManifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake PromQL server for cluster-a in-cluster metrics override.
	var metricsHitCount int
	var mu sync.Mutex
	fakeProm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		metricsHitCount++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1700000000,"1.5"],[1700000030,"2.0"]]}]}}`))
	}))
	t.Cleanup(fakeProm.Close)

	cfg := config.Config{Addr: ":0", DatabaseURL: connStr, Cluster: "cluster-a", DryRun: true, PollHold: 300 * time.Millisecond}
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: recipeDir})
	srv.prov.WithRPCTimeout(5 * time.Second)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	postForm := func(path string, vals url.Values) *http.Response {
		t.Helper()
		resp, err := noRedirect.PostForm(ts.URL+path, vals)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}

	// 1. Create an external registry targeting all clusters EXCEPT cluster-b.
	regSecret := "super-secret-registry-token-999"
	resp := postForm("/settings/services", url.Values{
		"name":            {"acme-registry"},
		"kind":            {services.KindRegistry},
		"scope":           {services.ScopeExternal},
		"target_mode":     {services.TargetAllExcluding},
		"target_clusters": {"cluster-b"},
		"endpoint":        {"registry.acme.example.com"},
		"username":        {"robot-pull"},
		"password":        {regSecret},
		"secret_name":     {"verto-reg-acme"},
		"namespace":       {"acme-a-staging"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create external registry status = %d, want 303", resp.StatusCode)
	}

	// 2. Create an in-cluster Postgres provider for cluster-a (no credentials in central).
	resp = postForm("/settings/services", url.Values{
		"name":         {"cluster-a-pg"},
		"kind":         {services.KindPostgres},
		"scope":        {services.ScopeInCluster},
		"cluster_name": {"cluster-a"},
		"endpoint":     {"postgres.verto-services.svc.cluster.local:5432"},
		"secret_ref":   {"verto-services/verto-postgres-admin"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create in-cluster pg status = %d, want 303", resp.StatusCode)
	}

	// 3. Create an in-cluster metrics provider for cluster-a pointing at fakeProm.
	resp = postForm("/settings/services", url.Values{
		"name":         {"cluster-a-metrics"},
		"kind":         {services.KindMonitoringMetrics},
		"scope":        {services.ScopeInCluster},
		"cluster_name": {"cluster-a"},
		"endpoint":     {fakeProm.URL},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create in-cluster metrics status = %d, want 303", resp.StatusCode)
	}

	// 4. Verify secret masking across /api/services/providers and /settings/services and /clusters.
	for _, path := range []string{"/api/services/providers", "/settings/services", "/clusters"} {
		r, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, r.StatusCode)
		}
		if strings.Contains(string(body), regSecret) {
			t.Fatalf("GET %s leaked raw registry secret!", path)
		}
	}

	// 5. Verify DB CHECK constraint rejects storing credentials on in_cluster providers.
	_, err = q.CreateServiceProvider(ctx, store.CreateServiceProviderParams{
		Name:           "bad-incluster",
		Kind:           services.KindPostgres,
		Scope:          services.ScopeInCluster,
		ClusterName:    "cluster-a",
		TargetMode:     services.TargetOnly,
		TargetClusters: []string{},
		Endpoint:       "postgres.verto-services.svc.cluster.local:5432",
		Column9:        []byte(`{"admin_dsn":"postgres://admin:leak@host/db"}`),
		Column10:       []byte(`{}`),
		Enabled:        true,
	})
	if err == nil {
		t.Fatal("expected DB check constraint error when inserting credentials_json on in_cluster provider")
	}

	// 6. Verify RLS defense-in-depth: restricted verto_tenant role cannot read service_providers.
	if _, err := pool.Exec(ctx, `CREATE ROLE verto_sp_test LOGIN PASSWORD 'test'; GRANT verto_tenant TO verto_sp_test;`); err != nil {
		t.Fatalf("create restricted role: %v", err)
	}
	u, err := url.Parse(connStr)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("verto_sp_test", "test")
	tenantPool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatalf("tenant pool: %v", err)
	}
	t.Cleanup(tenantPool.Close)
	if _, err := store.New(tenantPool).ListServiceProviders(ctx); err == nil {
		t.Fatal("expected restricted verto_tenant role to be denied access to service_providers")
	}

	// 7. Start a fake agent on cluster-a that handles provision, deprovision,
	//    and sync_registry_secret commands.
	var syncedSecrets []agentrpc.SyncRegistrySecretPayload
	var provisioned []agentrpc.ProvisionPayload
	var deprovisioned []agentrpc.DeprovisionPayload
	var cmdMu sync.Mutex

	agentCtx, cancelAgent := context.WithCancel(ctx)
	t.Cleanup(cancelAgent)
	go func() {
		httpClient := &http.Client{Timeout: 5 * time.Second}
		for agentCtx.Err() == nil {
			body, _ := json.Marshal(map[string]string{"cluster": "cluster-a"})
			req, _ := http.NewRequestWithContext(agentCtx, http.MethodPost, ts.URL+"/api/agent/commands/claim", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer vt_agent_a")
			req.Header.Set("Content-Type", "application/json")
			resp, err := httpClient.Do(req)
			if err != nil {
				continue
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				continue
			}
			var cmd struct {
				ID      string          `json:"id"`
				Kind    string          `json:"kind"`
				Payload json.RawMessage `json:"payload"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&cmd)
			resp.Body.Close()

			var resObj any
			switch cmd.Kind {
			case agentrpc.KindProvision:
				var p agentrpc.ProvisionPayload
				_ = json.Unmarshal(cmd.Payload, &p)
				cmdMu.Lock()
				provisioned = append(provisioned, p)
				cmdMu.Unlock()
				resObj = agentrpc.ProvisionResult{
					Kind:   p.Kind,
					Name:   p.Name,
					Secret: p.Secret,
					Ref:    p.Endpoint,
				}
			case agentrpc.KindDeprovision:
				var p agentrpc.DeprovisionPayload
				_ = json.Unmarshal(cmd.Payload, &p)
				cmdMu.Lock()
				deprovisioned = append(deprovisioned, p)
				cmdMu.Unlock()
				resObj = agentrpc.DeprovisionResult{Deleted: true}
			case agentrpc.KindSyncRegistrySecret:
				var p agentrpc.SyncRegistrySecretPayload
				_ = json.Unmarshal(cmd.Payload, &p)
				cmdMu.Lock()
				syncedSecrets = append(syncedSecrets, p)
				cmdMu.Unlock()
				resObj = agentrpc.SyncRegistrySecretResult{
					Namespace: p.Namespace, SecretName: p.SecretName, RegistryURL: p.RegistryURL, Synced: true,
				}
			}
			rawRes, _ := json.Marshal(resObj)
			completeBody, _ := json.Marshal(map[string]any{"result": json.RawMessage(rawRes)})
			creq, _ := http.NewRequestWithContext(agentCtx, http.MethodPost, ts.URL+"/api/agent/commands/"+cmd.ID+"/result", bytes.NewReader(completeBody))
			creq.Header.Set("Authorization", "Bearer vt_agent_a")
			creq.Header.Set("Content-Type", "application/json")
			if cresp, err := httpClient.Do(creq); err == nil {
				cresp.Body.Close()
			}
		}
	}()

	// 8. Creating an environment on cluster-a triggers in-cluster agent provisioning.
	resp = postForm("/workspaces/acme-a/apps/api/environments", url.Values{
		"name":      {"staging"},
		"mode":      {"auto"},
		"namespace": {"acme-a-staging"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create environment status = %d, want 303", resp.StatusCode)
	}

	envA, err := q.GetEnvironmentByName(ctx, store.GetEnvironmentByNameParams{AppID: appA.ID, Name: "staging"})
	if err != nil {
		t.Fatalf("load envA: %v", err)
	}
	resources, err := q.ListManagedResourcesForEnvironment(ctx, envA.ID)
	if err != nil {
		t.Fatalf("list managed resources: %v", err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected 1 in-cluster managed resource, got %d", len(resources))
	}
	if resources[0].Kind != "postgres" || resources[0].ProviderScope != services.ScopeInCluster || resources[0].ProviderName != "cluster-a-pg" {
		t.Fatalf("unexpected managed resource metadata: %+v", resources[0])
	}
	if resources[0].Ref != "postgres.verto-services.svc.cluster.local:5432" {
		t.Fatalf("managed resource Ref = %q, want ClusterIP endpoint", resources[0].Ref)
	}
	cmdMu.Lock()
	if len(provisioned) != 1 || provisioned[0].SecretRef != "verto-services/verto-postgres-admin" {
		t.Fatalf("unexpected agent provision payloads: %+v", provisioned)
	}
	cmdMu.Unlock()

	// 9. Verify /workspaces/acme-a/shared renders the In-Cluster layer & provider name.
	sharedResp, err := http.Get(ts.URL + "/workspaces/acme-a/shared")
	if err != nil {
		t.Fatalf("GET /workspaces/acme-a/shared: %v", err)
	}
	sharedBody, _ := io.ReadAll(sharedResp.Body)
	sharedResp.Body.Close()
	if !strings.Contains(string(sharedBody), "cluster-a-pg") || !strings.Contains(string(sharedBody), "in_cluster") {
		t.Fatalf("/workspaces/acme-a/shared missing in_cluster provider info")
	}

	// 10. Verify monitoring provider resolution on cluster-a environment page hits fakeProm.
	envResp, err := http.Get(ts.URL + "/workspaces/acme-a/apps/api/environments/staging")
	if err != nil {
		t.Fatalf("GET environment page: %v", err)
	}
	envResp.Body.Close()
	mu.Lock()
	hits := metricsHitCount
	mu.Unlock()
	if hits == 0 {
		t.Fatal("expected environment page on cluster-a to query cluster-a-metrics PromQL provider")
	}

	// 11. Trigger registry sync: should enqueue sync_registry_secret ONLY on cluster-a (cluster-b is excluded).
	regRow, err := q.GetServiceProviderByName(ctx, "acme-registry")
	if err != nil {
		t.Fatalf("get acme-registry: %v", err)
	}
	resp = postForm("/settings/services/"+deploy.UUIDString(regRow.ID)+"/sync", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sync registry status = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); !strings.Contains(loc, "synced=cluster-a") || strings.Contains(loc, "cluster-b") {
		t.Fatalf("unexpected sync redirect location: %q", loc)
	}

	// Wait briefly for agent-a to process the sync_registry_secret command.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cmdMu.Lock()
		n := len(syncedSecrets)
		cmdMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cmdMu.Lock()
	if len(syncedSecrets) != 1 || syncedSecrets[0].SecretName != "verto-reg-acme" {
		t.Fatalf("expected agent-a to receive sync_registry_secret, got %+v", syncedSecrets)
	}
	cmdMu.Unlock()

	// 12. Verify deploy-time registry pull secret injection respects cluster targeting:
	//     cluster-a gets verto-reg-acme Secret + imagePullSecrets; cluster-b does NOT.
	if _, err := q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID: appA.ID, EnvironmentID: envA.ID, Sha: "1111111111111111111111111111111111111111", Image: "registry.acme.example.com/acme/api",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateDeploy(ctx, store.CreateDeployParams{
		AppID: appB.ID, EnvironmentID: envB.ID, Sha: "2222222222222222222222222222222222222222", Image: "registry.acme.example.com/acme/api",
	}); err != nil {
		t.Fatal(err)
	}

	pollJob := func(cluster, tok string) deploy.Job {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"cluster": cluster})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/agent/poll", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("poll %s: %v", cluster, err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("poll %s status = %d, want 200", cluster, r.StatusCode)
		}
		var job deploy.Job
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			t.Fatalf("decode job %s: %v", cluster, err)
		}
		return job
	}

	jobA := pollJob("cluster-a", "vt_agent_a")
	jobB := pollJob("cluster-b", "vt_agent_b")

	hasRegSecretA, hasPullRefA := false, false
	for _, m := range jobA.Manifests {
		if strings.Contains(m.Content, "kubernetes.io/dockerconfigjson") && strings.Contains(m.Content, "verto-reg-acme") {
			hasRegSecretA = true
		}
		if strings.Contains(m.Content, "imagePullSecrets") && strings.Contains(m.Content, "verto-reg-acme") {
			hasPullRefA = true
		}
	}
	if !hasRegSecretA || !hasPullRefA {
		t.Fatalf("expected cluster-a deploy job to include dockerconfigjson secret and imagePullSecrets (secret=%v, ref=%v)", hasRegSecretA, hasPullRefA)
	}
	for _, m := range jobB.Manifests {
		if strings.Contains(m.Content, "verto-reg-acme") {
			t.Fatalf("cluster-b is excluded from acme-registry, should not receive verto-reg-acme:\n%s", m.Content)
		}
	}

	// 13. Removing envA triggers in-cluster deprovision via agent RPC.
	resp = postForm("/workspaces/acme-a/apps/api/environments/staging/delete", url.Values{"confirm": {"staging"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete environment status = %d, want 303", resp.StatusCode)
	}
	cmdMu.Lock()
	if len(deprovisioned) != 1 || deprovisioned[0].Kind != "postgres" {
		t.Fatalf("expected agent-a to receive deprovision command, got %+v", deprovisioned)
	}
	cmdMu.Unlock()

	// 14. Security & state regressions:
	//     - Invalid namespace in registry sync is rejected (400).
	//     - Disabling a provider and then editing it preserves enabled=false.
	//     - Syncing a disabled registry provider is rejected (400).
	regID := deploy.UUIDString(regRow.ID)
	resp = postForm("/settings/services/"+regID+"/sync", url.Values{"namespace": {"--all-namespaces"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("sync with invalid namespace status = %d, want 400", resp.StatusCode)
	}

	resp = postForm("/settings/services/"+regID+"/toggle", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("toggle disable status = %d, want 303", resp.StatusCode)
	}
	resp = postForm("/settings/services/"+regID, url.Values{
		"name":            {"acme-registry"},
		"kind":            {services.KindRegistry},
		"scope":           {services.ScopeExternal},
		"target_mode":     {services.TargetAllExcluding},
		"target_clusters": {"cluster-b"},
		"endpoint":        {"registry.acme.example.com"},
		"username":        {"robot-pull"},
		"secret_name":     {"verto-reg-acme"},
		"namespace":       {"acme-a-staging"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit disabled provider status = %d, want 303", resp.StatusCode)
	}
	reloaded, err := q.GetServiceProvider(ctx, regRow.ID)
	if err != nil {
		t.Fatalf("reload registry provider: %v", err)
	}
	if reloaded.Enabled {
		t.Fatal("editing a disabled provider must preserve enabled=false, but it was re-enabled")
	}

	resp = postForm("/settings/services/"+regID+"/sync", url.Values{"namespace": {"acme-a-staging"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("syncing a disabled registry provider status = %d, want 400", resp.StatusCode)
	}
}
