package deploy

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestDescribeSource(t *testing.T) {
	tok := pgtype.UUID{Bytes: [16]byte{0xab, 0xcd, 0x12, 0x34}, Valid: true}
	cases := []struct {
		name, source, repo, actor string
		tok                       pgtype.UUID
		want                      string
	}{
		{"oidc", SourceOIDC, "acme/api", "alice", pgtype.UUID{}, "GitHub Actions · acme/api · @alice"},
		{"token", SourceToken, "", "", tok, "Static deploy token abcd1234"},
		{"token self-reported", SourceToken, "", "ci", tok, "Static deploy token abcd1234 · ci (self-reported)"},
		{"ui", SourceUI, "", "bob", pgtype.UUID{}, "UI · bob"},
		{"ui anonymous", SourceUI, "", "ui", pgtype.UUID{}, "UI"},
		{"legacy", "", "", "", pgtype.UUID{}, "—"},
	}
	for _, c := range cases {
		if got := DescribeSource(c.source, c.repo, c.actor, c.tok); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestSafeRunURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/a/b/actions/runs/1": "https://github.com/a/b/actions/runs/1",
		"http://ci.local/run/2":                 "http://ci.local/run/2",
		"javascript:alert(1)":                   "",
		"JaVaScRiPt://x/%0aalert(1)":            "",
		"data:text/html,<script>":               "",
		"//evil.example/x":                      "",
		"/relative":                             "",
		"":                                      "",
	} {
		if got := SafeRunURL(in); got != want {
			t.Errorf("SafeRunURL(%q)=%q want %q", in, got, want)
		}
	}
}
