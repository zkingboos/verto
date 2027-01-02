package access

import (
	"strings"
	"testing"
)

func TestSplitHost(t *testing.T) {
	good := map[string][2]string{
		"App.Example.com":      {"app.example.com", "app.example.com"},
		"app.example.com:8443": {"app.example.com", "app.example.com:8443"},
		"app.example.com.":     {"app.example.com", "app.example.com"},
	}
	for in, want := range good {
		h, hp, ok := SplitHost(in)
		if !ok || h != want[0] || hp != want[1] {
			t.Errorf("SplitHost(%q) = %q %q %v", in, h, hp, ok)
		}
	}
	for _, in := range []string{"", "a.com, b.com", "user@a.com", "a.com/b", "a.com:http", "a.com:", "a.com:0", "a:b:c", "a.com\\b", "a.com?x"} {
		if _, _, ok := SplitHost(in); ok {
			t.Errorf("SplitHost(%q) accepted", in)
		}
	}
}

func TestReturnURLStaysOnHost(t *testing.T) {
	if got, ok := ReturnURL("https", "app.example.com", "/a?b=c"); !ok || got != "https://app.example.com/a?b=c" {
		t.Errorf("got %q %v", got, ok)
	}
	// "//evil" and userinfo tricks must remain a path on the same host.
	for _, uri := range []string{"//evil.example/x", "@evil.example/", "https://evil.example/", ""} {
		got, ok := ReturnURL("https", "app.example.com", uri)
		if ok && !strings.HasPrefix(got, "https://app.example.com/") {
			t.Errorf("ReturnURL(%q) = %q", uri, got)
		}
	}
	if _, ok := ReturnURL("javascript", "app.example.com", "/"); ok {
		t.Error("bad scheme accepted")
	}
}

func TestParseReturnURL(t *testing.T) {
	u, host, ok := ParseReturnURL("https://APP.example.com:8443/x?y=1#frag")
	if !ok || host != "app.example.com" || u.String() != "https://app.example.com:8443/x?y=1" {
		t.Errorf("got %v %q %v", u, host, ok)
	}
	for _, in := range []string{"", "/local", "//evil.example", "javascript:alert(1)", "https://a@evil.example/", "https:evil.example", "https://app.example.com\\@evil.example/"} {
		if _, _, ok := ParseReturnURL(in); ok {
			t.Errorf("ParseReturnURL(%q) accepted", in)
		}
	}
}

func TestSnippetsUseGivenHostsOnly(t *testing.T) {
	for _, s := range Snippets("https://verto.example.com/", "shop-prod", "web.example.com") {
		if !strings.Contains(s.Code, "https://verto.example.com/api/access/verify") || !strings.Contains(s.Code, UserHeader) {
			t.Errorf("%s snippet incomplete:\n%s", s.ID, s.Code)
		}
	}
}
