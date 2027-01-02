// Package auth implements GitHub OAuth login for the Verto UI: authorization
// code flow, GitHub user/org lookup, org allow list, and HMAC-signed cookies
// for OAuth state and the login session. Configuration is optional: when
// client credentials / secret are unset the UI runs open (dev only).
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	SessionCookie = "verto_session"
	StateCookie   = "verto_oauth_state"
	SessionTTL    = 7 * 24 * time.Hour
	StateTTL      = 10 * time.Minute
)

var (
	ErrNotConfigured = errors.New("github oauth is not configured")
	ErrNotFound      = errors.New("not found on github")
	ErrNotAllowed    = errors.New("github account is not a member of an allowed organization")
)

// Config configures the GitHub OAuth client.
type Config struct {
	ClientID     string
	ClientSecret string
	OAuthURL     string   // GitHub base URL for the authorize/token endpoints
	APIURL       string   // GitHub API base URL for /user and /user/orgs
	RedirectURL  string   // fixed callback URL; empty derives it from the request
	Secret       string   // HMAC key for signed cookies
	AllowedOrgs  []string // org logins allowed to log in; empty = any GitHub user
}

// User is the minimal GitHub identity stored for an operator.
type User struct {
	GitHubID int64  `json:"id"`
	Login    string `json:"login"`
	// AvatarURL is only set right after fetching the user from GitHub.
	AvatarURL string `json:"-"`
	// Token is the operator's GitHub OAuth access token, kept inside the
	// signed HttpOnly session cookie so the central can list the account's
	// realms and repositories on their behalf during onboarding.
	Token string `json:"token,omitempty"`
}

// Service talks to GitHub OAuth/API and signs session/state cookies.
type Service struct {
	cfg     Config
	client  *http.Client
	allowed map[string]bool
}

func NewService(cfg Config) *Service {
	if cfg.OAuthURL == "" {
		cfg.OAuthURL = "https://github.com"
	}
	if cfg.APIURL == "" {
		cfg.APIURL = "https://api.github.com"
	}
	cfg.OAuthURL = strings.TrimRight(cfg.OAuthURL, "/")
	cfg.APIURL = strings.TrimRight(cfg.APIURL, "/")
	allowed := make(map[string]bool, len(cfg.AllowedOrgs))
	for _, o := range cfg.AllowedOrgs {
		o = strings.ToLower(strings.TrimSpace(o))
		if o != "" {
			allowed[o] = true
		}
	}
	return &Service{
		cfg:     cfg,
		client:  &http.Client{Timeout: 15 * time.Second},
		allowed: allowed,
	}
}

// Enabled reports whether GitHub OAuth login is configured. When false the
// UI is open (development mode).
func (s *Service) Enabled() bool {
	return s != nil && s.cfg.ClientID != "" && s.cfg.ClientSecret != "" && s.cfg.Secret != ""
}

// APIURL returns the configured GitHub API base URL (defaults to https://api.github.com).
func (s *Service) APIURL() string {
	if s == nil || s.cfg.APIURL == "" {
		return "https://api.github.com"
	}
	return s.cfg.APIURL
}

// Config returns the service configuration.
func (s *Service) Config() Config { return s.cfg }

// AuthorizeURL builds the GitHub authorize redirect URL.
func (s *Service) AuthorizeURL(redirectURI, state string) string {
	q := url.Values{}
	q.Set("client_id", s.cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "read:user read:org")
	q.Set("state", state)
	return s.cfg.OAuthURL + "/login/oauth/authorize?" + q.Encode()
}

// Exchange trades an authorization code for a GitHub access token.
func (s *Service) Exchange(ctx context.Context, code, redirectURI string) (string, error) {
	if !s.Enabled() {
		return "", ErrNotConfigured
	}
	form := url.Values{}
	form.Set("client_id", s.cfg.ClientID)
	form.Set("client_secret", s.cfg.ClientSecret)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.cfg.OAuthURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("github oauth token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("github oauth token: read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("github oauth token: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		AccessToken      string `json:"access_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("github oauth token: decode: %w", err)
	}
	if out.Error != "" {
		return "", fmt.Errorf("github oauth token: %s %s", out.Error, out.ErrorDescription)
	}
	if out.AccessToken == "" {
		return "", errors.New("github oauth token: empty access_token")
	}
	return out.AccessToken, nil
}

func (s *Service) apiGet(ctx context.Context, token, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.APIURL+path, nil)
	if err != nil {
		return err
	}
	if token != "" { // public data is readable without one
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "verto")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("github api %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("github api %s: read: %w", path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("github api %s: HTTP 404: %w", path, ErrNotFound)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("github api %s: HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("github api %s: decode: %w", path, err)
	}
	return nil
}

