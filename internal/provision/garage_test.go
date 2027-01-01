package provision

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fakeGarage is an in-memory Garage Admin API v2 used to test the provisioner
// without a real cluster.
type fakeGarage struct {
	mu      sync.Mutex
	token   string
	nextID  int
	buckets map[string]fakeBucket      // alias -> bucket
	keys    map[string]fakeKey         // accessKeyId -> key
	grants  map[string]map[string]bool // accessKeyId -> bucketID -> allowed
}

type fakeBucket struct {
	ID    string
	Alias string
}

type fakeKey struct {
	ID     string
	Name   string
	Secret string
}

func newFakeGarage(token string) *fakeGarage {
	return &fakeGarage{
		token:   token,
		buckets: map[string]fakeBucket{},
		keys:    map[string]fakeKey{},
		grants:  map[string]map[string]bool{},
	}
}

func (f *fakeGarage) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s%04d", prefix, f.nextID)
}

func (f *fakeGarage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.token != "" && r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/v2/ListBuckets":
		out := []map[string]any{}
		for _, b := range f.buckets {
			out = append(out, map[string]any{
				"id": b.ID, "globalAliases": []string{b.Alias}, "localAliases": []string{},
			})
		}
		writeJSON(out)
	case "/v2/CreateBucket":
		var req struct {
			GlobalAlias string `json:"globalAlias"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.GlobalAlias == "" {
			http.Error(w, `{"error":"missing globalAlias"}`, http.StatusBadRequest)
			return
		}
		if _, ok := f.buckets[req.GlobalAlias]; ok {
			http.Error(w, `{"error":"bucket alias already exists"}`, http.StatusConflict)
			return
		}
		b := fakeBucket{ID: f.id("b"), Alias: req.GlobalAlias}
		f.buckets[req.GlobalAlias] = b
		writeJSON(map[string]any{"id": b.ID, "globalAliases": []string{b.Alias}})
	case "/v2/ListKeys":
		out := []map[string]any{}
		for _, k := range f.keys {
			out = append(out, map[string]any{"id": k.ID, "name": k.Name})
		}
		writeJSON(out)
	case "/v2/CreateKey":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		k := fakeKey{ID: f.id("GK"), Name: req.Name, Secret: f.id("sec")}
		f.keys[k.ID] = k
		writeJSON(map[string]any{"accessKeyId": k.ID, "name": k.Name, "secretAccessKey": k.Secret})
	case "/v2/GetKeyInfo":
		id := r.URL.Query().Get("id")
		k, ok := f.keys[id]
		if !ok {
			http.Error(w, `{"error":"key not found"}`, http.StatusNotFound)
			return
		}
		writeJSON(map[string]any{"accessKeyId": k.ID, "name": k.Name, "secretAccessKey": k.Secret})
	case "/v2/AllowBucketKey":
		var req struct {
			BucketID    string `json:"bucketId"`
			AccessKeyID string `json:"accessKeyId"`
			Permissions struct {
				Read  bool `json:"read"`
				Write bool `json:"write"`
				Owner bool `json:"owner"`
			} `json:"permissions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, ok := f.keys[req.AccessKeyID]; !ok {
			http.Error(w, `{"error":"key not found"}`, http.StatusNotFound)
			return
		}
		if req.Permissions.Owner || !req.Permissions.Read || !req.Permissions.Write {
			http.Error(w, `{"error":"bad permissions"}`, http.StatusBadRequest)
			return
		}
		if f.grants[req.AccessKeyID] == nil {
			f.grants[req.AccessKeyID] = map[string]bool{}
		}
		f.grants[req.AccessKeyID][req.BucketID] = true
		writeJSON(map[string]any{"id": req.BucketID})
	case "/v2/DeleteBucket":
		id := r.URL.Query().Get("id")
		for alias, b := range f.buckets {
			if b.ID == id {
				delete(f.buckets, alias)
				return
			}
		}
		http.Error(w, `{"error":"bucket not found"}`, http.StatusNotFound)
	case "/v2/DeleteKey":
		id := r.URL.Query().Get("id")
		if _, ok := f.keys[id]; !ok {
			http.Error(w, `{"error":"key not found"}`, http.StatusNotFound)
			return
		}
		delete(f.keys, id)
		delete(f.grants, id)
		writeJSON(map[string]any{"id": id})
	default:
		http.NotFound(w, r)
	}
}

