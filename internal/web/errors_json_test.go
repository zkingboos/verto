package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJSONErrors(t *testing.T) {
	h := JSONErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badRequest(w, "unsupported avatar image format")
	}))
	for _, tc := range []struct {
		name, hdr, val string
		json           bool
	}{
		{"inertia", "X-Inertia", "true", true},
		{"accept", "Accept", "application/json", true},
		{"plain", "", "", false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		if tc.hdr != "" {
			req.Header.Set(tc.hdr, tc.val)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d", tc.name, rec.Code)
		}
		isJSON := strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json")
		if isJSON != tc.json {
			t.Fatalf("%s: content-type %q", tc.name, rec.Header().Get("Content-Type"))
		}
		if tc.json && strings.TrimSpace(rec.Body.String()) != `{"error":"unsupported avatar image format"}` {
			t.Fatalf("%s: body %q", tc.name, rec.Body.String())
		}
		if !tc.json && !strings.Contains(rec.Body.String(), "unsupported avatar") {
			t.Fatalf("%s: body %q", tc.name, rec.Body.String())
		}
	}
}
