package web

import (
	"testing"

	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/sealedsecrets"
	"github.com/zkingboos/verto/internal/store"
)

func TestIsVertoManagedSealedSecret(t *testing.T) {
	cases := []struct {
		name string
		sec  agentrpc.SealedSecretInfo
		want bool
	}{
		{
			name: "verto-managed name",
			sec:  agentrpc.SealedSecretInfo{Name: provision.SecretName},
			want: true,
		},
		{
			name: "managed-by verto label",
			sec: agentrpc.SealedSecretInfo{
				Name:           "app-secrets",
				TemplateLabels: map[string]string{"app.kubernetes.io/managed-by": "verto"},
			},
			want: true,
		},
		{
			name: "user sealed secret",
			sec: agentrpc.SealedSecretInfo{
				Name:           "app-secrets",
				TemplateLabels: map[string]string{"app": "web"},
			},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := isVertoManagedSealedSecret(tc.sec); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestToSealedSecretViewsFiltersManagedAndSortsKeys(t *testing.T) {
	secrets := []agentrpc.SealedSecretInfo{
		{
			Name:          provision.SecretName,
			Namespace:     "prod",
			EncryptedData: map[string]string{"DATABASE_URL": "ct-db"},
		},
		{
			Name:           "labeled",
			Namespace:      "prod",
			TemplateLabels: map[string]string{"app.kubernetes.io/managed-by": "verto"},
			EncryptedData:  map[string]string{"REDIS_URL": "ct-redis"},
		},
		{
			Name:      "api-secrets",
			Namespace: "prod",
			Annotations: map[string]string{
				sealedsecrets.AnnotationNamespaceWide: "true",
			},
			EncryptedData: map[string]string{
				"Z_KEY": "ct-z",
				"A_KEY": "ct-a",
			},
			Synced:             "True",
			Generation:         3,
			ObservedGeneration: 3,
		},
	}

	views := toSealedSecretViews(secrets)
	if len(views) != 1 {
		t.Fatalf("got %d views, want 1", len(views))
	}
	v := views[0]
	if v.Name != "api-secrets" {
		t.Errorf("name = %q, want api-secrets", v.Name)
	}
	if v.Scope != string(sealedsecrets.ScopeNamespaceWide) {
		t.Errorf("scope = %q, want namespace-wide", v.Scope)
	}
	if len(v.Keys) != 2 || v.Keys[0] != "A_KEY" || v.Keys[1] != "Z_KEY" {
		t.Errorf("keys = %v, want [A_KEY Z_KEY]", v.Keys)
	}
}

func TestToSealedSecretChangeViewsMatchesFingerprint(t *testing.T) {
	ct := "AgBy3i4OJSWK+PiTySYZZA9rO43cGDEq....."
	rows := []store.SealedSecretChange{
		{
			SecretName:       "api-secrets",
			KeyName:          "TOKEN",
			Operation:        "update",
			Repo:             "acme/infra",
			PrNumber:         42,
			PrUrl:            "https://github.com/acme/infra/pull/42",
			State:            "merged",
			CiphertextSha256: sealedsecrets.Fingerprint(ct),
		},
	}
	live := []agentrpc.SealedSecretInfo{
		{
			Name:               "api-secrets",
			EncryptedData:      map[string]string{"TOKEN": ct},
			Synced:             "True",
			Generation:         5,
			ObservedGeneration: 5,
		},
	}
	views := toSealedSecretChangeViews(rows, live)
	if len(views) != 1 {
		t.Fatalf("got %d views, want 1", len(views))
	}
	if !views[0].Applied {
		t.Error("expected Applied=true when ciphertext SHA-256 matches live SealedSecret")
	}
	if views[0].Synced != "True" || views[0].ObservedGeneration != 5 {
		t.Errorf("unexpected sync state: %+v", views[0])
	}
}
