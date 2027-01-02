// GitHub-driven onboarding: the logged-in operator's account brings the
// realms (own login + organizations) and repositories shown in the creation
// forms, fetched live with their OAuth token. Without a GitHub session the
// forms fall back to manual entry (local/demo mode).
package web

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
)

type orgInstallationLister interface {
	ListOrgInstallations(ctx context.Context) ([]deploy.AppOrgInstallation, error)
}

type workflowRunsLister interface {
	ListWorkflowRuns(ctx context.Context, repo, branch string, limit int) ([]deploy.WorkflowRun, error)
}

// currentRecipeSource is a source whose GitHub connection can be configured
// while the central runs (instance.RecipeSource).
type currentRecipeSource interface {
	Current(ctx context.Context) (deploy.RecipeSource, error)
}

type githubActionsResponse struct {
	Connected bool                 `json:"connected"`
	Repo      string               `json:"repo"`
	Branch    string               `json:"branch"`
	Runs      []deploy.WorkflowRun `json:"runs"`
	Error     string               `json:"error,omitempty"`
}

type githubOrgsResponse struct {
	Orgs      []auth.Org `json:"orgs"`
	Connected bool       `json:"connected"`
	Note      string     `json:"note,omitempty"`
}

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

// githubOrgs lists the user's GitHub organizations (via OAuth session token or
// configured GitHub App installations) for the /workspaces/new picker, degrading
// gracefully with an empty list and helpful note when GitHub is not connected.
func (h *Handler) githubOrgs(w http.ResponseWriter, r *http.Request) {
	if u, ok := h.sessionUser(r); ok {
		orgs, err := h.auth.ListOrgs(r.Context(), u.Token)
		if err != nil {
			githubJSON(w, http.StatusOK, githubOrgsResponse{
				Orgs:      []auth.Org{},
				Connected: true,
				Note:      "Could not load GitHub organizations; you can still enter a workspace name manually.",
			})
			return
		}
		for i := range orgs {
			if safe, err := ValidateAvatarURL(orgs[i].AvatarURL); err == nil {
				orgs[i].AvatarURL = safe
			} else {
				orgs[i].AvatarURL = ""
			}
		}
		githubJSON(w, http.StatusOK, githubOrgsResponse{
			Orgs:      orgs,
			Connected: true,
		})
		return
	}
	if lister, ok := h.recipes.(orgInstallationLister); ok {
		if installs, err := lister.ListOrgInstallations(r.Context()); err == nil && len(installs) > 0 {
			orgs := make([]auth.Org, 0, len(installs))
			for _, inst := range installs {
				avatar, _ := ValidateAvatarURL(inst.AvatarURL)
				orgs = append(orgs, auth.Org{
					Login:     inst.Login,
					Name:      inst.Login,
					AvatarURL: avatar,
				})
			}
			githubJSON(w, http.StatusOK, githubOrgsResponse{
				Orgs:      orgs,
				Connected: true,
			})
			return
		}
	}
	githubJSON(w, http.StatusOK, githubOrgsResponse{
		Orgs:      []auth.Org{},
		Connected: false,
		Note:      "GitHub is not connected. Sign in with GitHub OAuth or configure a GitHub App to pick from your organizations, or enter a workspace name manually.",
	})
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

// environmentActions returns recent GitHub Actions workflow runs for the app's
// repository, filtered by the environment's bound branch when set. Degrades
// gracefully with connected=false and an empty list when GitHub is not
// configured.
func (h *Handler) environmentActions(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}

	const limit = 10
	recipes := h.recipes
	if dynamic, ok := recipes.(currentRecipeSource); ok {
		if recipes, err = dynamic.Current(r.Context()); err != nil {
			serverError(w, err)
			return
		}
	}
	if lister, ok := recipes.(workflowRunsLister); ok {
		runs, err := lister.ListWorkflowRuns(r.Context(), app.Repo, env.Branch, limit)
		if err != nil {
			githubJSON(w, http.StatusOK, githubActionsResponse{
				Connected: true,
				Repo:      app.Repo,
				Branch:    env.Branch,
				Runs:      []deploy.WorkflowRun{},
				Error:     err.Error(),
			})
			return
		}
		if runs == nil {
			runs = []deploy.WorkflowRun{}
		}
		githubJSON(w, http.StatusOK, githubActionsResponse{
			Connected: true,
			Repo:      app.Repo,
			Branch:    env.Branch,
			Runs:      runs,
		})
		return
	}

	if u, ok := h.sessionUser(r); ok {
		runs, err := deploy.FetchWorkflowRuns(r.Context(), nil, h.auth.APIURL(), u.Token, app.Repo, env.Branch, limit)
		if err != nil {
			githubJSON(w, http.StatusOK, githubActionsResponse{
				Connected: true,
				Repo:      app.Repo,
				Branch:    env.Branch,
				Runs:      []deploy.WorkflowRun{},
				Error:     err.Error(),
			})
			return
		}
		if runs == nil {
			runs = []deploy.WorkflowRun{}
		}
		githubJSON(w, http.StatusOK, githubActionsResponse{
			Connected: true,
			Repo:      app.Repo,
			Branch:    env.Branch,
			Runs:      runs,
		})
		return
	}

	githubJSON(w, http.StatusOK, githubActionsResponse{
		Connected: false,
		Repo:      app.Repo,
		Branch:    env.Branch,
		Runs:      []deploy.WorkflowRun{},
	})
}
