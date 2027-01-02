package deploy

import (
	"errors"
	"strings"
)

// NormalizeBranch canonicalizes a Git branch or ref into a plain branch name
// (stripping a leading "refs/heads/" prefix and trimming whitespace).
func NormalizeBranch(raw string) string {
	b := strings.TrimSpace(raw)
	b = strings.TrimPrefix(b, "refs/heads/")
	return strings.TrimSpace(b)
}

// BranchFromRef extracts the branch name from a Git ref string.
// For "refs/heads/<branch>" it returns "<branch>", true.
// For non-branch refs like "refs/tags/v1.0" or "refs/pull/42/merge" it returns "", false.
// A plain branch name without a "refs/" prefix is returned as-is.
func BranchFromRef(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	if strings.HasPrefix(ref, "refs/heads/") {
		b := strings.TrimSpace(strings.TrimPrefix(ref, "refs/heads/"))
		return b, b != ""
	}
	if strings.HasPrefix(ref, "refs/") {
		return "", false
	}
	return ref, true
}

// ValidateBranch validates a user-supplied environment branch binding.
// Empty is valid (unbound).
func ValidateBranch(raw string) (string, error) {
	b := NormalizeBranch(raw)
	if b == "" {
		return "", nil
	}
	if len(b) > 200 {
		return "", errors.New("branch name must be 200 characters or fewer")
	}
	if strings.ContainsAny(b, " \t\r\n") {
		return "", errors.New("branch name cannot contain whitespace")
	}
	if strings.HasPrefix(b, "refs/") {
		return "", errors.New("branch name must be a branch (e.g. staging or main), not a non-branch ref")
	}
	return b, nil
}

// ValidateImageTemplate validates an optional container image template
// (e.g. "registry.acme.example.com/acme/api:{{sha}}"). Empty is valid.
func ValidateImageTemplate(raw string) (string, error) {
	tmpl := strings.TrimSpace(raw)
	if tmpl == "" {
		return "", nil
	}
	if len(tmpl) > 512 {
		return "", errors.New("image template must be 512 characters or fewer")
	}
	if strings.ContainsAny(tmpl, " \t\r\n") {
		return "", errors.New("image template cannot contain whitespace")
	}
	return tmpl, nil
}

// ExpandImageTemplate substitutes {{sha}}, {{short_sha}}, and {{branch}} in an
// environment's image_template using verified deploy metadata.
func ExpandImageTemplate(tmpl, sha, ref string) string {
	tmpl = strings.TrimSpace(tmpl)
	if tmpl == "" {
		return ""
	}
	sha = strings.TrimSpace(sha)
	short := sha
	if len(short) > 7 {
		short = short[:7]
	}
	branch := NormalizeBranch(ref)
	r := strings.NewReplacer(
		"{{sha}}", sha,
		"{{short_sha}}", short,
		"{{branch}}", branch,
	)
	return r.Replace(tmpl)
}
