package deploy

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zkingboos/verto/internal/config"
)

func TestGitHubSourceManifestsDirectory(t *testing.T) {
	aBody := "kind: A\n"
	bBody := "kind: B\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/backend/contents/k8s":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"name": "b.yaml", "path": "k8s/b.yaml", "type": "file"},
				{"name": "a.yaml", "path": "k8s/a.yaml", "type": "file"},
				{"name": "sub", "path": "k8s/sub", "type": "dir"},
			})
		case "/repos/acme/backend/contents/k8s/a.yaml":
			w.Header().Set("Content-Type", "application/vnd.github.raw")
			_, _ = w.Write([]byte(aBody))
		case "/repos/acme/backend/contents/k8s/b.yaml":
			w.Header().Set("Content-Type", "application/vnd.github.raw")
			_, _ = w.Write([]byte(bBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := NewGitHubSource(srv.URL, StaticTokenSource{TokenValue: "test-token"})
	// with and without the trailing slash, both mean "manifests directory".
	for _, recipePath := range []string{"k8s", "k8s/"} {
		r, err := src.Load(context.Background(), "acme/backend", recipePath, "")
		if err != nil {
			t.Fatalf("Load(%q): %v", recipePath, err)
		}
		if r.App != "" || r.Image != "" {
			t.Errorf("directory recipe should carry no metadata: %+v", r)
		}
		if len(r.Manifests) != 2 || r.Manifests[0].Name != "a.yaml" || r.Manifests[1].Name != "b.yaml" {
			t.Fatalf("wrong manifests: %+v", r.Manifests)
		}
		if r.Manifests[0].Content != aBody {
			t.Errorf("wrong content: %q", r.Manifests[0].Content)
		}
	}
}

func TestGitHubSourceLoadWithETag(t *testing.T) {
	var mu sync.Mutex
	recipeBody := "app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"
	recipeETag := `"recipe-v1"`
	bBody := "kind: B-1\n"
	bETag := `"b-v1"`
	aBody := "kind: A\n"
	gets := map[string]int{}
	notModified := map[string]int{}
	lastQuery := map[string]string{}
	lastAuth := map[string]string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		lastQuery[r.URL.Path] = r.URL.RawQuery
		lastAuth[r.URL.Path] = r.Header.Get("Authorization")
		raw := func(etag, body string) {
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				notModified[r.URL.Path]++
				return
			}
			gets[r.URL.Path]++
			w.Header().Set("Content-Type", "application/vnd.github.raw")
			_, _ = w.Write([]byte(body))
		}
		switch r.URL.Path {
		case "/repos/acme/backend/contents/deploy.yaml":
			raw(recipeETag, recipeBody)
		case "/repos/acme/backend/contents/deploy":
			if !strings.Contains(r.Header.Get("Accept"), "vnd.github+json") {
				http.Error(w, "expected JSON accept", http.StatusBadRequest)
				return
			}
			gets[r.URL.Path]++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"name": "b.yaml", "path": "deploy/b.yaml", "type": "file"},
				{"name": "a.yaml", "path": "deploy/a.yaml", "type": "file"},
				{"name": "skip.txt", "path": "deploy/skip.txt", "type": "file"},
				{"name": "sub", "path": "deploy/sub", "type": "dir"},
			})
		case "/repos/acme/backend/contents/deploy/a.yaml":
			raw(`"a-v1"`, aBody)
		case "/repos/acme/backend/contents/deploy/b.yaml":
			raw(bETag, bBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := NewGitHubSource(srv.URL, StaticTokenSource{TokenValue: "test-token"})
	r, err := src.Load(context.Background(), "acme/backend", "deploy.yaml", "abc123")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if r.App != "backend" || r.Image != "registry.example.com/acme/backend" {
		t.Errorf("wrong metadata: %+v", r)
	}
	if len(r.Manifests) != 2 || r.Manifests[0].Name != "a.yaml" || r.Manifests[1].Name != "b.yaml" {
		t.Fatalf("wrong manifests: %+v", r.Manifests)
	}
	if r.Manifests[0].Content != aBody || r.Manifests[1].Content != bBody {
		t.Errorf("wrong manifest content: %+v", r.Manifests)
	}
	if lastQuery["/repos/acme/backend/contents/deploy.yaml"] != "ref=abc123" {
		t.Errorf("ref not passed: %q", lastQuery["/repos/acme/backend/contents/deploy.yaml"])
	}
	if lastAuth["/repos/acme/backend/contents/deploy.yaml"] != "Bearer test-token" {
		t.Errorf("auth header = %q", lastAuth["/repos/acme/backend/contents/deploy.yaml"])
	}

	// Second load: every file is revalidated with If-None-Match -> 304, and
	// the cached content is still returned (directory listing is re-fetched).
	r2, err := src.Load(context.Background(), "acme/backend", "deploy.yaml", "abc123")
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if r2.Manifests[1].Content != bBody || r2.Image != r.Image {
		t.Errorf("cached content mismatch: %+v", r2)
	}
	for _, p := range []string{
		"/repos/acme/backend/contents/deploy.yaml",
		"/repos/acme/backend/contents/deploy/a.yaml",
		"/repos/acme/backend/contents/deploy/b.yaml",
	} {
		if notModified[p] != 1 {
			t.Errorf("%s: 304 count = %d, want 1", p, notModified[p])
		}
		if gets[p] != 1 {
			t.Errorf("%s: raw GET count = %d, want 1", p, gets[p])
		}
	}

	// Content changes: new ETag makes the next load fetch fresh bytes.
	mu.Lock()
	recipeETag = `"recipe-v2"`
	recipeBody = "app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"
	bBody = "kind: B-2\n"
	bETag = `"b-v2"`
	mu.Unlock()
	r3, err := src.Load(context.Background(), "acme/backend", "deploy.yaml", "abc123")
	if err != nil {
		t.Fatalf("third Load: %v", err)
	}
	if r3.Manifests[1].Content != "kind: B-2\n" {
		t.Errorf("new manifest content not fetched: %q", r3.Manifests[1].Content)
	}
	if gets["/repos/acme/backend/contents/deploy/b.yaml"] != 2 {
		t.Errorf("b.yaml full GETs = %d, want 2", gets["/repos/acme/backend/contents/deploy/b.yaml"])
	}
}

