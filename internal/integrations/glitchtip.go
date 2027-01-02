package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// DefaultTeamSlug is used when no explicit team override is configured.
const DefaultTeamSlug = "verto"

var validSlugRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]*[a-z0-9])?$`)

// validateSlug trims and validates a Sentry/GlitchTip path segment (org, team,
// or project slug), rejecting empty values, path separators, "..", query/hash
// delimiters, or characters outside [a-z0-9_-].
func validateSlug(raw, kind string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("sentry %s slug is empty", kind)
	}
	if strings.ContainsAny(s, `/\?#%`) || strings.Contains(s, "..") {
		return "", fmt.Errorf("sentry %s slug %q contains invalid path characters", kind, s)
	}
	s = strings.ToLower(s)
	if len(s) > 63 || !validSlugRE.MatchString(s) {
		return "", fmt.Errorf("sentry %s slug %q is invalid (must match [a-z0-9_-], max 63 chars)", kind, s)
	}
	return s, nil
}

// GlitchTip provisions one project per environment and returns its
// Sentry-compatible DSN, using the Sentry/GlitchTip API (/api/0).
// When Org or Team are left blank, Verto idempotently ensures/creates them
// using the workspace slug (for Org) and DefaultTeamSlug (for Team).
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
		Org:     strings.TrimSpace(org),
		Team:    strings.TrimSpace(team),
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (g *GlitchTip) Enabled() bool {
	return g != nil && g.BaseURL != "" && g.Token != ""
}

// Project is the provisioned Sentry/GlitchTip project for an environment.
type Project struct {
	ID   string
	Slug string
	DSN  string
	Org  string
	Team string
}

type gtError struct {
	Status int
	Method string
	Path   string
	Body   string
}

func (e *gtError) Error() string {
	return fmt.Sprintf("sentry %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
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
		return 0, fmt.Errorf("sentry %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("sentry %s %s: read response: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, &gtError{Status: resp.StatusCode, Method: method, Path: path, Body: strings.TrimSpace(string(data))}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("sentry %s %s: decode: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// slugify converts an arbitrary name into a lowercase Sentry/GlitchTip slug
// (digits, lowercase ASCII letters, and hyphens, max 63 chars).
func slugify(raw, fallback string) string {
	raw = strings.ToLower(raw)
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
		return fallback
	}
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	if name == "" {
		return fallback
	}
	return name
}

// ProjectName turns "workspace/app/env" into a Sentry/GlitchTip project name
// within the 64-character limit (allowed characters: lowercase, digits, hyphen).
func ProjectName(workspace, app, env string) string {
	return slugify(workspace+"-"+app+"-"+env, "verto")
}

func (g *GlitchTip) findOrganization(ctx context.Context, slug string) (string, error) {
	var orgs []struct {
		Slug string `json:"slug"`
	}
	if _, err := g.do(ctx, http.MethodGet, "/api/0/organizations/", nil, &orgs); err != nil {
		return "", err
	}
	for _, o := range orgs {
		if strings.EqualFold(o.Slug, slug) {
			return o.Slug, nil
		}
	}
	return "", nil
}

// EnsureOrganization idempotently returns the slug of an existing organization
// or creates one with POST /api/0/organizations/.
func (g *GlitchTip) EnsureOrganization(ctx context.Context, slug string) (string, error) {
	if !g.Enabled() {
		return "", ErrGlitchTipNotConfigured
	}
	slug = slugify(slug, "verto")
	existing, err := g.findOrganization(ctx, slug)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}
	var created struct {
		Slug string `json:"slug"`
	}
	status, err := g.do(ctx, http.MethodPost, "/api/0/organizations/", map[string]string{
		"name": slug,
		"slug": slug,
	}, &created)
	if err == nil {
		if created.Slug != "" {
			return created.Slug, nil
		}
		return slug, nil
	}
	if status == http.StatusConflict || status == http.StatusBadRequest {
		if existing, ferr := g.findOrganization(ctx, slug); ferr == nil && existing != "" {
			return existing, nil
		}
	}
	if status == http.StatusForbidden || strings.Contains(strings.ToLower(err.Error()), "organization creation") || strings.Contains(strings.ToLower(err.Error()), "enable_organization_creation") {
		return "", fmt.Errorf("sentry organization auto-creation is disabled for %q (enable ENABLE_ORGANIZATION_CREATION on the instance or set an Organization override in Settings → Integrations): %w", slug, err)
	}
	return "", err
}

func (g *GlitchTip) findTeam(ctx context.Context, org, teamSlug string) (string, error) {
	org, err := validateSlug(org, "organization")
	if err != nil {
		return "", err
	}
	var teams []struct {
		Slug string `json:"slug"`
	}
	if _, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/organizations/%s/teams/", url.PathEscape(org)), nil, &teams); err != nil {
		return "", err
	}
	for _, t := range teams {
		if strings.EqualFold(t.Slug, teamSlug) {
			return t.Slug, nil
		}
	}
	return "", nil
}

// EnsureTeam idempotently returns the slug of an existing team in org or
// creates one with POST /api/0/organizations/{org}/teams/.
func (g *GlitchTip) EnsureTeam(ctx context.Context, org, teamSlug string) (string, error) {
	if !g.Enabled() {
		return "", ErrGlitchTipNotConfigured
	}
	org, err := validateSlug(org, "organization")
	if err != nil {
		return "", err
	}
	teamSlug = slugify(teamSlug, DefaultTeamSlug)
	teamSlug, err = validateSlug(teamSlug, "team")
	if err != nil {
		return "", err
	}
	existing, err := g.findTeam(ctx, org, teamSlug)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}
	var created struct {
		Slug string `json:"slug"`
	}
	status, err := g.do(ctx, http.MethodPost, fmt.Sprintf("/api/0/organizations/%s/teams/", url.PathEscape(org)), map[string]string{
		"name": teamSlug,
		"slug": teamSlug,
	}, &created)
	if err == nil {
		if created.Slug != "" {
			return created.Slug, nil
		}
		return teamSlug, nil
	}
	if status == http.StatusConflict || status == http.StatusBadRequest {
		if existing, ferr := g.findTeam(ctx, org, teamSlug); ferr == nil && existing != "" {
			return existing, nil
		}
	}
	return "", err
}

