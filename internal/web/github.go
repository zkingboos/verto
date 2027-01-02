// GitHub-driven onboarding: the logged-in operator's account brings the
// realms (own login + organizations) and repositories shown in the creation
// forms, fetched live with their OAuth token. Without a GitHub session the
// forms fall back to manual entry (local/demo mode).
package web

import (
	"encoding/json"
	"net/http"

	"github.com/zkingboos/verto/internal/auth"
)

// githubJSON writes a small JSON response.
func githubJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// sessionUser returns the logged-in operator when a GitHub token is present.
func (h *Handler) sessionUser(r *http.Request) (auth.User, bool) {
	ra := auth.RequestAuthFromContext(r.Context())
	if !ra.Enabled || !ra.Authenticated || ra.User.Token == "" {
		return auth.User{}, false
	}
	return ra.User, true
}

// githubOwners lists the realms (the account's login plus its organizations)
// that can own workspaces.
func (h *Handler) githubOwners(w http.ResponseWriter, r *http.Request) {
	u, ok := h.sessionUser(r)
	if !ok {
		githubJSON(w, http.StatusUnauthorized, map[string]string{"error": "github login required"})
		return
	}
	owners, err := h.auth.ListOwners(r.Context(), u.Token)
	if err != nil {
		githubJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	githubJSON(w, http.StatusOK, owners)
}

// githubRepos lists the account's repositories for the app creation picker.
func (h *Handler) githubRepos(w http.ResponseWriter, r *http.Request) {
	u, ok := h.sessionUser(r)
	if !ok {
		githubJSON(w, http.StatusUnauthorized, map[string]string{"error": "github login required"})
		return
	}
	repos, err := h.auth.ListRepos(r.Context(), u.Token)
	if err != nil {
		githubJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	githubJSON(w, http.StatusOK, repos)
}
