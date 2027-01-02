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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zkingboos/verto/internal/oidc"
	"gopkg.in/yaml.v3"
)

// TokenSource yields a bearer token for the GitHub API. repo is the
// "owner/name" repository being accessed; app token sources use it to resolve
// the installation when no installation id is configured.
type TokenSource interface {
	Token(ctx context.Context, repo string) (string, error)
}

// StaticTokenSource returns a fixed token (dev or tests).
type StaticTokenSource struct{ TokenValue string }

func (s StaticTokenSource) Token(context.Context, string) (string, error) {
	return s.TokenValue, nil
}

// GitHubAppTokenSource authenticates as a GitHub App: it signs a short-lived
// JWT with the app private key, resolves the installation for the repo when
// needed, and caches the ephemeral installation access token until shortly
// before it expires (no stored PATs).
type GitHubAppTokenSource struct {
	appID          int64
	installationID int64
	key            *rsa.PrivateKey
	apiBase        string
	client         *http.Client
	now            func() time.Time

	mu         sync.Mutex
	tokens     map[int64]cachedInstallationToken
	installIDs map[string]int64
}

type cachedInstallationToken struct {
	token   string
	expires time.Time
}

// NewGitHubAppTokenSource parses the PEM private key (PKCS#1 or PKCS#8 RSA)
// and builds the token source. baseURL defaults to https://api.github.com.
func NewGitHubAppTokenSource(appID, installationID int64, pemBytes []byte, baseURL string, client *http.Client) (*GitHubAppTokenSource, error) {
	if appID <= 0 {
		return nil, errors.New("github app id is required")
	}
	key, err := parseRSAPrivateKey(pemBytes)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		baseURL = "https://api.github.com"
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &GitHubAppTokenSource{
		appID:          appID,
		installationID: installationID,
		key:            key,
		apiBase:        strings.TrimRight(baseURL, "/"),
		client:         client,
		now:            time.Now,
		tokens:         map[int64]cachedInstallationToken{},
		installIDs:     map[string]int64{},
	}, nil
}

func parseRSAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("github app private key: no PEM block found")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("github app private key: %w", err)
	}
	k, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("github app private key: not an RSA key")
	}
	return k, nil
}

// appJWT builds the RS256 JWT GitHub Apps use to authenticate as the app.
func (s *GitHubAppTokenSource) appJWT() (string, error) {
	now := s.now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": s.appID,
	})
	if err != nil {
		return "", err
	}
	claims := base64.RawURLEncoding.EncodeToString(payload)
	signingInput := header + "." + claims
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign github app jwt: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *GitHubAppTokenSource) Token(ctx context.Context, repo string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	instID := s.installationID
	if instID == 0 {
		var ok bool
		instID, ok = s.installIDs[repo]
		if !ok {
			var err error
			instID, err = s.lookupInstallation(ctx, repo)
			if err != nil {
				return "", err
			}
			s.installIDs[repo] = instID
		}
	}
	if cached, ok := s.tokens[instID]; ok && s.now().Before(cached.expires.Add(-2*time.Minute)) {
		return cached.token, nil
	}

	jwt, err := s.appJWT()
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/app/installations/%d/access_tokens", s.apiBase, instID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create installation token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("create installation token: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("create installation token: decode: %w", err)
	}
	if out.Token == "" {
		return "", errors.New("create installation token: empty token in response")
	}
	expires := s.now().Add(time.Hour)
	if out.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, out.ExpiresAt); err == nil {
			expires = t
		}
	}
	s.tokens[instID] = cachedInstallationToken{token: out.Token, expires: expires}
	return out.Token, nil
}

