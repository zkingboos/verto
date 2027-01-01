package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
)

func installFakeKubectl(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "kubectl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestAgentHealthParsesPodsDeploymentsEvents(t *testing.T) {
	installFakeKubectl(t, `
case "$*" in
  *"get pods"*)
    cat <<'JSON'
{"items":[
 {"metadata":{"name":"api-1","creationTimestamp":"2027-01-01T00:00:00Z"},
  "spec":{"nodeName":"node-1","containers":[{"name":"api"},{"name":"sidecar"}]},
  "status":{"phase":"Running","podIP":"10.0.0.5","containerStatuses":[
    {"name":"api","ready":true,"restartCount":2},
    {"name":"sidecar","ready":false,"restartCount":1}]}}
]}
JSON
    ;;
  *"get deployments"*)
    cat <<'JSON'
{"items":[{"metadata":{"name":"api"},"spec":{"replicas":2},
 "status":{"readyReplicas":1,"updatedReplicas":2,"availableReplicas":1}}]}
JSON
    ;;
  *"get events"*)
    cat <<'JSON'
{"items":[{"metadata":{"namespace":"acme-staging","creationTimestamp":"2027-01-01T00:00:00Z"},
 "involvedObject":{"kind":"Pod","name":"api-1"},"type":"Warning","reason":"BackOff",
 "message":"Back-off restarting container","lastTimestamp":"2027-01-01T00:05:00Z"}]}
JSON
    ;;
esac
`)
	a := New(config.Config{Cluster: "dev"})
	res, err := a.health(context.Background(), "acme-staging")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	if len(res.Pods) != 1 {
		t.Fatalf("pods = %+v", res.Pods)
	}
	p := res.Pods[0]
	if p.Name != "api-1" || p.Ready != "1/2" || p.Restarts != 3 || p.Node != "node-1" || p.IP != "10.0.0.5" {
		t.Errorf("pod = %+v", p)
	}
	if len(p.Containers) != 2 || p.Containers[0] != "api" {
		t.Errorf("containers = %v", p.Containers)
	}
	if len(res.Deployments) != 1 || res.Deployments[0].Ready != "1/2" || res.Deployments[0].Updated != 2 {
		t.Errorf("deployments = %+v", res.Deployments)
	}
	if len(res.Events) != 1 || res.Events[0].Reason != "BackOff" || res.Events[0].Object != "Pod/api-1" {
		t.Errorf("events = %+v", res.Events)
	}
}

func TestAgentLogsPassesContainerPreviousAndTail(t *testing.T) {
	installFakeKubectl(t, `
case "$*" in
  *"--previous"*) echo "previous crash logs ($*)" ;;
  *) echo "current logs ($*)" ;;
esac
`)
	a := New(config.Config{Cluster: "dev"})
	out, err := a.logs(context.Background(), agentrpc.LogsPayload{
		Namespace: "acme-staging", Pod: "api-1", Container: "api", Previous: true, TailLines: 50,
	})
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	if !strings.Contains(out.Text, "previous crash logs") || !strings.Contains(out.Text, "-c api") ||
		!strings.Contains(out.Text, "--tail=50") || !out.Previous || out.Container != "api" {
		t.Errorf("logs result = %+v", out)
	}
}

