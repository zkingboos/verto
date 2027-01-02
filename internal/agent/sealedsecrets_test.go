package agent

import (
	"context"
	"testing"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/sealedsecrets"
)

func TestParseSealedSecretsExtractsLabelsAndAnnotations(t *testing.T) {
	raw := []byte(`{
		"items": [
			{
				"metadata": {
					"name": "managed-ss",
					"namespace": "prod",
					"labels": {"app.kubernetes.io/managed-by": "verto"},
					"annotations": {"unrelated": "ignored", "sealedsecrets.bitnami.com/namespace-wide": "true"},
					"generation": 2,
					"creationTimestamp": "2026-01-01T00:00:00Z"
				},
				"spec": {
					"encryptedData": {"A": "AgA"},
					"template": {"metadata": {"labels": {"app": "api"}}}
				},
				"status": {
					"observedGeneration": 2,
					"conditions": [{"type": "Synced", "status": "True", "reason": "Synced", "message": "ok"}]
				}
			},
			{
				"metadata": {
					"name": "legacy-ss",
					"namespace": "prod"
				},
				"spec": {"data": "blob"}
			}
		]
	}`)

	got, err := parseSealedSecrets(raw)
	if err != nil {
		t.Fatalf("parseSealedSecrets: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d items, want 2", len(got))
	}
	// Sorted by name: legacy-ss then managed-ss.
	if got[0].Name != "legacy-ss" || !got[0].LegacyData || got[0].Synced != "Unknown" {
		t.Errorf("unexpected legacy item: %+v", got[0])
	}
	m := got[1]
	if m.Labels["app.kubernetes.io/managed-by"] != "verto" {
		t.Errorf("expected metadata.labels managed-by=verto, got %v", m.Labels)
	}
	if m.TemplateLabels["app"] != "api" {
		t.Errorf("expected template labels app=api, got %v", m.TemplateLabels)
	}
	if m.Annotations[sealedsecrets.AnnotationNamespaceWide] != "true" {
		t.Errorf("expected namespace-wide annotation, got %v", m.Annotations)
	}
	if _, ok := m.Annotations["unrelated"]; ok {
		t.Errorf("expected unrelated annotation to be filtered out, got %v", m.Annotations)
	}
	if m.Synced != "True" || m.ObservedGeneration != 2 {
		t.Errorf("unexpected status: %+v", m)
	}
}

func TestWorkloadsUsingSecret(t *testing.T) {
	raw := []byte(`{
		"items": [
			{
				"kind": "Deployment",
				"metadata": {"name": "api"},
				"spec": {"template": {"spec": {
					"containers": [{"env": [{"valueFrom": {"secretKeyRef": {"name": "db-creds"}}}]}]
				}}}
			},
			{
				"kind": "StatefulSet",
				"metadata": {"name": "worker"},
				"spec": {"template": {"spec": {
					"initContainers": [{"envFrom": [{"secretRef": {"name": "db-creds"}}]}]
				}}}
			},
			{
				"kind": "DaemonSet",
				"metadata": {"name": "agent"},
				"spec": {"template": {"spec": {
					"volumes": [{"projected": {"sources": [{"secret": {"name": "db-creds"}}]}}]
				}}}
			},
			{
				"kind": "Deployment",
				"metadata": {"name": "unrelated"},
				"spec": {"template": {"spec": {
					"containers": [{"envFrom": [{"secretRef": {"name": "other"}}]}]
				}}}
			}
		]
	}`)
	got, err := workloadsUsingSecret(raw, "db-creds")
	if err != nil {
		t.Fatalf("workloadsUsingSecret: %v", err)
	}
	want := []string{"daemonset/agent", "deployment/api", "statefulset/worker"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRestartWorkloadsRefusesVertoManagedSecret(t *testing.T) {
	a := &Agent{}
	_, err := a.restartWorkloads(context.Background(), agentrpc.RestartWorkloadsPayload{
		Namespace: "prod",
		Secret:    provision.SecretName,
	})
	if err == nil {
		t.Fatal("expected error when restarting verto-managed secret")
	}
}