func (s *GitHubAppTokenSource) lookupInstallation(ctx context.Context, repo string) (int64, error) {
	if !strings.Contains(repo, "/") {
		return 0, fmt.Errorf("invalid repo %q (want owner/name)", repo)
	}
	jwt, err := s.appJWT()
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.apiBase+"/repos/"+repo+"/installation", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("lookup installation for %s: %w", repo, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("lookup installation for %s: HTTP %d: %s", repo, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, fmt.Errorf("lookup installation for %s: decode: %w", repo, err)
	}
	if out.ID == 0 {
		return 0, fmt.Errorf("lookup installation for %s: empty id", repo)
	}
	return out.ID, nil
}

// AppOrgInstallation describes an organization where the GitHub App is installed.
type AppOrgInstallation struct {
	Login     string
	AvatarURL string
}

// ListOrgInstallations lists organizations where the configured GitHub App is installed.
func (s *GitHubAppTokenSource) ListOrgInstallations(ctx context.Context) ([]AppOrgInstallation, error) {
	jwt, err := s.appJWT()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.apiBase+"/app/installations?per_page=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list app installations: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list app installations: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out []struct {
		Account struct {
			Login     string `json:"login"`
			Type      string `json:"type"`
			AvatarURL string `json:"avatar_url"`
		} `json:"account"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("list app installations: decode: %w", err)
	}
	orgs := make([]AppOrgInstallation, 0, len(out))
	for _, inst := range out {
		if inst.Account.Login == "" || !strings.EqualFold(inst.Account.Type, "Organization") {
			continue
		}
		orgs = append(orgs, AppOrgInstallation{
			Login:     inst.Account.Login,
			AvatarURL: inst.Account.AvatarURL,
		})
	}
	return orgs, nil
}

// ListOrgInstallations lists GitHub App organization installations when backed by a GitHubAppTokenSource.
func (g *GitHubSource) ListOrgInstallations(ctx context.Context) ([]AppOrgInstallation, error) {
	if g == nil {
		return nil, nil
	}
	appTS, ok := g.tokens.(*GitHubAppTokenSource)
	if !ok {
		return nil, nil
	}
	return appTS.ListOrgInstallations(ctx)
}

type cachedFile struct {
	etag    string
	content []byte
}

// GitHubSource reads deploy.yaml and its manifest directory through the GitHub
// Contents API (no clone, no disk), authenticating as a GitHub App and using
// ETag/If-None-Match conditional requests with an in-memory content cache.
type GitHubSource struct {
	apiBase string
	tokens  TokenSource
	client  *http.Client

	mu    sync.Mutex
	cache map[string]cachedFile // key: repo/path@ref
}

func NewGitHubSource(apiBase string, tokens TokenSource) *GitHubSource {
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	return &GitHubSource{
		apiBase: strings.TrimRight(apiBase, "/"),
		tokens:  tokens,
		client:  &http.Client{Timeout: 20 * time.Second},
		cache:   map[string]cachedFile{},
	}
}

// APIBase returns the GitHub API base URL this source talks to.
func (g *GitHubSource) APIBase() string { return g.apiBase }

// TokenSource returns the token source used for GitHub API requests.
func (g *GitHubSource) TokenSource() TokenSource { return g.tokens }

type githubEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
}

// Load reads the recipe at path (ref = commit SHA or branch) and every
// .yaml/.yml file in its manifests directory, sorted by name.
func (g *GitHubSource) Load(ctx context.Context, repo, recipePath, ref string) (*Recipe, error) {
	cleanRecipe := strings.TrimPrefix(path.Clean("/"+recipePath), "/")
	if cleanRecipe == "" || cleanRecipe == "." {
		return nil, errors.New("recipe path is required")
	}
	// A path ending in "/" or without a .yaml/.yml extension is a plain
	// Kubernetes manifests directory: every .yaml/.yml file inside it is a
	// manifest, no deploy.yaml recipe file needed.
	if strings.HasSuffix(recipePath, "/") ||
		!(strings.HasSuffix(cleanRecipe, ".yaml") || strings.HasSuffix(cleanRecipe, ".yml")) {
		manifests, err := g.loadManifestsDir(ctx, repo, cleanRecipe, ref)
		if err != nil {
			return nil, fmt.Errorf("read manifests %s/%s: %w", repo, cleanRecipe, err)
		}
		return &Recipe{Manifests: manifests}, nil
	}
	data, err := g.getFile(ctx, repo, cleanRecipe, ref)
	if err != nil {
		return nil, fmt.Errorf("read recipe %s/%s: %w", repo, cleanRecipe, err)
	}
	var rf recipeFile
	if err := yaml.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("parse recipe %s/%s: %w", repo, cleanRecipe, err)
	}

	manifestDir := path.Clean(path.Join(path.Dir(cleanRecipe), rf.Manifests))
	manifestDir = strings.TrimPrefix(manifestDir, "/")
	if rf.Manifests == "" {
		manifestDir = path.Dir(cleanRecipe)
	}
	if manifestDir == "." {
		manifestDir = ""
	}
	manifests, err := g.loadManifestsDir(ctx, repo, manifestDir, ref)
	if err != nil {
		return nil, fmt.Errorf("list manifests %s/%s: %w", repo, manifestDir, err)
	}
	return &Recipe{App: rf.App, Image: rf.Image, DependsOn: rf.DependsOn, Manifests: manifests}, nil
}

// loadManifestsDir lists a repository directory and fetches every .yaml/.yml
// file in it (sorted by name) as a manifest.
func (g *GitHubSource) loadManifestsDir(ctx context.Context, repo, dir, ref string) ([]Manifest, error) {
	dir = strings.TrimPrefix(dir, "/")
	entries, err := g.listDir(ctx, repo, dir, ref)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type != "file" {
			continue
		}
		if strings.HasSuffix(e.Name, ".yaml") || strings.HasSuffix(e.Name, ".yml") {
			names = append(names, e.Name)
		}
	}
	sort.Strings(names)

	manifests := []Manifest{}
	for _, name := range names {
		filePath := path.Join(dir, name)
		filePath = strings.TrimPrefix(filePath, "/")
		content, err := g.getFile(ctx, repo, filePath, ref)
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", filePath, err)
		}
		manifests = append(manifests, Manifest{Name: name, Content: string(content)})
	}
	return manifests, nil
}

func (g *GitHubSource) authHeader(ctx context.Context, repo string) (string, error) {
	if g.tokens == nil {
		return "", nil
	}
	tok, err := g.tokens.Token(ctx, repo)
	if err != nil {
		return "", err
	}
	if tok == "" {
		return "", nil
	}
	return "Bearer " + tok, nil
}

func (g *GitHubSource) contentsURL(repo, filePath, ref string) string {
	u := g.apiBase + "/repos/" + repo + "/contents/" + escapePath(filePath)
	if ref != "" {
		u += "?ref=" + url.QueryEscape(ref)
	}
	return u
}

func escapePath(p string) string {
	if p == "" {
		return ""
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// getFile fetches a raw file with conditional requests. A 304 returns the
// cached content without re-downloading; key = repo/path@ref.
func (g *GitHubSource) getFile(ctx context.Context, repo, filePath, ref string) ([]byte, error) {
	key := repo + "/" + filePath + "@" + ref
	g.mu.Lock()
	cached, hasCached := g.cache[key]
	g.mu.Unlock()

	auth, err := g.authHeader(ctx, repo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.contentsURL(repo, filePath, ref), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if hasCached && cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		if !hasCached {
			return nil, errors.New("HTTP 304 without cached content")
		}
		return cached.content, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		g.mu.Lock()
		g.cache[key] = cachedFile{etag: etag, content: body}
		g.mu.Unlock()
	}
	return body, nil
}

func (g *GitHubSource) listDir(ctx context.Context, repo, dir, ref string) ([]githubEntry, error) {
	auth, err := g.authHeader(ctx, repo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.contentsURL(repo, dir, ref), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var entries []githubEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("decode directory listing: %w", err)
	}
	return entries, nil
}

// WorkflowRun represents a single GitHub Actions workflow run shown on the
// Verto environment page.
type WorkflowRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	ShortSHA   string `json:"short_sha"`
	Actor      string `json:"actor"`
	HTMLURL    string `json:"html_url"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

const (
	workflowRunsTimeout  = 8 * time.Second
	workflowRunsMaxBytes = 2 << 20 // 2 MiB bounded read
)

// ListWorkflowRuns fetches recent GitHub Actions workflow runs for repo
// (optionally filtered by branch) using this GitHubSource's configured
// TokenSource (GitHub App installation token or static token).
func (g *GitHubSource) ListWorkflowRuns(ctx context.Context, repo, branch string, limit int) ([]WorkflowRun, error) {
	if g == nil {
		return nil, errors.New("github source not configured")
	}
	var tok string
	if g.tokens != nil {
		var err error
		tok, err = g.tokens.Token(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("github authentication failed")
		}
	}
	return FetchWorkflowRuns(ctx, g.client, g.apiBase, tok, repo, branch, limit)
}

// FetchWorkflowRuns queries GitHub's Actions workflow runs endpoint with a
// strict timeout and bounded response read, never leaking bearer tokens in
// error messages.
func FetchWorkflowRuns(ctx context.Context, client *http.Client, apiBase, bearerToken, repo, branch string, limit int) ([]WorkflowRun, error) {
	normRepo, err := oidc.NormalizeRepository(repo)
	if err != nil {
		return nil, fmt.Errorf("invalid repository: %w", err)
	}
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	apiBase = strings.TrimRight(apiBase, "/")
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	if client == nil {
		client = &http.Client{Timeout: workflowRunsTimeout}
	}
	reqCtx, cancel := context.WithTimeout(ctx, workflowRunsTimeout)
	defer cancel()

	q := url.Values{}
	q.Set("per_page", strconv.Itoa(limit))
	if b := NormalizeBranch(branch); b != "" {
		q.Set("branch", b)
	}
	owner, repoName, _ := strings.Cut(normRepo, "/")
	endpoint := apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repoName) + "/actions/runs?" + q.Encode()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build github actions request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("github actions request failed")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, workflowRunsMaxBytes))
	if err != nil {
		return nil, errors.New("failed to read github actions response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("github actions api returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HeadBranch string `json:"head_branch"`
			HeadSHA    string `json:"head_sha"`
			HTMLURL    string `json:"html_url"`
			CreatedAt  string `json:"created_at"`
			UpdatedAt  string `json:"updated_at"`
			Actor      struct {
				Login string `json:"login"`
			} `json:"actor"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("failed to decode github actions response")
	}

	runs := make([]WorkflowRun, 0, len(payload.WorkflowRuns))
	for _, r := range payload.WorkflowRuns {
		short := r.HeadSHA
		if len(short) > 7 {
			short = short[:7]
		}
		htmlURL := ""
		if u, err := url.Parse(strings.TrimSpace(r.HTMLURL)); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			htmlURL = u.String()
		}
		runs = append(runs, WorkflowRun{
			ID:         r.ID,
			Name:       r.Name,
			Status:     r.Status,
			Conclusion: r.Conclusion,
			HeadBranch: r.HeadBranch,
			HeadSHA:    r.HeadSHA,
			ShortSHA:   short,
			Actor:      r.Actor.Login,
			HTMLURL:    htmlURL,
			CreatedAt:  r.CreatedAt,
			UpdatedAt:  r.UpdatedAt,
		})
	}
	return runs, nil
}
