package oidc

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testKey struct {
	kid  string
	alg  string
	priv *rsa.PrivateKey
}

func generateTestKey(t *testing.T, kid, alg string) testKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return testKey{kid: kid, alg: alg, priv: priv}
}

func jwksJSON(keys ...testKey) []byte {
	type jwk struct {
		Kty string `json:"kty"`
		Use string `json:"use"`
		Alg string `json:"alg,omitempty"`
		Kid string `json:"kid"`
		N   string `json:"n"`
		E   string `json:"e"`
	}
	doc := struct {
		Keys []jwk `json:"keys"`
	}{}
	for _, k := range keys {
		doc.Keys = append(doc.Keys, jwk{
			Kty: "RSA",
			Use: "sig",
			Alg: k.alg,
			Kid: k.kid,
			N:   base64.RawURLEncoding.EncodeToString(k.priv.PublicKey.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.priv.PublicKey.E)).Bytes()),
		})
	}
	b, _ := json.Marshal(doc)
	return b
}

func signRS256(t *testing.T, key testKey, headerAlg string, claims map[string]any) string {
	t.Helper()
	hdr := map[string]string{
		"alg": headerAlg,
		"kid": key.kid,
		"typ": "JWT",
	}
	hdrB, _ := json.Marshal(hdr)
	payB, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(payB)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key.priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestVerifierValidAndSecurityChecks(t *testing.T) {
	k1 := generateTestKey(t, "key-1", "RS256")
	otherKey := generateTestKey(t, "key-1", "RS256")
	kMismatch := generateTestKey(t, "key-rs384", "RS384")

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksJSON(k1, kMismatch))
	}))
	defer jwksSrv.Close()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	v := NewVerifier(Config{
		Issuer:   DefaultIssuer,
		JWKSURL:  jwksSrv.URL,
		Audience: "https://verto.acme.example.com/",
		Now:      func() time.Time { return now },
	})

	baseClaims := func() map[string]any {
		return map[string]any{
			"sub":         "repo:acme/api:ref:refs/heads/main",
			"iss":         DefaultIssuer,
			"aud":         "https://verto.acme.example.com",
			"exp":         now.Add(5 * time.Minute).Unix(),
			"nbf":         now.Add(-1 * time.Minute).Unix(),
			"iat":         now.Add(-1 * time.Minute).Unix(),
			"repository":  "Acme/API",
			"ref":         "refs/heads/main",
			"environment": "staging",
			"actor":       "octocat",
			"run_id":      "123456",
		}
	}

	t.Run("valid RS256 token", func(t *testing.T) {
		tok := signRS256(t, k1, "RS256", baseClaims())
		got, err := v.Verify(context.Background(), tok)
		if err != nil {
			t.Fatalf("Verify() error = %v", err)
		}
		if got.Repository != "acme/api" {
			t.Errorf("Repository = %q, want acme/api", got.Repository)
		}
		if got.Ref != "refs/heads/main" || got.Actor != "octocat" || got.Environment != "staging" {
			t.Errorf("unexpected claims: %+v", got)
		}
	})

	t.Run("valid array audience", func(t *testing.T) {
		c := baseClaims()
		c["aud"] = []string{"https://other.example.com", "https://verto.acme.example.com"}
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); err != nil {
			t.Fatalf("Verify() with array aud error = %v", err)
		}
	})

	t.Run("wrong audience", func(t *testing.T) {
		c := baseClaims()
		c["aud"] = "https://wrong.example.com"
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrInvalidAudience) {
			t.Fatalf("err = %v, want ErrInvalidAudience", err)
		}
	})

	t.Run("unconfigured audience fails closed", func(t *testing.T) {
		vNoAud := NewVerifier(Config{
			Issuer:  DefaultIssuer,
			JWKSURL: jwksSrv.URL,
			Now:     func() time.Time { return now },
		})
		tok := signRS256(t, k1, "RS256", baseClaims())
		if _, err := vNoAud.Verify(context.Background(), tok); !errors.Is(err, ErrNotConfigured) {
			t.Fatalf("err = %v, want ErrNotConfigured", err)
		}
	})

	t.Run("wrong issuer", func(t *testing.T) {
		c := baseClaims()
		c["iss"] = "https://evil.example.com"
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrInvalidIssuer) {
			t.Fatalf("err = %v, want ErrInvalidIssuer", err)
		}
	})

	t.Run("expired token", func(t *testing.T) {
		c := baseClaims()
		c["exp"] = now.Add(-2 * time.Minute).Unix()
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrTokenExpired) {
			t.Fatalf("err = %v, want ErrTokenExpired", err)
		}
	})

	t.Run("not yet valid nbf", func(t *testing.T) {
		c := baseClaims()
		c["nbf"] = now.Add(2 * time.Minute).Unix()
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrTokenNotYetValid) {
			t.Fatalf("err = %v, want ErrTokenNotYetValid", err)
		}
	})

	t.Run("bad signature from different key", func(t *testing.T) {
		tok := signRS256(t, otherKey, "RS256", baseClaims())
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("err = %v, want ErrInvalidSignature", err)
		}
	})

	t.Run("alg none rejected", func(t *testing.T) {
		hdrB, _ := json.Marshal(map[string]string{"alg": "none", "kid": k1.kid})
		payB, _ := json.Marshal(baseClaims())
		tok := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(payB) + ".sig"
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnsupportedAlg) {
			t.Fatalf("err = %v, want ErrUnsupportedAlg", err)
		}
	})

	t.Run("HS256 rejected", func(t *testing.T) {
		hdrB, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": k1.kid})
		payB, _ := json.Marshal(baseClaims())
		signingInput := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(payB)
		mac := hmac.New(sha256.New, []byte("secret"))
		mac.Write([]byte(signingInput))
		tok := signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnsupportedAlg) {
			t.Fatalf("err = %v, want ErrUnsupportedAlg", err)
		}
	})

	t.Run("mismatched jwk alg rejected", func(t *testing.T) {
		tok := signRS256(t, kMismatch, "RS256", baseClaims())
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnsupportedAlg) {
			t.Fatalf("err = %v, want ErrUnsupportedAlg", err)
		}
	})

	t.Run("missing repository rejected", func(t *testing.T) {
		c := baseClaims()
		delete(c, "repository")
		tok := signRS256(t, k1, "RS256", c)
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrMissingRepository) {
			t.Fatalf("err = %v, want ErrMissingRepository", err)
		}
	})
}

