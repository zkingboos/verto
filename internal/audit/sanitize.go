package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	// Redacted replaces every value that is not explicitly safe to log.
	Redacted = "[redacted]"

	maxBodyBytes  = 64 << 10
	maxValueRunes = 256
	maxFields     = 40
)

// safeFields are the only request fields whose values are logged. Anything
// else, including fields added later, is recorded by name with its value
// redacted.
var safeFields = map[string]bool{
	"actor": true, "app": true, "base_domain": true, "branch": true, "clear": true, "cluster": true,
	"cluster_name": true, "enabled": true, "env": true, "environment_id": true,
	"github_environment": true, "host": true, "id": true, "image": true, "image_template": true, "integration": true,
	"key": true, "kind": true, "login": true, "mode": true, "name": true, "namespace": true,
	"path": true, "provider": true, "recipe_path": true, "ref": true, "ref_pattern": true,
	"registration_mode": true, "repo": true, "repository": true, "required_permission": true,
	"scope": true, "sha": true, "status": true, "super_admin": true, "target_clusters": true,
	"target_mode": true,
}

// secretPatterns catch credentials that end up in otherwise safe values.
var secretPatterns = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`\bvt_[a-z0-9_-]{8,}`,                        // Verto deploy/agent tokens
	`\bgh[a-z]_[a-z0-9_]{8,}`,                    // GitHub tokens
	`\bgithub_pat_[a-z0-9_]{8,}`,                 //
	`\beyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]*`, // JWTs
	`\bAKIA[0-9A-Z]{12,}`,                        // AWS keys
	`-----BEGIN[^-]*PRIVATE KEY-----[\s\S]*`,     // PEM private keys
	`\b(bearer|basic)\s+[a-z0-9._~+/=-]{6,}`,     // Authorization values
	`://[^/\s:@]*:[^/\s@]+@`,                     // URL credentials
	`\b(password|passwd|secret|token|api_?key)\s*[=:]\s*\S+`,
}, "|"))

// Scrub removes credential-looking substrings and bounds the length.
func Scrub(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	s = secretPatterns.ReplaceAllString(s, Redacted)
	if r := []rune(s); len(r) > maxValueRunes {
		s = string(r[:maxValueRunes]) + "…"
	}
	return s
}

func sanitizeField(key, value string) string {
	if value == "" {
		return ""
	}
	if !safeFields[strings.ToLower(key)] {
		return Redacted
	}
	return Scrub(value)
}

// requestFields summarizes the top-level fields of a small form or JSON body
// and restores the body untouched for the handler.
func requestFields(r *http.Request) map[string]any {
	ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	isForm := ct == "application/x-www-form-urlencoded"
	if r.Body == nil || (!isForm && ct != "application/json") || r.ContentLength > maxBodyBytes {
		return nil
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	rest := io.Reader(r.Body)
	if err != nil {
		rest = errReader{err}
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(buf), rest), r.Body}
	if err != nil || len(buf) > maxBodyBytes {
		return nil
	}

	fields := map[string]any{}
	add := func(key, value string) {
		if len(fields) < maxFields {
			fields[Scrub(key)] = sanitizeField(key, value)
		}
	}
	if isForm {
		values, err := url.ParseQuery(string(buf))
		if err != nil {
			return nil
		}
		for k, v := range values {
			add(k, strings.Join(v, ","))
		}
		return fields
	}
	var obj map[string]any
	if json.Unmarshal(buf, &obj) != nil {
		return nil
	}
	for k, v := range obj {
		switch v := v.(type) {
		case string:
			add(k, v)
		case nil:
			add(k, "")
		default: // numbers, booleans and nested values are never needed
			add(k, Redacted)
		}
	}
	return fields
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
