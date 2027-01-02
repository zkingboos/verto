package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
)

func TestExecuteProvisionAndRegistryCommandsDryRun(t *testing.T) {
	ag := New(config.Config{Cluster: "cluster-a", DryRun: true})

	provPayload, _ := json.Marshal(agentrpc.ProvisionPayload{
		Kind:      "postgres",
		Workspace: "acme",
		App:       "api",
		Env:       "staging",
		Name:      "acme_api_staging",
		Secret:    "generated-pass",
		Endpoint:  "postgres.verto-services.svc.cluster.local:5432",
		SecretRef: "verto-services/verto-postgres-admin",
	})
	res, err := ag.executeCommand(context.Background(), rpcCommand{
		ID:      "cmd-1",
		Kind:    agentrpc.KindProvision,
		Payload: provPayload,
	})
	if err != nil {
		t.Fatalf("provision executeCommand: %v", err)
	}
	pr, ok := res.(agentrpc.ProvisionResult)
	if !ok {
		t.Fatalf("unexpected result type %T", res)
	}
	if pr.Name != "acme_api_staging" || pr.Ref != "postgres.verto-services.svc.cluster.local:5432" || pr.Secret != "generated-pass" {
		t.Fatalf("unexpected provision result: %+v", pr)
	}

	deprovPayload, _ := json.Marshal(agentrpc.DeprovisionPayload{
		Kind: "postgres",
		Name: "acme_api_staging",
	})
	dres, err := ag.executeCommand(context.Background(), rpcCommand{
		ID:      "cmd-2",
		Kind:    agentrpc.KindDeprovision,
		Payload: deprovPayload,
	})
	if err != nil {
		t.Fatalf("deprovision executeCommand: %v", err)
	}
	dr, ok := dres.(agentrpc.DeprovisionResult)
	if !ok || !dr.Deleted {
		t.Fatalf("unexpected deprovision result: %+v", dres)
	}

	regPayload, _ := json.Marshal(agentrpc.SyncRegistrySecretPayload{
		Namespace:   "acme-staging",
		SecretName:  "verto-registry-acme",
		RegistryURL: "registry.acme.example.com",
		Username:    "robot-pull",
		Password:    "tok_example",
	})
	rres, err := ag.executeCommand(context.Background(), rpcCommand{
		ID:      "cmd-3",
		Kind:    agentrpc.KindSyncRegistrySecret,
		Payload: regPayload,
	})
	if err != nil {
		t.Fatalf("sync_registry_secret executeCommand: %v", err)
	}
	rr, ok := rres.(agentrpc.SyncRegistrySecretResult)
	if !ok || !rr.Synced || rr.SecretName != "verto-registry-acme" {
		t.Fatalf("unexpected sync result: %+v", rres)
	}
}

func TestAgentSecurityRejections(t *testing.T) {
	ag := New(config.Config{
		Cluster:                "cluster-a",
		DryRun:                 true,
		AgentServicesNamespace: "verto-services",
	})

	// 1. SQL injection in postgres provision / deprovision rejected at agent boundary.
	badPG, _ := json.Marshal(agentrpc.ProvisionPayload{
		Kind:      "postgres",
		Name:      `acme"; DROP TABLE users; --`,
		Secret:    "validpass",
		SecretRef: "verto-services/verto-postgres-admin",
	})
	if _, err := ag.executeCommand(context.Background(), rpcCommand{ID: "bad-pg", Kind: agentrpc.KindProvision, Payload: badPG}); err == nil {
		t.Fatal("expected agent to reject SQL injection in postgres provision name")
	}

	// 2. Redis ACL injection rejected at agent boundary.
	badRedis, _ := json.Marshal(agentrpc.ProvisionPayload{
		Kind:      "redis",
		Name:      "user +@all ~*",
		Secret:    "validpass",
		SecretRef: "verto-services/verto-redis-admin",
	})
	if _, err := ag.executeCommand(context.Background(), rpcCommand{ID: "bad-redis", Kind: agentrpc.KindProvision, Payload: badRedis}); err == nil {
		t.Fatal("expected agent to reject Redis ACL injection in provision name")
	}

	// 3. Cross-namespace secret_ref exfiltration rejected (kube-system, default, flag-like).
	for _, ref := range []string{
		"kube-system/bootstrap-token",
		"default/other-secret",
		"--all-namespaces",
		"verto-services/--output=yaml",
		"verto-services/a/b",
	} {
		p, _ := json.Marshal(agentrpc.ProvisionPayload{
			Kind:      "postgres",
			Name:      "acme_api_staging",
			Secret:    "validpass",
			SecretRef: ref,
		})
		if _, err := ag.executeCommand(context.Background(), rpcCommand{ID: "bad-ref", Kind: agentrpc.KindProvision, Payload: p}); err == nil {
			t.Errorf("expected agent to reject secret_ref %q", ref)
		}
	}

	// Allowed bare secret name and allowed services namespace pass.
	for _, ref := range []string{"verto-postgres-admin", "verto-services/verto-postgres-admin"} {
		ns, name, err := ag.resolveAllowedSecretRef(ref)
		if err != nil || ns != "verto-services" || name != "verto-postgres-admin" {
			t.Errorf("resolveAllowedSecretRef(%q) = (%q, %q, %v)", ref, ns, name, err)
		}
	}

	// 4. Invalid k8s namespace / secret_name (kubectl flag injection) rejected in sync_registry_secret.
	badSyncCases := []agentrpc.SyncRegistrySecretPayload{
		{Namespace: "--all-namespaces", SecretName: "verto-reg", RegistryURL: "registry.acme.example.com"},
		{Namespace: "UPPERCASE", SecretName: "verto-reg", RegistryURL: "registry.acme.example.com"},
		{Namespace: "acme-staging", SecretName: "-f", RegistryURL: "registry.acme.example.com"},
		{Namespace: "acme-staging", SecretName: "bad/name", RegistryURL: "registry.acme.example.com"},
		{Namespace: "acme-staging", SecretName: "verto-reg", RegistryURL: "registry.acme.example.com", SecretRef: "kube-system/creds"},
	}
	for _, tc := range badSyncCases {
		raw, _ := json.Marshal(tc)
		if _, err := ag.executeCommand(context.Background(), rpcCommand{ID: "bad-sync", Kind: agentrpc.KindSyncRegistrySecret, Payload: raw}); err == nil {
			t.Errorf("expected sync_registry_secret to reject payload %+v", tc)
		}
	}
}
