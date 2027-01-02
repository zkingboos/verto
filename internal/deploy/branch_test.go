package deploy

import (
	"strings"
	"testing"
)

func TestNormalizeAndBranchFromRef(t *testing.T) {
	if got := NormalizeBranch("  refs/heads/staging  "); got != "staging" {
		t.Fatalf("NormalizeBranch = %q, want staging", got)
	}
	if got := NormalizeBranch("release/v2"); got != "release/v2" {
		t.Fatalf("NormalizeBranch = %q, want release/v2", got)
	}

	cases := []struct {
		ref    string
		want   string
		wantOK bool
	}{
		{"refs/heads/main", "main", true},
		{"refs/heads/feature/auth", "feature/auth", true},
		{"staging", "staging", true},
		{"refs/tags/v1.0.0", "", false},
		{"refs/pull/42/merge", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := BranchFromRef(tc.ref)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("BranchFromRef(%q) = (%q, %v), want (%q, %v)", tc.ref, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestValidateRefAndBranch(t *testing.T) {
	for _, valid := range []string{"main", "staging", "feature/auth", "release/v1.2.3", "abcdef1234567890"} {
		if _, err := ValidateRef(valid); err != nil {
			t.Errorf("ValidateRef(%q) unexpected error: %v", valid, err)
		}
	}
	for _, bad := range []string{
		"",
		"../etc/passwd",
		"main..prod",
		"-flag",
		"/leading",
		"trailing/",
		"a//b",
		"bad ref",
		"main;id",
		"main\nid",
		"main\x00",
		"branch.lock",
		"a/./b",
	} {
		if _, err := ValidateRef(bad); err == nil {
			t.Errorf("ValidateRef(%q) expected error, got nil", bad)
		}
	}
	if b, err := ValidateBranch("refs/heads/staging"); err != nil || b != "staging" {
		t.Fatalf("ValidateBranch valid = (%q, %v)", b, err)
	}
	if _, err := ValidateBranch("refs/tags/v1"); err == nil {
		t.Error("expected error for non-branch ref")
	}
}

func TestValidateImageRefAndTemplate(t *testing.T) {
	for _, valid := range []string{
		"",
		"registry.acme.example.com/acme/api",
		"registry.acme.example.com:5000/acme/api:v1.2.3",
		"ghcr.io/acme/api:staging-abcdef1",
		"registry.acme.example.com/acme/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	} {
		if _, err := ValidateImageRef(valid); err != nil {
			t.Errorf("ValidateImageRef(%q) unexpected error: %v", valid, err)
		}
	}
	for _, bad := range []string{
		"registry.acme.example.com/acme/api: bad",
		"registry.acme.example.com/acme/api:tag;id",
		"registry.acme.example.com/acme/api:tag\nid",
		"registry.acme.example.com/../evil:v1",
		"-registry.acme.example.com/acme/api:v1",
		"registry.acme.example.com/acme/api:-badtag",
		"registry.acme.example.com/acme/api@sha256:nothex",
		"registry.acme.example.com/acme/API:v1",
	} {
		if _, err := ValidateImageRef(bad); err == nil {
			t.Errorf("ValidateImageRef(%q) expected error, got nil", bad)
		}
	}
	if tmpl, err := ValidateImageTemplate("  registry.acme.example.com/acme/api:{{sha}}  "); err != nil || tmpl != "registry.acme.example.com/acme/api:{{sha}}" {
		t.Fatalf("ValidateImageTemplate valid = (%q, %v)", tmpl, err)
	}
	if _, err := ValidateImageTemplate("registry.acme.example.com/acme/api: bad"); err == nil {
		t.Error("expected error for whitespace in image_template")
	}
	if _, err := ValidateImageTemplate("registry.acme.example.com/acme/api:{{sha}};id"); err == nil {
		t.Error("expected error for shell metachar in image_template")
	}
}

func TestSanitizeOCITagSegmentAndExpandImageTemplate(t *testing.T) {
	if got := SanitizeOCITagSegment("refs/heads/feature/auth"); got != "feature-auth" {
		t.Fatalf("SanitizeOCITagSegment(feature/auth) = %q, want feature-auth", got)
	}
	if got := SanitizeOCITagSegment("..Feature/Auth--1!@#.."); got != "feature-auth-1" {
		t.Fatalf("SanitizeOCITagSegment(ugly) = %q, want feature-auth-1", got)
	}
	longBranch := strings.Repeat("a", 200)
	if got := SanitizeOCITagSegment(longBranch); len(got) != 128 {
		t.Fatalf("SanitizeOCITagSegment(long) len = %d, want 128", len(got))
	}

	got := ExpandImageTemplate(
		"registry.acme.example.com/acme/api:{{branch}}-{{short_sha}}-{{sha}}",
		"abcdef1234567890",
		"refs/heads/feature/auth",
	)
	want := "registry.acme.example.com/acme/api:feature-auth-abcdef1-abcdef1234567890"
	if got != want {
		t.Fatalf("ExpandImageTemplate = %q, want %q", got, want)
	}
	if _, err := ValidateImageRef(got); err != nil {
		t.Fatalf("expanded slash-branch image ref must be valid OCI ref, got err: %v", err)
	}
}
