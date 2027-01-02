package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
	"github.com/zkingboos/verto/internal/web"
)

func TestWorkspaceGitHubOrgsAndAvatarFlow(t *testing.T) {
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
		t.Fatalf("start postgres (testcontainers): %v", err)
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

	// 1. Open mode (GitHub not connected): /github/orgs degrades gracefully.
	cfgOpen := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "cluster-a",
		DryRun:      true,
		RecipeRoot:  testRecipeRoot,
		PollHold:    2 * time.Second,
	}
	srvOpen := NewServer(cfgOpen, deploy.NewService(q), q, deploy.FileSource{Root: testRecipeRoot})
	tsOpen := httptest.NewServer(srvOpen.Routes())
	t.Cleanup(tsOpen.Close)

	// Seed cluster and managed domain.
	postForm(t, tsOpen.URL, "/clusters", url.Values{"cluster": {"cluster-a"}}, "vt_")
	postForm(t, tsOpen.URL, "/settings/domains", url.Values{"host": {"*.acme.example.com"}, "provider": {"manual"}}, "")

	resp, err := http.Get(tsOpen.URL + "/github/orgs")
	if err != nil {
		t.Fatalf("GET /github/orgs: %v", err)
	}
	var openOrgs struct {
		Orgs      []auth.Org `json:"orgs"`
		Connected bool       `json:"connected"`
		Note      string     `json:"note"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&openOrgs); err != nil {
		t.Fatalf("decode /github/orgs: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || openOrgs.Connected || len(openOrgs.Orgs) != 0 || openOrgs.Note == "" {
		t.Fatalf("unexpected open /github/orgs response: status=%d body=%+v", resp.StatusCode, openOrgs)
	}

	// 2. Reject invalid avatar_url (javascript:, non-HTTPS, non-allowlisted host).
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	for _, badURL := range []string{
		"javascript:alert(1)",
		"http://avatars.githubusercontent.com/u/42?v=4",
		"https://evil.example.com/u/42.png",
	} {
		form := url.Values{
			"name":        {"bad-ws"},
			"cluster":     {"cluster-a"},
			"base_domain": {"*.acme.example.com"},
			"avatar_url":  {badURL},
		}
		r, err := noRedirect.Post(tsOpen.URL+"/workspaces", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("POST /workspaces: %v", err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("avatar_url=%q status=%d, want 400", badURL, r.StatusCode)
		}
	}

	// 3. Create workspace with GitHub org avatar_url.
	orgAvatar := "https://avatars.githubusercontent.com/u/42?v=4"
	postForm(t, tsOpen.URL, "/workspaces/preview", url.Values{
		"name":        {"acme-corp"},
		"cluster":     {"cluster-a"},
		"base_domain": {"*.acme.example.com"},
		"avatar_url":  {orgAvatar},
	}, "ConfirmWorkspace")
	postForm(t, tsOpen.URL, "/workspaces", url.Values{
		"name":        {"acme-corp"},
		"cluster":     {"cluster-a"},
		"base_domain": {"*.acme.example.com"},
		"avatar_url":  {orgAvatar},
	}, "")

	avatarResp, err := noRedirect.Get(tsOpen.URL + "/workspaces/acme-corp/avatar")
	if err != nil {
		t.Fatalf("GET /workspaces/acme-corp/avatar: %v", err)
	}
	avatarResp.Body.Close()
	if avatarResp.StatusCode != http.StatusFound || avatarResp.Header.Get("Location") != orgAvatar {
		t.Errorf("org avatar redirect = %d %q, want 302 %q", avatarResp.StatusCode, avatarResp.Header.Get("Location"), orgAvatar)
	}

	// 4. Multipart upload: accept PNG, reject SVG and oversized payload.
	pngBytes := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte{0x01}, 64)...)
	postMultipart := func(endpoint string, fields map[string]string, fileName string, fileData []byte) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		if fileName != "" {
			fw, err := mw.CreateFormFile("avatar_file", fileName)
			if err != nil {
				t.Fatalf("CreateFormFile: %v", err)
			}
			_, _ = fw.Write(fileData)
		}
		_ = mw.Close()
		req, err := http.NewRequest(http.MethodPost, tsOpen.URL+endpoint, &buf)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", endpoint, err)
		}
		return r
	}

	svgResp := postMultipart("/workspaces", map[string]string{
		"name":        "svg-ws",
		"cluster":     "cluster-a",
		"base_domain": "*.acme.example.com",
	}, "evil.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	svgResp.Body.Close()
	if svgResp.StatusCode != http.StatusBadRequest {
		t.Errorf("SVG upload status = %d, want 400", svgResp.StatusCode)
	}

	bigResp := postMultipart("/workspaces", map[string]string{
		"name":        "big-ws",
		"cluster":     "cluster-a",
		"base_domain": "*.acme.example.com",
	}, "big.png", append(pngBytes, make([]byte, web.MaxAvatarBytes+100)...))
	bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusBadRequest {
		t.Errorf("oversized upload status = %d, want 400", bigResp.StatusCode)
	}

	okResp := postMultipart("/workspaces", map[string]string{
		"name":        "custom-ws",
		"cluster":     "cluster-a",
		"base_domain": "*.acme.example.com",
	}, "logo.png", pngBytes)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("valid PNG upload status = %d, want 303", okResp.StatusCode)
	}

	getImg, err := http.Get(tsOpen.URL + "/workspaces/custom-ws/avatar")
	if err != nil {
		t.Fatalf("GET /workspaces/custom-ws/avatar: %v", err)
	}
	gotBytes, _ := io.ReadAll(getImg.Body)
	getImg.Body.Close()
	if getImg.StatusCode != http.StatusOK {
		t.Fatalf("GET avatar status = %d, want 200", getImg.StatusCode)
	}
	if ct := getImg.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if nosniff := getImg.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if cc := getImg.Header.Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
		t.Errorf("Cache-Control = %q, want max-age", cc)
	}
	if !bytes.Equal(gotBytes, pngBytes) {
		t.Errorf("avatar bytes mismatch (got %d bytes, want %d bytes)", len(gotBytes), len(pngBytes))
	}

	// 4b. POST /workspaces/{workspace}/avatar negative tests: SVG rejected & >1MB body rejected via MaxBytesReader.
	updateSVG := postMultipart("/workspaces/custom-ws/avatar", nil, "evil.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	updateSVG.Body.Close()
	if updateSVG.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /workspaces/custom-ws/avatar SVG status = %d, want 400", updateSVG.StatusCode)
	}

	over1MB := append(pngBytes, make([]byte, 1<<20+1024)...)
	updateTooBig := postMultipart("/workspaces/custom-ws/avatar", nil, "huge.png", over1MB)
	updateTooBig.Body.Close()
	if updateTooBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("POST /workspaces/custom-ws/avatar >1MB status = %d, want 413", updateTooBig.StatusCode)
	}

	// 5. Authenticated GitHub OAuth mode: /github/orgs returns orgs, handles upstream errors, never leaks token, and avatar endpoints require auth.
	ghFail := false
	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/orgs" {
			if ghFail {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"login":"acme-corp","name":"Acme Corp","avatar_url":"https://avatars.githubusercontent.com/u/101?v=4","description":"Example org"}]`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(ghMock.Close)

	cfgAuth := cfgOpen
	cfgAuth.GitHubOAuthClientID = "cid"
	cfgAuth.GitHubOAuthClientSecret = "csec"
	cfgAuth.AuthSecret = "test-secret"
	cfgAuth.GitHubAPIURL = ghMock.URL
	srvAuth := NewServer(cfgAuth, deploy.NewService(q), q, deploy.FileSource{Root: testRecipeRoot})
	tsAuth := httptest.NewServer(srvAuth.Routes())
	t.Cleanup(tsAuth.Close)

	// Unauthenticated GET & POST to /workspaces/custom-ws/avatar are rejected/redirected to /login.
	unauthAvatar, err := noRedirect.Get(tsAuth.URL + "/workspaces/custom-ws/avatar")
	if err != nil {
		t.Fatalf("unauth GET avatar: %v", err)
	}
	unauthAvatar.Body.Close()
	if unauthAvatar.StatusCode != http.StatusSeeOther && unauthAvatar.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauth GET avatar status = %d, want 303 or 401", unauthAvatar.StatusCode)
	}

	unauthPostAvatar, err := noRedirect.Post(tsAuth.URL+"/workspaces/custom-ws/avatar", "application/x-www-form-urlencoded", strings.NewReader("clear=1"))
	if err != nil {
		t.Fatalf("unauth POST avatar: %v", err)
	}
	unauthPostAvatar.Body.Close()
	if unauthPostAvatar.StatusCode != http.StatusSeeOther && unauthPostAvatar.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauth POST avatar status = %d, want 303 or 401", unauthPostAvatar.StatusCode)
	}

	// Authenticated request with signed session cookie fetches /github/orgs and never leaks OAuth token.
	const secretOAuthToken = "gho_super_secret_oauth_token_123"
	authSvc := auth.NewService(auth.Config{
		ClientID: "cid", ClientSecret: "csec", Secret: "test-secret", APIURL: ghMock.URL,
	})
	cookieVal := authSvc.SignSession(auth.User{GitHubID: 1, Login: "alice", Token: secretOAuthToken}, time.Now())

	reqOrgs, _ := http.NewRequest(http.MethodGet, tsAuth.URL+"/github/orgs", nil)
	reqOrgs.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: cookieVal})
	authOrgsResp, err := http.DefaultClient.Do(reqOrgs)
	if err != nil {
		t.Fatalf("auth GET /github/orgs: %v", err)
	}
	orgsBodyBytes, _ := io.ReadAll(authOrgsResp.Body)
	authOrgsResp.Body.Close()
	if strings.Contains(string(orgsBodyBytes), secretOAuthToken) {
		t.Fatal("OAuth token leaked in /github/orgs response body")
	}
	for k, vals := range authOrgsResp.Header {
		for _, v := range vals {
			if strings.Contains(v, secretOAuthToken) {
				t.Fatalf("OAuth token leaked in /github/orgs header %s", k)
			}
		}
	}
	var authOrgs struct {
		Orgs      []auth.Org `json:"orgs"`
		Connected bool       `json:"connected"`
		Note      string     `json:"note"`
	}
	if err := json.Unmarshal(orgsBodyBytes, &authOrgs); err != nil {
		t.Fatalf("decode /github/orgs: %v", err)
	}
	if !authOrgs.Connected || len(authOrgs.Orgs) != 1 || authOrgs.Orgs[0].Login != "acme-corp" {
		t.Errorf("auth /github/orgs = %+v", authOrgs)
	}

	// Verify OAuth token is never leaked in Inertia props on /workspaces/new.
	reqNewWS, _ := http.NewRequest(http.MethodGet, tsAuth.URL+"/workspaces/new", nil)
	reqNewWS.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: cookieVal})
	newWSResp, err := http.DefaultClient.Do(reqNewWS)
	if err != nil {
		t.Fatalf("auth GET /workspaces/new: %v", err)
	}
	newWSBody, _ := io.ReadAll(newWSResp.Body)
	newWSResp.Body.Close()
	if strings.Contains(string(newWSBody), secretOAuthToken) {
		t.Fatal("OAuth token leaked in /workspaces/new Inertia page")
	}

	// GitHub API rate-limit / upstream error degrades gracefully (200 with empty orgs + note, never 500 or token leak).
	ghFail = true
	reqFailOrgs, _ := http.NewRequest(http.MethodGet, tsAuth.URL+"/github/orgs", nil)
	reqFailOrgs.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: cookieVal})
	failOrgsResp, err := http.DefaultClient.Do(reqFailOrgs)
	if err != nil {
		t.Fatalf("rate-limited GET /github/orgs: %v", err)
	}
	failBodyBytes, _ := io.ReadAll(failOrgsResp.Body)
	failOrgsResp.Body.Close()
	if failOrgsResp.StatusCode != http.StatusOK {
		t.Fatalf("rate-limited /github/orgs status = %d, want 200", failOrgsResp.StatusCode)
	}
	if strings.Contains(string(failBodyBytes), secretOAuthToken) {
		t.Fatal("OAuth token leaked in rate-limited /github/orgs response")
	}
	var failOrgs struct {
		Orgs      []auth.Org `json:"orgs"`
		Connected bool       `json:"connected"`
		Note      string     `json:"note"`
	}
	if err := json.Unmarshal(failBodyBytes, &failOrgs); err != nil {
		t.Fatalf("decode rate-limited /github/orgs: %v", err)
	}
	if !failOrgs.Connected || len(failOrgs.Orgs) != 0 || failOrgs.Note == "" {
		t.Errorf("rate-limited /github/orgs = %+v, want connected=true, orgs=[], non-empty note", failOrgs)
	}
}
