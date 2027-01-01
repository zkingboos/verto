package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GlitchTip provisions one project per environment and returns its
// Sentry-compatible DSN, using the GlitchTip/Sentry API (/api/0).
type GlitchTip struct {
	BaseURL string
	Token   string
	Org     string
	Team    string
	client  *http.Client
}

func NewGlitchTip(baseURL, token, org, team string) *GlitchTip {
	return &GlitchTip{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		Org:     org,
		Team:    team,
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (g *GlitchTip) Enabled() bool {
	return g != nil && g.BaseURL != "" && g.Token != "" && g.Org != "" && g.Team != ""
}

// Project is the provisioned GlitchTip project for an environment.
type Project struct {
	ID   string
	Slug string
	DSN  string
}

type gtError struct {
	Status int
	Method string
	Path   string
	Body   string
}

func (e *gtError) Error() string {
	return fmt.Sprintf("glitchtip %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (g *GlitchTip) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.BaseURL+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("glitchtip %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("glitchtip %s %s: read response: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, &gtError{Status: resp.StatusCode, Method: method, Path: path, Body: strings.TrimSpace(string(data))}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("glitchtip %s %s: decode: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// ProjectName turns "workspace/app/env" into a GlitchTip project name within
// the 64-character limit (allowed characters: lowercase, digits, hyphen).
func ProjectName(workspace, app, env string) string {
	raw := strings.ToLower(workspace + "-" + app + "-" + env)
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		name = "verto"
	}
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	return name
}

// EnsureProject idempotently creates the project under the configured team
// (reusing an existing project with the same name if creation says it already
// exists) and returns its slug, id and DSN.
func (g *GlitchTip) EnsureProject(ctx context.Context, name string) (Project, error) {
	if !g.Enabled() {
		return Project{}, ErrGlitchTipNotConfigured
	}
	path := fmt.Sprintf("/api/0/teams/%s/%s/projects/", g.Org, g.Team)
	var created struct {
		ID   any    `json:"id"`
		Slug string `json:"slug"`
	}
	status, err := g.do(ctx, http.MethodPost, path, map[string]string{"name": name, "platform": "other"}, &created)
	var slug string
	if err == nil {
		slug = created.Slug
	} else if status == http.StatusBadRequest || status == http.StatusConflict {
		// project already exists: find it in the organization project list.
		var projects []struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		}
		if _, lerr := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/organizations/%s/projects/", g.Org), nil, &projects); lerr != nil {
			return Project{}, err
		}
		for _, p := range projects {
			if p.Name == name {
				slug = p.Slug
				break
			}
		}
		if slug == "" {
			return Project{}, err
		}
	} else {
		return Project{}, err
	}
	if slug == "" {
		slug = name
	}

	var keys []json.RawMessage
	if _, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/projects/%s/%s/keys/", g.Org, slug), nil, &keys); err != nil {
		return Project{}, err
	}
	dsn := extractDSN(keys)
	if dsn == "" {
		return Project{}, fmt.Errorf("glitchtip project %s: no DSN in keys response", slug)
	}
	id := ""
	switch v := created.ID.(type) {
	case string:
		id = v
	case float64:
		id = fmt.Sprintf("%.0f", v)
	}
	if id == "" {
		id = slug
	}
	return Project{ID: id, Slug: slug, DSN: dsn}, nil
}

// extractDSN finds a Sentry DSN in a project keys response. GlitchTip returns
// the DSN either as a string or as an object {public, secret, ...}; the first
// usable http(s) URL is the public DSN.
func extractDSN(keys []json.RawMessage) string {
	for _, raw := range keys {
		var key map[string]any
		if err := json.Unmarshal(raw, &key); err != nil {
			continue
		}
		if dsn, ok := key["dsn"]; ok {
			if s := dsnString(dsn); s != "" {
				return s
			}
		}
		if s, ok := key["dsn"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func dsnString(v any) string {
	switch val := v.(type) {
	case string:
		if strings.HasPrefix(val, "http://") || strings.HasPrefix(val, "https://") {
			return val
		}
	case map[string]any:
		for _, field := range []string{"public", "dsn", "url", "secret"} {
			if s, ok := val[field].(string); ok && (strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")) {
				return s
			}
		}
	}
	return ""
}

// Errors shared by the integrations service and the UI.
var (
	ErrCloudflareNotConfigured = errors.New("cloudflare access is not configured (set VERTO_CF_API_TOKEN and VERTO_CF_ACCOUNT_ID)")
	ErrGitHubIDPNotConfigured  = errors.New("cloudflare github identity provider is not configured (set VERTO_CF_IDP_GITHUB)")
	ErrGoogleIDPNotConfigured  = errors.New("cloudflare google identity provider is not configured (set VERTO_CF_IDP_GOOGLE)")
	ErrGlitchTipNotConfigured  = errors.New("glitchtip is not configured (set VERTO_GLITCHTIP_URL, VERTO_GLITCHTIP_TOKEN, VERTO_GLITCHTIP_ORG and VERTO_GLITCHTIP_TEAM)")
	ErrNoAllowedEmails         = errors.New("at least one allowed email or email domain is required")
	ErrInvalidProvider         = errors.New("access provider must be public, otp, github or google")
)

// DeleteProject deletes the project with the given slug, ignoring a missing
// one. An empty slug is a no-op.
func (g *GlitchTip) DeleteProject(ctx context.Context, slug string) error {
	if slug == "" {
		return nil
	}
	if !g.Enabled() {
		return ErrGlitchTipNotConfigured
	}
	status, err := g.do(ctx, http.MethodDelete, fmt.Sprintf("/api/0/projects/%s/%s/", g.Org, slug), nil, nil)
	if err != nil && status != http.StatusNotFound {
		return err
	}
	return nil
}