func TestAgentClusterInfoAndSecrets(t *testing.T) {
	installFakeKubectl(t, `
case "$*" in
  *"get nodes"*)
    cat <<'JSON'
{"items":[{"metadata":{"name":"node-1","creationTimestamp":"2027-01-01T00:00:00Z",
 "labels":{"node-role.kubernetes.io/control-plane":"true"}},
 "status":{"conditions":[{"type":"Ready","status":"True"}],
 "nodeInfo":{"kubeletVersion":"v1.30.0+k3s1"},"capacity":{"cpu":"4","memory":"8123456Ki"}}}]}
JSON
    ;;
  *"get deployments"*)
    cat <<'JSON'
{"items":[
 {"metadata":{"namespace":"acme-staging","name":"api","creationTimestamp":"2027-01-01T00:00:00Z"},
  "spec":{"replicas":3},"status":{"readyReplicas":2}},
 {"metadata":{"namespace":"other-ns","name":"other","creationTimestamp":"2027-01-01T00:00:00Z"},
  "spec":{"replicas":1},"status":{"readyReplicas":1}}]}
JSON
    ;;
  *"get events"*)
    cat <<'JSON'
{"items":[{"metadata":{"namespace":"acme-staging"},"involvedObject":{"kind":"Pod","name":"api-1"},
 "type":"Normal","reason":"Pulled","message":"pulled","eventTime":"2027-01-01T00:01:00Z"}]}
JSON
    ;;
  *"get secrets"*)
    cat <<'JSON'
{"items":[
 {"metadata":{"name":"verto-managed","creationTimestamp":"2027-01-01T00:00:00Z"},"type":"Opaque",
  "data":{"REDIS_URL":"cmVkaXM6Ly8=","DATABASE_URL":"cG9zdGdyZXM6Ly8="}},
 {"metadata":{"name":"default-token-abc","creationTimestamp":"2027-01-01T00:00:00Z"},
  "type":"kubernetes.io/service-account-token","data":{"token":"eA=="}}]}
JSON
    ;;
esac
`)
	a := New(config.Config{Cluster: "dev"})
	cluster, err := a.clusterInfo(context.Background())
	if err != nil {
		t.Fatalf("clusterInfo: %v", err)
	}
	if len(cluster.Nodes) != 1 || !cluster.Nodes[0].Ready || cluster.Nodes[0].Roles != "control-plane" || cluster.Nodes[0].Version != "v1.30.0+k3s1" {
		t.Errorf("nodes = %+v", cluster.Nodes)
	}
	if len(cluster.Workloads) != 2 || cluster.Workloads[0].Ready != "2/3" {
		t.Errorf("workloads = %+v", cluster.Workloads)
	}
	if len(cluster.Events) != 1 || cluster.Events[0].Namespace != "acme-staging" {
		t.Errorf("events = %+v", cluster.Events)
	}

	sec, err := a.secrets(context.Background(), "acme-staging")
	if err != nil {
		t.Fatalf("secrets: %v", err)
	}
	if len(sec.Secrets) != 1 {
		t.Fatalf("secrets = %+v (service-account token should be filtered)", sec.Secrets)
	}
	if sec.Secrets[0].Name != "verto-managed" || strings.Join(sec.Secrets[0].Keys, ",") != "DATABASE_URL,REDIS_URL" {
		t.Errorf("secret = %+v", sec.Secrets[0])
	}
	raw, _ := json.Marshal(sec)
	if strings.Contains(string(raw), "cG9zdGdyZXM6Ly8=") || strings.Contains(string(raw), "redis://") {
		t.Errorf("secrets result leaked values: %s", raw)
	}
}

func TestAgentExecuteCommandDryRun(t *testing.T) {
	a := New(config.Config{Cluster: "dev", DryRun: true})
	for _, kind := range []string{agentrpc.KindHealth, agentrpc.KindLogs, agentrpc.KindCluster, agentrpc.KindSecrets} {
		var payload any
		switch kind {
		case agentrpc.KindHealth:
			payload = agentrpc.HealthPayload{Namespace: "acme-staging"}
		case agentrpc.KindLogs:
			payload = agentrpc.LogsPayload{Namespace: "acme-staging", Pod: "api-1"}
		case agentrpc.KindSecrets:
			payload = agentrpc.SecretsPayload{Namespace: "acme-staging"}
		}
		raw, _ := json.Marshal(payload)
		if _, err := a.executeCommand(context.Background(), rpcCommand{Kind: kind, Payload: raw}); err != nil {
			t.Errorf("%s dry-run: %v", kind, err)
		}
	}
}
