package deploy

import "testing"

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

func TestValidateBranchAndImageTemplate(t *testing.T) {
	if b, err := ValidateBranch("refs/heads/staging"); err != nil || b != "staging" {
		t.Fatalf("ValidateBranch valid = (%q, %v)", b, err)
	}
	if _, err := ValidateBranch("bad branch"); err == nil {
		t.Error("expected error for whitespace in branch")
	}
	if _, err := ValidateBranch("refs/tags/v1"); err == nil {
		t.Error("expected error for non-branch ref")
	}
	if tmpl, err := ValidateImageTemplate("  registry.acme.example.com/acme/api:{{sha}}  "); err != nil || tmpl != "registry.acme.example.com/acme/api:{{sha}}" {
		t.Fatalf("ValidateImageTemplate valid = (%q, %v)", tmpl, err)
	}
	if _, err := ValidateImageTemplate("registry.acme.example.com/acme/api: bad"); err == nil {
		t.Error("expected error for whitespace in image_template")
	}
}

func TestExpandImageTemplate(t *testing.T) {
	got := ExpandImageTemplate(
		"registry.acme.example.com/acme/api:{{branch}}-{{short_sha}}-{{sha}}",
		"abcdef1234567890",
		"refs/heads/staging",
	)
	want := "registry.acme.example.com/acme/api:staging-abcdef1-abcdef1234567890"
	if got != want {
		t.Fatalf("ExpandImageTemplate = %q, want %q", got, want)
	}
}