// EnsureProjectForWorkspace resolves the organization and team (using the
// configured overrides if set, otherwise auto-creating them from workspace and
// DefaultTeamSlug) and idempotently creates the project and returns its DSN.
func (g *GlitchTip) EnsureProjectForWorkspace(ctx context.Context, workspace, name string) (Project, error) {
	if !g.Enabled() {
		return Project{}, ErrGlitchTipNotConfigured
	}
	org := g.Org
	if org == "" {
		var err error
		org, err = g.EnsureOrganization(ctx, workspace)
		if err != nil {
			return Project{}, err
		}
	} else {
		var err error
		org, err = validateSlug(org, "organization")
		if err != nil {
			return Project{}, err
		}
	}
	team := g.Team
	if team == "" {
		var err error
		team, err = g.EnsureTeam(ctx, org, DefaultTeamSlug)
		if err != nil {
			return Project{}, err
		}
	} else {
		var err error
		team, err = validateSlug(team, "team")
		if err != nil {
			return Project{}, err
		}
	}
	return g.ensureProjectIn(ctx, org, team, name)
}

// EnsureProject idempotently creates the project under the configured org and
// team (reusing an existing project with the same name if creation says it
// already exists) and returns its slug, id and DSN.
func (g *GlitchTip) EnsureProject(ctx context.Context, name string) (Project, error) {
	if !g.Enabled() {
		return Project{}, ErrGlitchTipNotConfigured
	}
	if g.Org == "" || g.Team == "" {
		return g.EnsureProjectForWorkspace(ctx, name, name)
	}
	return g.ensureProjectIn(ctx, g.Org, g.Team, name)
}