func TestGitHubSourceMissingRecipe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	src := NewGitHubSource(srv.URL, StaticTokenSource{TokenValue: "tok"})
	if _, err := src.Load(context.Background(), "acme/backend", "deploy.yaml", "sha"); err == nil {
		t.Fatal("expected error for missing recipe")
	}
}

func genTestKey(t *testing.T) (*rsa.PrivateKey, []byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs1 := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	pkcs8Der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Der})
	return key, pkcs1, pkcs8
}

func verifyJWT(t *testing.T, token string, pub *rsa.PublicKey) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	hdrJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var hdr map[string]string
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		t.Fatal(err)
	}
	if hdr["alg"] != "RS256" || hdr["typ"] != "JWT" {
		t.Errorf("unexpected jwt header: %v", hdr)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		t.Errorf("jwt signature invalid: %v", err)
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestGitHubAppTokenSource(t *testing.T) {
	key, pkcs1, pkcs8 := genTestKey(t)
	for name, pemBytes := range map[string][]byte{"pkcs1": pkcs1, "pkcs8": pkcs8} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			installLookups, tokenCreates := 0, 0
			contentsAuth := ""
			now := time.Now().UTC()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				switch r.URL.Path {
				case "/repos/acme/backend/installation":
					installLookups++
					claims := verifyJWT(t, auth, &key.PublicKey)
					if claims["iss"] != float64(99) {
						t.Errorf("jwt iss = %v, want 99", claims["iss"])
					}
					_, _ = w.Write([]byte(`{"id":42}`))
				case "/app/installations/42/access_tokens":
					if r.Method != http.MethodPost {
						t.Errorf("method = %s, want POST", r.Method)
					}
					tokenCreates++
					verifyJWT(t, auth, &key.PublicKey)
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"token":      fmt.Sprintf("ghs_install_%d", tokenCreates),
						"expires_at": now.Add(time.Hour).Format(time.RFC3339),
					})
				case "/repos/acme/backend/contents/deploy.yaml":
					contentsAuth = r.Header.Get("Authorization")
					w.Header().Set("ETag", `"r1"`)
					_, _ = w.Write([]byte("app: backend\nimage: reg/backend\nmanifests: deploy/\n"))
				case "/repos/acme/backend/contents/deploy":
					_, _ = w.Write([]byte(`[{"name":"app.yaml","path":"deploy/app.yaml","type":"file"}]`))
				case "/repos/acme/backend/contents/deploy/app.yaml":
					contentsAuth = r.Header.Get("Authorization")
					w.Header().Set("ETag", `"a1"`)
					_, _ = w.Write([]byte("kind: Deployment\n"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			ts, err := NewGitHubAppTokenSource(99, 0, pemBytes, srv.URL, srv.Client())
			if err != nil {
				t.Fatalf("NewGitHubAppTokenSource: %v", err)
			}
			ts.now = func() time.Time { return now }

			// The recipe source resolves the repo installation and caches the token.
			src := NewGitHubSource(srv.URL, ts)
			src.client = srv.Client()
			r, err := src.Load(context.Background(), "acme/backend", "deploy.yaml", "sha1")
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(r.Manifests) != 1 || r.Manifests[0].Content != "kind: Deployment\n" {
				t.Errorf("unexpected recipe: %+v", r)
			}
			if contentsAuth != "Bearer ghs_install_1" {
				t.Errorf("contents auth = %q", contentsAuth)
			}
			if installLookups != 1 || tokenCreates != 1 {
				t.Errorf("lookups=%d creates=%d, want 1/1", installLookups, tokenCreates)
			}

			// Token is cached: a second call doesn't hit the API.
			tok, err := ts.Token(context.Background(), "acme/backend")
			if err != nil || tok != "ghs_install_1" {
				t.Fatalf("cached Token = %q, %v", tok, err)
			}
			if installLookups != 1 || tokenCreates != 1 {
				t.Errorf("token not cached: lookups=%d creates=%d", installLookups, tokenCreates)
			}

			// Near expiry the token is refreshed.
			now = now.Add(59 * time.Minute)
			tok, err = ts.Token(context.Background(), "acme/backend")
			if err != nil || tok != "ghs_install_2" {
				t.Fatalf("refreshed Token = %q, %v", tok, err)
			}
			if tokenCreates != 2 {
				t.Errorf("token not refreshed: creates=%d", tokenCreates)
			}
		})
	}
}