func TestGarageEnsureBucketAndKey(t *testing.T) {
	ctx := context.Background()
	fg := newFakeGarage("secret-token")
	ts := httptest.NewServer(fg)
	defer ts.Close()

	c := newGarageClient(ts.URL, "secret-token")

	bucketID, err := c.ensureBucket(ctx, "acme-backend-staging")
	if err != nil {
		t.Fatalf("ensureBucket: %v", err)
	}
	if bucketID == "" {
		t.Fatal("empty bucket id")
	}
	// idempotent: same bucket, no duplicate.
	again, err := c.ensureBucket(ctx, "acme-backend-staging")
	if err != nil {
		t.Fatalf("ensureBucket again: %v", err)
	}
	if again != bucketID {
		t.Errorf("bucket re-created: %q != %q", again, bucketID)
	}
	if len(fg.buckets) != 1 {
		t.Errorf("buckets = %d, want 1", len(fg.buckets))
	}

	keyID, secret, err := c.ensureKey(ctx, "acme-backend-staging-app", "", "")
	if err != nil {
		t.Fatalf("ensureKey: %v", err)
	}
	if keyID == "" || secret == "" {
		t.Fatal("empty key credentials")
	}
	if err := c.allowBucketKey(ctx, bucketID, keyID); err != nil {
		t.Fatalf("allowBucketKey: %v", err)
	}
	if !fg.grants[keyID][bucketID] {
		t.Error("grant not recorded")
	}

	// stored key still present -> reused as-is, no new key.
	reusedID, reusedSecret, err := c.ensureKey(ctx, "acme-backend-staging-app", keyID, secret)
	if err != nil {
		t.Fatalf("ensureKey reuse: %v", err)
	}
	if reusedID != keyID || reusedSecret != secret {
		t.Errorf("key not reused: %q/%q", reusedID, reusedSecret)
	}
	if len(fg.keys) != 1 {
		t.Errorf("keys = %d, want 1", len(fg.keys))
	}

	// key disappeared in Garage but a key with the same name exists -> reused
	// from Garage (by name) when the stored id is stale.
	other := fakeKey{ID: "GKother", Name: "acme-backend-staging-app", Secret: "othersecret"}
	fg.keys[other.ID] = other
	staleID, staleSecret, err := c.ensureKey(ctx, "acme-backend-staging-app", "GKgone", "oldsecret")
	if err != nil {
		t.Fatalf("ensureKey stale: %v", err)
	}
	if staleID != keyID && staleID != other.ID {
		t.Errorf("unexpected key %q", staleID)
	}
	if staleSecret == "oldsecret" {
		t.Error("stale secret was reused")
	}

	// no stored key and no matching name -> creates a new key.
	newID, newSecret, err := c.ensureKey(ctx, "brand-new-app", "", "")
	if err != nil {
		t.Fatalf("ensureKey create: %v", err)
	}
	if newID == "" || newSecret == "" {
		t.Error("empty new key credentials")
	}
}

func TestGarageAuthHeader(t *testing.T) {
	fg := newFakeGarage("tok123")
	ts := httptest.NewServer(fg)
	defer ts.Close()

	c := newGarageClient(ts.URL, "wrong")
	if _, err := c.ensureBucket(context.Background(), "x"); err == nil {
		t.Error("expected auth error with wrong token")
	}
}

func TestGarageDeleteBucketAndKey(t *testing.T) {
	ctx := context.Background()
	fg := newFakeGarage("tok")
	ts := httptest.NewServer(fg)
	defer ts.Close()
	c := newGarageClient(ts.URL, "tok")

	bucketID, err := c.ensureBucket(ctx, "acme-backend-staging")
	if err != nil {
		t.Fatal(err)
	}
	keyID, secret, err := c.ensureKey(ctx, "acme-backend-staging-app", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.allowBucketKey(ctx, bucketID, keyID); err != nil {
		t.Fatal(err)
	}
	_ = secret
	if err := c.deleteBucket(ctx, "acme-backend-staging"); err != nil {
		t.Fatalf("deleteBucket: %v", err)
	}
	if len(fg.buckets) != 0 {
		t.Errorf("buckets = %d after delete", len(fg.buckets))
	}
	if err := c.deleteKey(ctx, keyID); err != nil {
		t.Fatalf("deleteKey: %v", err)
	}
	if len(fg.keys) != 0 || len(fg.grants) != 0 {
		t.Errorf("keys=%d grants=%d after delete", len(fg.keys), len(fg.grants))
	}
	// idempotent: deleting again is a no-op.
	if err := c.deleteBucket(ctx, "acme-backend-staging"); err != nil {
		t.Errorf("deleteBucket missing: %v", err)
	}
	if err := c.deleteKey(ctx, keyID); err != nil {
		t.Errorf("deleteKey missing: %v", err)
	}
	if err := c.deleteKey(ctx, ""); err != nil {
		t.Errorf("deleteKey empty: %v", err)
	}
}