func TestVerifierKidRotationAndDoSBound(t *testing.T) {
	k1 := generateTestKey(t, "key-1", "RS256")
	k2 := generateTestKey(t, "key-2", "RS256")

	var mu sync.RWMutex
	activeKeys := []testKey{k1}
	var fetches atomic.Int32

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		mu.RLock()
		b := jwksJSON(activeKeys...)
		mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer jwksSrv.Close()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	v := NewVerifier(Config{
		Issuer:          DefaultIssuer,
		JWKSURL:         jwksSrv.URL,
		Audience:        "https://verto.acme.example.com",
		CacheTTL:        10 * time.Minute,
		RefreshCooldown: 30 * time.Second,
		Now:             func() time.Time { return now },
	})

	makeToken := func(k testKey) string {
		return signRS256(t, k, "RS256", map[string]any{
			"iss":        DefaultIssuer,
			"aud":        "https://verto.acme.example.com",
			"exp":        now.Add(5 * time.Minute).Unix(),
			"repository": "acme/api",
		})
	}

	// 1. Initial fetch populates cache with k1.
	if _, err := v.Verify(context.Background(), makeToken(k1)); err != nil {
		t.Fatalf("initial k1 verify failed: %v", err)
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("fetches = %d, want 1", got)
	}

	// 2. Unknown kid immediately within cooldown must NOT trigger extra JWKS fetches.
	for i := 0; i < 5; i++ {
		if _, err := v.Verify(context.Background(), makeToken(k2)); !errors.Is(err, ErrUnknownKey) {
			t.Fatalf("attempt %d: err = %v, want ErrUnknownKey", i, err)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("unknown kid within cooldown caused %d fetches, want 1", got)
	}

	// 3. Rotate JWKS to k2 and advance past cooldown -> refresh succeeds.
	mu.Lock()
	activeKeys = []testKey{k2}
	mu.Unlock()
	now = now.Add(31 * time.Second)

	if _, err := v.Verify(context.Background(), makeToken(k2)); err != nil {
		t.Fatalf("rotated k2 verify failed: %v", err)
	}
	if got := fetches.Load(); got != 2 {
		t.Fatalf("fetches after rotation = %d, want 2", got)
	}
}

func TestHelpers(t *testing.T) {
	if !LooksLikeJWT("a.b.c") {
		t.Error("LooksLikeJWT(a.b.c) = false, want true")
	}
	if LooksLikeJWT("vt_deadbeef") || LooksLikeJWT("vt_a.b.c") {
		t.Error("LooksLikeJWT should reject static vt_ tokens")
	}

	if got, err := NormalizeRepository("  Acme/My-Repo.1 "); err != nil || got != "acme/my-repo.1" {
		t.Errorf("NormalizeRepository = %q, %v", got, err)
	}
	for _, bad := range []string{"", "noslash", "a/b/c", "/repo", "owner/", "bad repo/name"} {
		if _, err := NormalizeRepository(bad); err == nil {
			t.Errorf("NormalizeRepository(%q) unexpectedly succeeded", bad)
		}
	}

	cases := []struct {
		pattern, val string
		want         bool
	}{
		{"", "refs/heads/anything", true},
		{"refs/heads/main", "refs/heads/main", true},
		{"refs/heads/main", "refs/heads/dev", false},
		{"refs/heads/release/*", "refs/heads/release/v1.0", true},
		{"refs/heads/release/*", "refs/heads/release/2026/01", true},
		{"refs/tags/v*", "refs/tags/v1.2.3", true},
		{"refs/tags/v*", "refs/heads/v1.2.3", false},
		{"refs/heads/env-?", "refs/heads/env-a", true},
		{"refs/heads/env-?", "refs/heads/env-ab", false},
	}
	for _, tc := range cases {
		if got := MatchPattern(tc.pattern, tc.val); got != tc.want {
			t.Errorf("MatchPattern(%q, %q) = %v, want %v", tc.pattern, tc.val, got, tc.want)
		}
	}
}
