package deploy

import (
	"reflect"
	"testing"
)

func TestSecretInventory(t *testing.T) {
	manifests := []Manifest{
		{Name: "a.yaml", Content: `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
---
apiVersion: v1
kind: Secret
metadata:
  name: stripe
  labels:
    app.kubernetes.io/managed-by: verto
data:
  api_key: c3RyaXBl
stringData:
  webhook: "https://example.com"
---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: db-creds
spec:
  encryptedData:
    password: AgBy3i4OJSWK
    username: AgBy3i4OJS
`},
		{Name: "b.yaml", Content: `
apiVersion: v1
kind: Secret
metadata:
  name: stripe
data:
  extra: eA==
---
apiVersion: v1
kind: Secret
metadata:
  name: ignored-empty
type: Opaque
`},
	}
	got := SecretInventory(manifests)
	want := []SecretRef{
		{Name: "db-creds", Kind: "SealedSecret", Keys: []string{"password", "username"}},
		{Name: "ignored-empty", Kind: "Secret", Keys: []string{}},
		{Name: "stripe", Kind: "Secret", Keys: []string{"api_key", "extra", "webhook"}, Managed: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SecretInventory = %#v\nwant %#v", got, want)
	}
}
