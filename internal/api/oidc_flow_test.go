package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/store"
)

type rsaTestKey struct {
	kid  string
	priv *rsa.PrivateKey
}

func newRSATestKey(t *testing.T, kid string) rsaTestKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return rsaTestKey{kid: kid, priv: priv}
}

func signTestOIDCJWT(t *testing.T, key rsaTestKey, claims map[string]any) string {
	t.Helper()
	hdrB, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": key.kid, "typ": "JWT"})
	payB, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrB) + "." + base64.RawURLEncoding.EncodeToString(payB)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key.priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func encodeTestJWKS(keys ...rsaTestKey) []byte {
	type jwk struct {
		Kty string `json:"kty"`
		Use string `json:"use"`
		Alg string `json:"alg"`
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
			Alg: "RS256",
			Kid: k.kid,
			N:   base64.RawURLEncoding.EncodeToString(k.priv.PublicKey.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.priv.PublicKey.E)).Bytes()),
		})
	}
	b, _ := json.Marshal(doc)
	return b
}

func TestOIDCDeployFlowEndToEnd(t *testing.T) {
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	// Seed workspace, app, staging + prod environments, and a static deploy token fallback.
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme", Cluster: "cluster-oidc", BaseDomain: "acme.example.com",
	})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "api", Repo: "acme/api",
		RecipePath: "deploy.yaml", Image: "registry.example.com/acme/api",
	})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	stagingEnv, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-api-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("create staging env: %v", err)
	}
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "prod", Namespace: "acme-api-prod", Mode: "auto",
	}); err != nil {
		t.Fatalf("create prod env: %v", err)
	}
	staticToken := "vt_static_fallback_token"
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken(staticToken), EnvironmentID: pgtype.UUID{},
	}); err != nil {
		t.Fatalf("create static deploy token: %v", err)
	}

	k1 := newRSATestKey(t, "k1")
	k2 := newRSATestKey(t, "k2")
	var jwksMu sync.RWMutex
	jwksKeys := []rsaTestKey{k1}

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jwksMu.RLock()
		b := encodeTestJWKS(jwksKeys...)
		jwksMu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer jwksSrv.Close()

	const expectedAud = "https://verto.acme.example.com"
	cfg := config.Config{
		Addr:         ":0",
		DatabaseURL:  connStr,
		RecipeRoot:   testRecipeRoot,
		PublicURL:    expectedAud,
		OIDCIssuer:   oidc.DefaultIssuer,
		OIDCJWKSURL:  jwksSrv.URL,
		OIDCAudience: expectedAud,
		PollHold:     2 * time.Second,
	}
	svc := deploy.NewService(q)
	srv := NewServer(cfg, svc, q, deploy.FileSource{Root: cfg.RecipeRoot})
	// Use a short refresh cooldown in tests so kid rotation can be exercised immediately.
	srv.oidc = oidc.NewVerifier(oidc.Config{
		Issuer:          oidc.DefaultIssuer,
		JWKSURL:         jwksSrv.URL,
		Audience:        expectedAud,
		RefreshCooldown: 10 * time.Millisecond,
	})
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	// Create an OIDC trust rule scoped to staging via the UI form endpoint.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	form := url.Values{
		"repository":         {"acme/api"},
		"environment_id":     {deploy.UUIDString(stagingEnv.ID)},
		"ref_pattern":        {"refs/heads/main"},
		"github_environment": {"staging"},
		"actor":              {"octocat"},
	}
	resp, err := client.PostForm(ts.URL+"/workspaces/acme/apps/api/oidc", form)
	if err != nil {
		t.Fatalf("create oidc policy via UI: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create oidc policy status = %d, want 303", resp.StatusCode)
	}

	// Verify the Tokens page renders the OIDC rule in its Inertia props.
	checkUIPage(t, ts.URL, "/workspaces/acme/apps/api/tokens", "acme/api")
	checkUIPage(t, ts.URL, "/workspaces/acme/apps/api/tokens", "refs/heads/main")
	checkUIPage(t, ts.URL, "/workspaces/acme/apps/api/tokens", "octocat")

	doDeploy := func(bearerToken, envName, sha string) (int, string) {
		t.Helper()
		b, _ := json.Marshal(map[string]string{
			"env": envName,
			"sha": sha,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/deploy", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/deploy: %v", err)
		}
		defer r.Body.Close()
		body, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(body)
	}

	now := time.Now().UTC()
	validClaims := func() map[string]any {
		return map[string]any{
			"iss":         oidc.DefaultIssuer,
			"aud":         expectedAud,
			"exp":         now.Add(5 * time.Minute).Unix(),
			"nbf":         now.Add(-1 * time.Minute).Unix(),
			"repository":  "acme/api",
			"ref":         "refs/heads/main",
			"environment": "staging",
			"actor":       "octocat",
			"run_id":      "987654",
		}
	}

	// 1. Valid OIDC deploy succeeds and records an audit event.
	status, body := doDeploy(signTestOIDCJWT(t, k1, validClaims()), "staging", "sha-oidc-1")
	if status != http.StatusAccepted {
		t.Fatalf("valid OIDC deploy: status=%d body=%s", status, body)
	}
	var accepted struct {
		DeployID string `json:"deploy_id"`
	}
	if err := json.Unmarshal([]byte(body), &accepted); err != nil || accepted.DeployID == "" {
		t.Fatalf("decode accepted deploy: err=%v body=%s", err, body)
	}
	_, events := getDeploy(t, ts.URL, accepted.DeployID)
	foundAudit := false
	for _, ev := range events {
		if ev.Stage == "oidc" &&
			strings.Contains(ev.Detail, "repo=acme/api") &&
			strings.Contains(ev.Detail, "ref=refs/heads/main") &&
			strings.Contains(ev.Detail, "actor=octocat") {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Errorf("missing oidc audit event in deploy timeline: %+v", events)
	}

	// 2. Wrong audience -> 401.
	c := validClaims()
	c["aud"] = "https://other.acme.example.com"
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-bad-aud"); st != http.StatusUnauthorized {
		t.Errorf("wrong aud status = %d, want 401", st)
	}

	// 3. Wrong issuer -> 401.
	c = validClaims()
	c["iss"] = "https://evil.example.com"
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-bad-iss"); st != http.StatusUnauthorized {
		t.Errorf("wrong iss status = %d, want 401", st)
	}

	// 4. Expired JWT -> 401.
	c = validClaims()
	c["exp"] = now.Add(-5 * time.Minute).Unix()
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-exp"); st != http.StatusUnauthorized {
		t.Errorf("expired jwt status = %d, want 401", st)
	}

	// 5. Bad signature / alg: none -> 401.
	hdrNone, _ := json.Marshal(map[string]string{"alg": "none", "kid": "k1"})
	payBytes, _ := json.Marshal(validClaims())
	algNoneTok := base64.RawURLEncoding.EncodeToString(hdrNone) + "." + base64.RawURLEncoding.EncodeToString(payBytes) + ".nosig"
	if st, _ := doDeploy(algNoneTok, "staging", "sha-none"); st != http.StatusUnauthorized {
		t.Errorf("alg:none status = %d, want 401", st)
	}
	wrongKey := newRSATestKey(t, "k1")
	if st, _ := doDeploy(signTestOIDCJWT(t, wrongKey, validClaims()), "staging", "sha-badsig"); st != http.StatusUnauthorized {
		t.Errorf("bad sig status = %d, want 401", st)
	}

	// 6. Wrong repository -> 403.
	c = validClaims()
	c["repository"] = "acme/other"
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-bad-repo"); st != http.StatusForbidden {
		t.Errorf("wrong repo status = %d, want 403", st)
	}

	// 7. Ref mismatch -> 403.
	c = validClaims()
	c["ref"] = "refs/heads/feature/x"
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-bad-ref"); st != http.StatusForbidden {
		t.Errorf("ref mismatch status = %d, want 403", st)
	}

	// 8. Actor mismatch -> 403.
	c = validClaims()
	c["actor"] = "mallory"
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, c), "staging", "sha-bad-actor"); st != http.StatusForbidden {
		t.Errorf("actor mismatch status = %d, want 403", st)
	}

	// 9. Verto environment scope mismatch (policy scoped to staging, targeting prod) -> 403.
	if st, _ := doDeploy(signTestOIDCJWT(t, k1, validClaims()), "prod", "sha-bad-scope"); st != http.StatusForbidden {
		t.Errorf("env scope mismatch status = %d, want 403", st)
	}

	// 10. kid rotation -> refresh JWKS to k2 and deploy succeeds.
	jwksMu.Lock()
	jwksKeys = []rsaTestKey{k2}
	jwksMu.Unlock()
	time.Sleep(20 * time.Millisecond)
	if st, b := doDeploy(signTestOIDCJWT(t, k2, validClaims()), "staging", "sha-rotated"); st != http.StatusAccepted {
		t.Errorf("rotated kid deploy status = %d, body = %s, want 202", st, b)
	}

	// 11. Revoke OIDC trust rule via UI -> subsequent deploy returns 403.
	policies, err := q.ListOIDCTrustPoliciesForApp(ctx, app.ID)
	if err != nil || len(policies) != 1 {
		t.Fatalf("list oidc policies: len=%d err=%v", len(policies), err)
	}
	revResp, err := client.PostForm(ts.URL+"/workspaces/acme/apps/api/oidc/"+deploy.UUIDString(policies[0].ID)+"/revoke", nil)
	if err != nil {
		t.Fatalf("revoke oidc policy: %v", err)
	}
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("revoke status = %d, want 303", revResp.StatusCode)
	}
	if st, _ := doDeploy(signTestOIDCJWT(t, k2, validClaims()), "staging", "sha-revoked"); st != http.StatusForbidden {
		t.Errorf("revoked policy deploy status = %d, want 403", st)
	}

	// 12. Static deploy token fallback still works 100%.
	if st, b := doDeploy(staticToken, "staging", "sha-static-ok"); st != http.StatusAccepted {
		t.Errorf("static deploy token fallback status = %d, body = %s, want 202", st, b)
	}
}
