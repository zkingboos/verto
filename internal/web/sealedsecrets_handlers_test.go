package web

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/rbac"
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
			name: "managed-by verto template label",
			sec: agentrpc.SealedSecretInfo{
				Name:           "app-secrets",
				TemplateLabels: map[string]string{"app.kubernetes.io/managed-by": "verto"},
			},
			want: true,
		},
		{
			name: "managed-by verto metadata label",
			sec: agentrpc.SealedSecretInfo{
				Name:   "app-secrets",
				Labels: map[string]string{"app.kubernetes.io/managed-by": "verto"},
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

func TestSealedSecretsRoutePermissions(t *testing.T) {
	wsID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	appID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	res := rbac.Resource{WorkspaceID: wsID, AppID: appID}

	subj := func(perms ...string) rbac.Subject {
		grants := make([]rbac.Grant, 0, len(perms))
		for _, p := range perms {
			grants = append(grants, rbac.Grant{
				Permission:  p,
				Scope:       rbac.ScopeProject,
				WorkspaceID: wsID,
				AppID:       appID,
			})
		}
		return rbac.Subject{Grants: grants}
	}
	editOnly := subj(rbac.ProjectRead, rbac.ProjectSealedSecretsEdit)
	readOnly := subj(rbac.ProjectRead, rbac.ProjectEnvVarsRead)
	noAccess := subj(rbac.ProjectRead)

	cases := []struct {
		route    string
		editOnly bool
		readOnly bool
		noAccess bool
	}{
		{"GET " + envPath + "/sealed-secrets", true, true, false},
		{"POST " + envPath + "/sealed-secrets/refresh", true, true, false},
		{"POST " + envPath + "/sealed-secrets/changes/{id}/refresh", true, true, false},
		{"POST " + envPath + "/sealed-secrets/plan", true, false, false},
		{"POST " + envPath + "/sealed-secrets/apply", true, false, false},
		{"POST " + envPath + "/sealed-secrets/repos", false, false, false},
		{"POST " + envPath + "/sealed-secrets/repos/delete", false, false, false},
		{"POST " + envPath + "/sealed-secrets/restart", false, false, false},
	}
	for _, tc := range cases {
		rt, ok := routes[tc.route]
		if !ok {
			t.Fatalf("missing route %q", tc.route)
		}
		if got := rt.allow(nil, editOnly, res); got != tc.editOnly {
			t.Errorf("%s with editOnly: got %v, want %v", tc.route, got, tc.editOnly)
		}
		if got := rt.allow(nil, readOnly, res); got != tc.readOnly {
			t.Errorf("%s with readOnly: got %v, want %v", tc.route, got, tc.readOnly)
		}
		if got := rt.allow(nil, noAccess, res); got != tc.noAccess {
			t.Errorf("%s with noAccess: got %v, want %v", tc.route, got, tc.noAccess)
		}
	}
}