func (g *GlitchTip) ensureProjectIn(ctx context.Context, org, team, name string) (Project, error) {
	org, err := validateSlug(org, "organization")
	if err != nil {
		return Project{}, err
	}
	team, err = validateSlug(team, "team")
	if err != nil {
		return Project{}, err
	}
	path := fmt.Sprintf("/api/0/teams/%s/%s/projects/", url.PathEscape(org), url.PathEscape(team))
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
		if _, lerr := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/organizations/%s/projects/", url.PathEscape(org)), nil, &projects); lerr != nil {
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
	slug, err = validateSlug(slug, "project")
	if err != nil {
		return Project{}, err
	}

	var keys []json.RawMessage
	if _, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/projects/%s/%s/keys/", url.PathEscape(org), url.PathEscape(slug)), nil, &keys); err != nil {
		return Project{}, err
	}
	dsn := extractDSN(keys)
	if dsn == "" {
		return Project{}, fmt.Errorf("sentry project %s: no DSN in keys response", slug)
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
	return Project{ID: id, Slug: slug, DSN: dsn, Org: org, Team: team}, nil
}

// extractDSN finds a Sentry DSN in a project keys response. Sentry/GlitchTip
// returns the DSN either as a string or as an object {public, secret, ...};
// the first usable http(s) URL is the public DSN.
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
	ErrGlitchTipNotConfigured  = errors.New("sentry/glitchtip is not configured (set VERTO_GLITCHTIP_URL and VERTO_GLITCHTIP_TOKEN)")
	ErrNoAllowedEmails         = errors.New("at least one allowed email or email domain is required")
	ErrInvalidProvider         = errors.New("access provider must be public, verto_access, otp, github or google")
)

// DeleteProject deletes the project with the given slug under the configured
// org, ignoring a missing one. When g.Org is empty (auto-provision mode), it
// resolves the owning organization by listing accessible organizations and
// their projects so teardown does not leak auto-provisioned projects.
func (g *GlitchTip) DeleteProject(ctx context.Context, slug string) error {
	if slug == "" {
		return nil
	}
	if !g.Enabled() {
		return ErrGlitchTipNotConfigured
	}
	validSlug, err := validateSlug(slug, "project")
	if err != nil {
		return err
	}
	if g.Org != "" {
		return g.DeleteProjectIn(ctx, g.Org, validSlug)
	}
	org, err := g.findOrgForProject(ctx, validSlug)
	if err != nil {
		return err
	}
	if org == "" {
		return nil
	}
	return g.DeleteProjectIn(ctx, org, validSlug)
}

func (g *GlitchTip) findOrgForProject(ctx context.Context, slug string) (string, error) {
	var orgs []struct {
		Slug string `json:"slug"`
	}
	if _, err := g.do(ctx, http.MethodGet, "/api/0/organizations/", nil, &orgs); err != nil {
		return "", err
	}
	for _, o := range orgs {
		orgSlug, err := validateSlug(o.Slug, "organization")
		if err != nil {
			continue
		}
		var projects []struct {
			Slug string `json:"slug"`
		}
		if _, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/api/0/organizations/%s/projects/", url.PathEscape(orgSlug)), nil, &projects); err != nil {
			return "", err
		}
		for _, p := range projects {
			if strings.EqualFold(p.Slug, slug) {
				return orgSlug, nil
			}
		}
	}
	return "", nil
}

// DeleteProjectIn deletes the project with the given slug inside org, ignoring
// a missing one. Empty slug is a no-op; empty org falls back to DeleteProject.
func (g *GlitchTip) DeleteProjectIn(ctx context.Context, org, slug string) error {
	if slug == "" {
		return nil
	}
	if !g.Enabled() {
		return ErrGlitchTipNotConfigured
	}
	if org == "" {
		return g.DeleteProject(ctx, slug)
	}
	validOrg, err := validateSlug(org, "organization")
	if err != nil {
		return err
	}
	validSlug, err := validateSlug(slug, "project")
	if err != nil {
		return err
	}
	status, err := g.do(ctx, http.MethodDelete, fmt.Sprintf("/api/0/projects/%s/%s/", url.PathEscape(validOrg), url.PathEscape(validSlug)), nil, nil)
	if err != nil && status != http.StatusNotFound {
		return err
	}
	return nil
}
