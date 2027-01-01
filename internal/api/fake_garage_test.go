package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
)

// fakeGarage is a small in-memory Garage Admin API v2 used in integration
// tests: it supports the bucket/key/grant calls the provisioner makes.
type fakeGarage struct {
	mu      sync.Mutex
	token   string
	nextID  int
	buckets map[string]string          // alias -> id
	keys    map[string]fakeGarageKey   // accessKeyId -> key
	grants  map[string]map[string]bool // accessKeyId -> bucketID -> read/write
}

type fakeGarageKey struct {
	ID     string
	Name   string
	Secret string
}

func newFakeGarage(token string) *fakeGarage {
	return &fakeGarage{
		token:   token,
		buckets: map[string]string{},
		keys:    map[string]fakeGarageKey{},
		grants:  map[string]map[string]bool{},
	}
}

func (f *fakeGarage) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s%04d", prefix, f.nextID)
}

func (f *fakeGarage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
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
		for alias, id := range f.buckets {
			out = append(out, map[string]any{
				"id": id, "globalAliases": []string{alias}, "localAliases": []string{},
			})
		}
		writeJSON(out)
	case "/v2/CreateBucket":
		var req struct {
			GlobalAlias string `json:"globalAlias"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, ok := f.buckets[req.GlobalAlias]; ok {
			http.Error(w, `{"error":"bucket already exists"}`, http.StatusConflict)
			return
		}
		id := f.id("b")
		f.buckets[req.GlobalAlias] = id
		writeJSON(map[string]any{"id": id, "globalAliases": []string{req.GlobalAlias}})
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
		k := fakeGarageKey{ID: f.id("GK"), Name: req.Name, Secret: f.id("sec")}
		f.keys[k.ID] = k
		writeJSON(map[string]any{"accessKeyId": k.ID, "name": k.Name, "secretAccessKey": k.Secret})
	case "/v2/GetKeyInfo":
		k, ok := f.keys[r.URL.Query().Get("id")]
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
			http.Error(w, `{"error":"unexpected permissions"}`, http.StatusBadRequest)
			return
		}
		if f.grants[req.AccessKeyID] == nil {
			f.grants[req.AccessKeyID] = map[string]bool{}
		}
		f.grants[req.AccessKeyID][req.BucketID] = true
		writeJSON(map[string]any{"id": req.BucketID})
	case "/v2/DeleteBucket":
		id := r.URL.Query().Get("id")
		found := false
		for alias, bid := range f.buckets {
			if bid == id {
				delete(f.buckets, alias)
				found = true
				break
			}
		}
		if !found {
			http.Error(w, `{"error":"bucket not found"}`, http.StatusNotFound)
			return
		}
		writeJSON(map[string]any{"id": id})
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