// FetchUser returns the authenticated GitHub user.
func (s *Service) FetchUser(ctx context.Context, token string) (User, error) {
	return s.fetchUser(ctx, token, "/user")
}

// LookupUser returns the GitHub account currently owning a username.
func (s *Service) LookupUser(ctx context.Context, token, login string) (User, error) {
	return s.fetchUser(ctx, token, "/users/"+url.PathEscape(login))
}

func (s *Service) fetchUser(ctx context.Context, token, path string) (User, error) {
	var out struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := s.apiGet(ctx, token, path, &out); err != nil {
		return User{}, err
	}
	if out.ID == 0 || out.Login == "" {
		return User{}, fmt.Errorf("github api %s: incomplete user", path)
	}
	return User{GitHubID: out.ID, Login: out.Login, AvatarURL: out.AvatarURL}, nil
}

// UserOrgs returns the logins of the organizations the user belongs to.
func (s *Service) UserOrgs(ctx context.Context, token string) ([]string, error) {
	var out []struct {
		Login string `json:"login"`
	}
	if err := s.apiGet(ctx, token, "/user/orgs?per_page=100", &out); err != nil {
		return nil, err
	}
	orgs := make([]string, 0, len(out))
	for _, o := range out {
		if o.Login != "" {
			orgs = append(orgs, o.Login)
		}
	}
	return orgs, nil
}

// Owner is a GitHub realm candidate: the operator's own login or an
// organization it belongs to. Workspaces map to these realms.
type Owner struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "user" or "org"
}

// Org is a GitHub organization returned for the workspace creation picker.
type Org struct {
	Login       string `json:"login"`
	Name        string `json:"name"`
	AvatarURL   string `json:"avatar_url"`
	Description string `json:"description"`
}

// ListOrgs returns the GitHub organizations the authenticated user belongs to.
func (s *Service) ListOrgs(ctx context.Context, token string) ([]Org, error) {
	var out []struct {
		Login       string `json:"login"`
		Name        string `json:"name"`
		AvatarURL   string `json:"avatar_url"`
		Description string `json:"description"`
	}
	if err := s.apiGet(ctx, token, "/user/orgs?per_page=100", &out); err != nil {
		return nil, err
	}
	orgs := make([]Org, 0, len(out))
	for _, o := range out {
		if o.Login == "" {
			continue
		}
		name := o.Name
		if name == "" {
			name = o.Login
		}
		orgs = append(orgs, Org{
			Login:       o.Login,
			Name:        name,
			AvatarURL:   o.AvatarURL,
			Description: o.Description,
		})
	}
	return orgs, nil
}

