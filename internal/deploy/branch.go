package deploy

import (
	"errors"
	"regexp"
	"strings"
)

var (
	ociTagRe      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	ociDigestRe   = regexp.MustCompile(`^[a-z0-9]+([+._-][a-z0-9]+)*:[A-Fa-f0-9]{32,128}$`)
	ociHostPortRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)
	ociPathSegRe  = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	gitRefRe      = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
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

// ValidateRef validates a Git branch, tag, or commit SHA ref string.
// Rejects path traversal (".."), control characters, whitespace, leading "-",
// and shell/Git metacharacters.
func ValidateRef(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", errors.New("ref is required")
	}
	if len(ref) > 200 {
		return "", errors.New("ref must be 200 characters or fewer")
	}
	if !gitRefRe.MatchString(ref) {
		return "", errors.New("ref contains invalid characters")
	}
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") {
		return "", errors.New("ref cannot start with '-' or start/end with '/'")
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasSuffix(ref, ".lock") {
		return "", errors.New("ref contains disallowed sequence")
	}
	for _, seg := range strings.Split(ref, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("ref contains invalid path segment")
		}
	}
	return ref, nil
}

// ValidateBranch validates a user-supplied environment branch binding.
// Empty is valid (unbound).
func ValidateBranch(raw string) (string, error) {
	b := NormalizeBranch(raw)
	if b == "" {
		return "", nil
	}
	if strings.HasPrefix(b, "refs/") {
		return "", errors.New("branch name must be a branch (e.g. staging or main), not a non-branch ref")
	}
	return ValidateRef(b)
}

// ValidateImageRef validates an OCI container image reference (with optional
// registry[:port], tag, or @digest). Empty is valid (no override).
func ValidateImageRef(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", nil
	}
	if len(ref) > 512 {
		return "", errors.New("image reference must be 512 characters or fewer")
	}
	for _, r := range ref {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("image reference cannot contain whitespace or control characters")
		}
	}
	if strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") {
		return "", errors.New("image reference contains disallowed sequence")
	}

	namePart := ref
	if atIdx := strings.Index(namePart, "@"); atIdx >= 0 {
		digest := namePart[atIdx+1:]
		if !ociDigestRe.MatchString(digest) {
			return "", errors.New("image reference has invalid digest")
		}
		namePart = namePart[:atIdx]
	}

	lastSlash := strings.LastIndex(namePart, "/")
	if colonIdx := strings.LastIndex(namePart, ":"); colonIdx > lastSlash {
		tag := namePart[colonIdx+1:]
		if !ociTagRe.MatchString(tag) {
			return "", errors.New("image reference has invalid tag")
		}
		namePart = namePart[:colonIdx]
	}

	if namePart == "" {
		return "", errors.New("image reference repository name is required")
	}
	segs := strings.Split(namePart, "/")
	start := 0
	if len(segs) > 1 && (strings.Contains(segs[0], ".") || strings.Contains(segs[0], ":") || segs[0] == "localhost") {
		if !ociHostPortRe.MatchString(segs[0]) {
			return "", errors.New("image reference has invalid registry host")
		}
		start = 1
	}
	if start >= len(segs) {
		return "", errors.New("image reference repository name is required")
	}
	for _, seg := range segs[start:] {
		if seg == "" || seg == "." || seg == ".." || !ociPathSegRe.MatchString(seg) {
			return "", errors.New("image reference has invalid repository path segment")
		}
	}
	return ref, nil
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
	for _, r := range tmpl {
		if r <= 0x20 || r == 0x7f {
			return "", errors.New("image template cannot contain whitespace or control characters")
		}
	}
	sample := ExpandImageTemplate(tmpl, "abcdef1234567890", "refs/heads/staging")
	if _, err := ValidateImageRef(sample); err != nil {
		return "", errors.New("image template does not expand to a valid OCI image reference: " + err.Error())
	}
	return tmpl, nil
}

// SanitizeOCITagSegment converts a branch or ref value into a safe OCI image
// tag segment: replaces "/" and invalid characters with "-", lowercases when
// requested, strips leading/trailing "-" and ".", and caps length at 128 chars.
func SanitizeOCITagSegment(raw string) string {
	return sanitizeTagValue(NormalizeBranch(raw), true)
}

func sanitizeTagValue(raw string, lowercase bool) string {
	s := strings.TrimSpace(raw)
	if lowercase {
		s = strings.ToLower(s)
	}
	var b strings.Builder
	b.Grow(len(s))
	prevDash := false
	for _, r := range s {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' || (!lowercase && r >= 'A' && r <= 'Z')
		if valid {
			if r == '-' && prevDash {
				continue
			}
			b.WriteRune(r)
			prevDash = (r == '-')
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 128 {
		out = strings.TrimRight(out[:128], "-.")
	}
	return out
}

// ExpandImageTemplate substitutes {{sha}}, {{short_sha}}, and {{branch}} in an
// environment's image_template using verified deploy metadata.
func ExpandImageTemplate(tmpl, sha, ref string) string {
	tmpl = strings.TrimSpace(tmpl)
	if tmpl == "" {
		return ""
	}
	cleanSHA := sanitizeTagValue(strings.TrimSpace(sha), false)
	short := cleanSHA
	if len(short) > 7 {
		short = short[:7]
	}
	branch := SanitizeOCITagSegment(ref)
	r := strings.NewReplacer(
		"{{sha}}", cleanSHA,
		"{{short_sha}}", short,
		"{{branch}}", branch,
	)
	return r.Replace(tmpl)
}