func TestGitHubAppTokenSourceConfigInstallationID(t *testing.T) {
	_, pkcs1, _ := genTestKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations/7/access_tokens" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"token":"ghs_fixed","expires_at":"2099-01-01T00:00:00Z"}`))
	}))
	defer srv.Close()
	ts, err := NewGitHubAppTokenSource(5, 7, pkcs1, srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token(context.Background(), "any/repo")
	if err != nil || tok != "ghs_fixed" {
		t.Fatalf("Token = %q, %v", tok, err)
	}
}

func TestNewRecipeSource(t *testing.T) {
	src, err := NewRecipeSource(config.Config{RecipeRoot: "some/root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := src.(FileSource); !ok {
		t.Errorf("default source = %T, want FileSource", src)
	}

	src, err = NewRecipeSource(config.Config{GitHubToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := src.(*GitHubSource); !ok {
		t.Errorf("token source = %T, want *GitHubSource", src)
	}

	_, pkcs1, _ := genTestKey(t)
	keyFile := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(keyFile, pkcs1, 0o600); err != nil {
		t.Fatal(err)
	}
	src, err = NewRecipeSource(config.Config{GitHubAppID: 10, GitHubAppPrivateKeyFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := src.(*GitHubSource); !ok {
		t.Errorf("app source = %T, want *GitHubSource", src)
	}

	if _, err := NewRecipeSource(config.Config{GitHubAppID: 10}); err == nil {
		t.Error("expected error when private key file is missing")
	}
	if _, err := NewRecipeSource(config.Config{GitHubAppPrivateKeyFile: keyFile}); err == nil {
		t.Error("expected error when app id is missing")
	}
	if _, err := NewRecipeSource(config.Config{GitHubAppID: 10, GitHubAppPrivateKeyFile: filepath.Join(t.TempDir(), "nope.pem")}); err == nil {
		t.Error("expected error for unreadable private key file")
	}
}
