package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// inertiaPage is the JSON page object Inertia embeds in the initial HTML
// response (<script data-page="app" type="application/json">). UI integration
// tests assert on the page component and its props; React renders the markup
// and static labels from the embedded bundle.
type inertiaPage struct {
	Component string         `json:"component"`
	Props     map[string]any `json:"props"`
}

func parseInertiaPage(t *testing.T, body string) inertiaPage {
	t.Helper()
	const marker = `<script data-page="app" type="application/json">`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("response has no Inertia page script:\n%s", truncate(body))
	}
	rest := body[start+len(marker):]
	end := strings.Index(rest, "</script>")
	if end < 0 {
		t.Fatalf("Inertia page script is not closed:\n%s", truncate(body))
	}
	var page inertiaPage
	if err := json.Unmarshal([]byte(rest[:end]), &page); err != nil {
		t.Fatalf("decode Inertia page: %v\n%s", err, truncate(rest[:end]))
	}
	return page
}

// requirePage parses the Inertia response and verifies its component.
func requirePage(t *testing.T, body, component string) inertiaPage {
	t.Helper()
	page := parseInertiaPage(t, body)
	if page.Component != component {
		t.Fatalf("Inertia component = %q, want %q\n%s", page.Component, component, truncate(body))
	}
	return page
}

// propJSON marshals one page prop so tests can assert on nested data returned
// by the handler.
func propJSON(t *testing.T, page inertiaPage, key string) string {
	t.Helper()
	v, ok := page.Props[key]
	if !ok {
		t.Fatalf("page %s has no prop %q (props: %v)", page.Component, key, mapKeys(page.Props))
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal prop %q: %v", key, err)
	}
	return string(b)
}

// decodeProp unmarshals one page prop into a typed value.
func decodeProp[T any](t *testing.T, page inertiaPage, key string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(propJSON(t, page, key)), &out); err != nil {
		t.Fatalf("decode prop %q: %v", key, err)
	}
	return out
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