// Repo is a GitHub repository of the operator's account, offered in the app
// creation picker.
type Repo struct {
	FullName      string `json:"full_name"`
	Name          string `json:"name"`
	Owner         string `json:"owner"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
}

// ListOwners returns the realms the account can deploy from: its own login
// plus the organizations it belongs to.
func (s *Service) ListOwners(ctx context.Context, token string) ([]Owner, error) {
	u, err := s.FetchUser(ctx, token)
	if err != nil {
		return nil, err
	}
	owners := []Owner{{Login: u.Login, Type: "user"}}
	orgs, err := s.UserOrgs(ctx, token)
	if err != nil {
		return nil, err
	}
	for _, o := range orgs {
		owners = append(owners, Owner{Login: o, Type: "org"})
	}
	return owners, nil
}

// ListRepos returns the account's repositories (owned, collaborator and
// organization member), most recently pushed first. Single page of 100 —
// plenty for the onboarding picker.
func (s *Service) ListRepos(ctx context.Context, token string) ([]Repo, error) {
	var out []struct {
		FullName      string `json:"full_name"`
		Name          string `json:"name"`
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
		Owner         struct {
			Login string `json:"login"`
		} `json:"owner"`
	}
	if err := s.apiGet(ctx, token,
		"/user/repos?per_page=100&sort=pushed&affiliation=owner,collaborator,organization_member", &out); err != nil {
		return nil, err
	}
	repos := make([]Repo, 0, len(out))
	for _, r := range out {
		if r.FullName == "" || r.Owner.Login == "" {
			continue
		}
		repos = append(repos, Repo{
			FullName: r.FullName, Name: r.Name, Owner: r.Owner.Login,
			Private: r.Private, DefaultBranch: r.DefaultBranch,
		})
	}
	return repos, nil
}

// Allowed reports whether the GitHub user may access the UI. With no
// configured allowed orgs, any authenticated GitHub user is allowed.
func (s *Service) Allowed(login string, orgs []string) bool {
	if len(s.allowed) == 0 {
		return true
	}
	for _, o := range orgs {
		if s.allowed[strings.ToLower(o)] {
			return true
		}
	}
	return false
}

// Session payloads and cookies.

type sessionPayload struct {
	GitHubID int64  `json:"id"`
	Login    string `json:"login"`
	Exp      int64  `json:"exp"`
	Token    string `json:"token,omitempty"`
}

// StatePayload is the signed OAuth state: a random nonce plus the post-login
// redirect target.
type StatePayload struct {
	Nonce    string `json:"n"`
	Redirect string `json:"r"`
	Exp      int64  `json:"e"`
}

// RandomNonce returns a URL-safe random string for OAuth state.
func RandomNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) sign(payload []byte) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.Secret))
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) verify(value string) ([]byte, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(s.cfg.Secret))
	mac.Write(payload)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, false
	}
	return payload, true
}

// SignSession returns a signed session cookie value for the user.
func (s *Service) SignSession(u User, now time.Time) string {
	b, _ := json.Marshal(sessionPayload{GitHubID: u.GitHubID, Login: u.Login, Token: u.Token, Exp: now.Add(SessionTTL).Unix()})
	return s.sign(b)
}

// ParseSession verifies a session cookie value and returns the user.
func (s *Service) ParseSession(value string, now time.Time) (User, bool) {
	if !s.Enabled() || value == "" {
		return User{}, false
	}
	payload, ok := s.verify(value)
	if !ok {
		return User{}, false
	}
	var p sessionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return User{}, false
	}
	if p.GitHubID == 0 || p.Login == "" || p.Exp <= now.Unix() {
		return User{}, false
	}
	return User{GitHubID: p.GitHubID, Login: p.Login, Token: p.Token}, true
}

// SignState returns a signed OAuth state value carrying nonce + redirect.
func (s *Service) SignState(nonce, redirect string, now time.Time) string {
	b, _ := json.Marshal(StatePayload{Nonce: nonce, Redirect: redirect, Exp: now.Add(StateTTL).Unix()})
	return s.sign(b)
}

// ParseState verifies a signed OAuth state value.
func (s *Service) ParseState(value string, now time.Time) (StatePayload, bool) {
	if !s.Enabled() || value == "" {
		return StatePayload{}, false
	}
	payload, ok := s.verify(value)
	if !ok {
		return StatePayload{}, false
	}
	var p StatePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return StatePayload{}, false
	}
	if p.Nonce == "" || p.Exp <= now.Unix() {
		return StatePayload{}, false
	}
	return p, true
}

// Request context helpers used by the UI middleware.

// RequestAuth is the per-request authentication state.
type RequestAuth struct {
	Enabled       bool
	Authenticated bool
	User          User
}

type ctxKey struct{}

func WithRequestAuth(ctx context.Context, ra RequestAuth) context.Context {
	return context.WithValue(ctx, ctxKey{}, ra)
}

func RequestAuthFromContext(ctx context.Context) RequestAuth {
	ra, _ := ctx.Value(ctxKey{}).(RequestAuth)
	return ra
}
