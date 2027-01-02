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
