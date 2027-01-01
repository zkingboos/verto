// Package integrations provisions per-environment integrations on external
// services: Cloudflare Access applications/policies and GlitchTip projects
// (DSN injected into deploys). Configuration is set once on the central; no
// manual per-environment activation.
package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Cloudflare manages Cloudflare Zero Trust Access apps and policies via the
// Cloudflare API v4.
type Cloudflare struct {
	AccountID string
	APIToken  string
	BaseURL   string
	IDPGitHub string
	IDPGoogle string
	client    *http.Client
}

func NewCloudflare(accountID, apiToken, baseURL, idpGitHub, idpGoogle string) *Cloudflare {
	if baseURL == "" {
		baseURL = "https://api.cloudflare.com/client/v4"
	}
	return &Cloudflare{
		AccountID: accountID,
		APIToken:  apiToken,
		BaseURL:   strings.TrimRight(baseURL, "/"),
		IDPGitHub: idpGitHub,
		IDPGoogle: idpGoogle,
		client:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Cloudflare) Enabled() bool {
	return c != nil && c.AccountID != "" && c.APIToken != ""
}

// AllowRule is one include rule in a Cloudflare Access allow policy: either a
// specific email or an email domain (all addresses at the domain).
type AllowRule struct {
	Email  string
	Domain string
}

var (
	emailRuleRE  = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	domainRuleRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?\.[a-z]{2,}$`)
)

// ParseAllowList parses comma/newline/semicolon-separated emails and domains
// ("alice@example.com, @example.com" or "*@example.com"). It returns the
// parsed rules plus their canonical comma-separated form for storage.
func ParseAllowList(raw string) ([]AllowRule, string, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';'
	})
	var rules []AllowRule
	seen := map[string]bool{}
	for _, f := range fields {
		entry := strings.ToLower(strings.TrimSpace(f))
		if entry == "" {
			continue
		}
		if seen[entry] {
			continue
		}
		seen[entry] = true
		switch {
		case strings.HasPrefix(entry, "@"):
			d := strings.TrimPrefix(entry, "@")
			if !domainRuleRE.MatchString(d) {
				return nil, "", fmt.Errorf("invalid email domain %q", entry)
			}
			rules = append(rules, AllowRule{Domain: d})
		case strings.HasPrefix(entry, "*@"):
			d := strings.TrimPrefix(entry, "*@")
			if !domainRuleRE.MatchString(d) {
				return nil, "", fmt.Errorf("invalid email domain %q", entry)
			}
			rules = append(rules, AllowRule{Domain: d})
		default:
			if !emailRuleRE.MatchString(entry) {
				return nil, "", fmt.Errorf("invalid email %q", entry)
			}
			rules = append(rules, AllowRule{Email: entry})
		}
	}
	canonical := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.Domain != "" {
			canonical = append(canonical, "@"+r.Domain)
		} else {
			canonical = append(canonical, r.Email)
		}
	}
	return rules, strings.Join(canonical, ", "), nil
}

// AccessSpec is the desired state of one environment's Access app.
type AccessSpec struct {
	Name             string
	Domain           string
	Provider         string // public | otp | github | google
	Rules            []AllowRule
	ExistingAppID    string
	ExistingPolicyID string
}

// AccessResult holds the Cloudflare object ids after applying the spec.
type AccessResult struct {
	AppID    string
	AUD      string
	PolicyID string
}

type cfError struct {
	Status  int
	Method  string
	Path    string
	Message string
}

func (e *cfError) Error() string {
	return fmt.Sprintf("cloudflare %s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

type cfEnvelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func (c *Cloudflare) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.APIToken)
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("cloudflare %s %s: read response: %w", method, path, err)
	}
	var env cfEnvelope
	_ = json.Unmarshal(data, &env)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (len(data) > 0 && !env.Success) {
		msg := strings.TrimSpace(string(data))
		if len(env.Errors) > 0 {
			parts := make([]string, 0, len(env.Errors))
			for _, e := range env.Errors {
				parts = append(parts, e.Message)
			}
			msg = strings.Join(parts, "; ")
		}
		return &cfError{Status: resp.StatusCode, Method: method, Path: path, Message: msg}
	}
	if out != nil && len(env.Result) > 0 && string(env.Result) != "null" {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("cloudflare %s %s: decode result: %w", method, path, err)
		}
	}
	return nil
}

func isCFNotFound(err error) bool {
	var ce *cfError
	return errors.As(err, &ce) && ce.Status == http.StatusNotFound
}

// ApplyAccess creates, updates or deletes the environment's Access application
// and allow policy. For "public" the existing application is deleted and the
// result is empty.
func (c *Cloudflare) ApplyAccess(ctx context.Context, spec AccessSpec) (AccessResult, error) {
	if !c.Enabled() {
		return AccessResult{}, ErrCloudflareNotConfigured
	}
	base := "/accounts/" + c.AccountID + "/access"

	if spec.Provider == "public" {
		if spec.ExistingAppID != "" {
			err := c.do(ctx, http.MethodDelete, base+"/apps/"+spec.ExistingAppID, nil, nil)
			if err != nil && !isCFNotFound(err) {
				return AccessResult{}, err
			}
		}
		return AccessResult{}, nil
	}

	appBody := map[string]any{
		"name":             spec.Name,
		"domain":           spec.Domain,
		"type":             "self_hosted",
		"session_duration": "24h",
	}
	// Login method: pin the Access application to the chosen IdP when it is an
	// external provider. For OTP the account's Cloudflare One-time PIN login
	// remains available (Cloudflare manages it at account level).
	switch spec.Provider {
	case "github":
		if c.IDPGitHub == "" {
			return AccessResult{}, ErrGitHubIDPNotConfigured
		}
		appBody["allowed_idps"] = []string{c.IDPGitHub}
		appBody["auto_redirect_to_identity"] = true
	case "google":
		if c.IDPGoogle == "" {
			return AccessResult{}, ErrGoogleIDPNotConfigured
		}
		appBody["allowed_idps"] = []string{c.IDPGoogle}
		appBody["auto_redirect_to_identity"] = true
	case "otp":
	default:
		return AccessResult{}, ErrInvalidProvider
	}

	type appResult struct {
		ID  string `json:"id"`
		AUD string `json:"aud"`
	}
	var app appResult
	appID := spec.ExistingAppID
	if appID != "" {
		err := c.do(ctx, http.MethodPut, base+"/apps/"+appID, appBody, &app)
		if err != nil && !isCFNotFound(err) {
			return AccessResult{}, err
		}
		if err != nil {
			// application was deleted in Cloudflare: recreate it.
			appID = ""
		}
	}
	if appID == "" {
		if err := c.do(ctx, http.MethodPost, base+"/apps", appBody, &app); err != nil {
			return AccessResult{}, err
		}
		appID = app.ID
	}
	if appID == "" {
		return AccessResult{}, errors.New("cloudflare access app: empty id in response")
	}

	includes := make([]map[string]any, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		if r.Domain != "" {
			includes = append(includes, map[string]any{"email_domain": map[string]string{"domain": r.Domain}})
		} else {
			includes = append(includes, map[string]any{"email": map[string]string{"email": r.Email}})
		}
	}
	if len(includes) == 0 {
		return AccessResult{}, ErrNoAllowedEmails
	}
	policyBody := map[string]any{
		"name":     spec.Name + " allow",
		"decision": "allow",
		"include":  includes,
	}
	type policyResult struct {
		ID string `json:"id"`
	}
	var policy policyResult
	policyID := spec.ExistingPolicyID
	if policyID != "" {
		err := c.do(ctx, http.MethodPut, base+"/apps/"+appID+"/policies/"+policyID, policyBody, &policy)
		if err != nil && !isCFNotFound(err) {
			return AccessResult{}, err
		}
		if err != nil {
			policyID = ""
		}
	}
	if policyID == "" {
		if err := c.do(ctx, http.MethodPost, base+"/apps/"+appID+"/policies", policyBody, &policy); err != nil {
			return AccessResult{}, err
		}
		policyID = policy.ID
	}
	if policyID == "" {
		return AccessResult{}, errors.New("cloudflare access policy: empty id in response")
	}
	return AccessResult{AppID: appID, AUD: app.AUD, PolicyID: policyID}, nil
}

// DeleteApp deletes an Access application, ignoring a missing one. An empty
// app id is a no-op.
func (c *Cloudflare) DeleteApp(ctx context.Context, appID string) error {
	if appID == "" {
		return nil
	}
	if !c.Enabled() {
		return ErrCloudflareNotConfigured
	}
	path := "/accounts/" + c.AccountID + "/access/apps/" + appID
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil && !isCFNotFound(err) {
		return err
	}
	return nil
}
