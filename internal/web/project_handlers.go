package web

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/oidc"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// ---- app ----

func (h *Handler) newAppForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	if _, err := h.q.GetWorkspaceByName(r.Context(), wsName); err != nil {
		notFound(w, r, err)
		return
	}
	h.renderPage(r, w, "NewAppForm", "New project", "workspaces", false, httpx.Props{"wsName": wsName})
}

func (h *Handler) previewApp(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	repo := strings.TrimSpace(r.FormValue("repo"))
	recipe := strings.TrimSpace(r.FormValue("recipe_path"))
	image := strings.TrimSpace(r.FormValue("image"))
	if name == "" || repo == "" || image == "" {
		badRequest(w, "name, repo and image are required")
		return
	}
	if recipe == "" {
		recipe = "deploy.yaml"
	}
	h.renderPage(r, w, "ConfirmApp", "Confirm project", "workspaces", false, httpx.Props{"wsName": wsName, "name": name, "repo": repo, "recipePath": recipe, "image": image})
}

func (h *Handler) createApp(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	repo := strings.TrimSpace(r.FormValue("repo"))
	recipe := strings.TrimSpace(r.FormValue("recipe_path"))
	image := strings.TrimSpace(r.FormValue("image"))
	if name == "" || repo == "" || image == "" {
		badRequest(w, "name, repo and image are required")
		return
	}
	if recipe == "" {
		recipe = "deploy.yaml"
	}
	app, err := h.q.CreateApp(r.Context(), store.CreateAppParams{
		WorkspaceID: ws.ID, Name: name, Repo: repo, RecipePath: recipe, Image: image,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "app "+name+" already exists in workspace "+wsName)
			return
		}
		serverError(w, err)
		return
	}
	// Whoever creates a project administers it, even when their grants only
	// cover creating projects in the workspace.
	subject := rbac.SubjectFrom(r.Context())
	if !subject.Can(rbac.Project, rbac.Resource{WorkspaceID: ws.ID, AppID: app.ID}) {
		if err := h.q.CreateGrant(r.Context(), store.CreateGrantParams{
			UserID: subject.UserID, Permission: rbac.Project, Scope: rbac.ScopeProject, AppID: app.ID, CreatedBy: subject.UserID,
		}); err != nil {
			serverError(w, err)
			return
		}
		audit.AddMeta(r.Context(), "granted", rbac.Project)
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+name)
}

// ---- deploy tokens ----

func (h *Handler) tokensPage(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	rows, err := h.q.ListDeployTokensForApp(r.Context(), app.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]TokenView, 0, len(rows))
	for _, t := range rows {
		scope := "all environments"
		if t.EnvironmentName != nil && *t.EnvironmentName != "" {
			scope = *t.EnvironmentName
		}
		prefix := t.TokenHash
		if len(prefix) > 12 {
			prefix = prefix[:12]
		}
		views = append(views, TokenView{
			ID:         deploy.UUIDString(t.ID),
			HashPrefix: prefix,
			Scope:      scope,
			Created:    timeAgo(t.CreatedAt),
			Revoked:    t.RevokedAt.Valid,
		})
	}
	policyRows, err := h.q.ListOIDCTrustPoliciesForApp(r.Context(), app.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	oidcViews := make([]OIDCPolicyView, 0, len(policyRows))
	for _, p := range policyRows {
		scope := "all environments"
		if p.EnvironmentName != nil && *p.EnvironmentName != "" {
			scope = *p.EnvironmentName
		}
		oidcViews = append(oidcViews, OIDCPolicyView{
			ID:                deploy.UUIDString(p.ID),
			Repository:        p.Repository,
			Scope:             scope,
			RefPattern:        p.RefPattern,
			GitHubEnvironment: p.GithubEnvironment,
			Actor:             p.Actor,
			Created:           timeAgo(p.CreatedAt),
			Revoked:           p.RevokedAt.Valid,
		})
	}
	envs, err := h.q.ListEnvironmentsForApp(r.Context(), app.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	envViews := make([]EnvView, 0, len(envs))
	for _, env := range envs {
		envViews = append(envViews, h.envView(r.Context(), env))
	}
	h.renderPage(r, w, "TokensPage", appName+" · deploy auth", "workspaces", false, httpx.Props{
		"wsName":       wsName,
		"appName":      appName,
		"appRepo":      app.Repo,
		"tokens":       views,
		"oidcPolicies": oidcViews,
		"envs":         envViews,
	})
}

func (h *Handler) createOIDCPolicy(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	repo, err := oidc.NormalizeRepository(r.FormValue("repository"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	var envID pgtype.UUID
	if v := strings.TrimSpace(r.FormValue("environment_id")); v != "" {
		id, err := deploy.ParseUUID(v)
		if err != nil {
			badRequest(w, "invalid environment id")
			return
		}
		envs, err := h.q.ListEnvironmentsForApp(r.Context(), app.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		owned := false
		for _, env := range envs {
			if env.ID == id {
				owned = true
				break
			}
		}
		if !owned {
			badRequest(w, "environment does not belong to this app")
			return
		}
		envID = id
	}
	refPattern := strings.TrimSpace(r.FormValue("ref_pattern"))
	ghEnv := strings.TrimSpace(r.FormValue("github_environment"))
	actor := strings.TrimSpace(r.FormValue("actor"))
	if _, err := h.q.CreateOIDCTrustPolicy(r.Context(), store.CreateOIDCTrustPolicyParams{
		AppID:             app.ID,
		EnvironmentID:     envID,
		Repository:        repo,
		RefPattern:        refPattern,
		GithubEnvironment: ghEnv,
		Actor:             actor,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/tokens")
}

func (h *Handler) revokeOIDCPolicy(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid oidc policy id")
		return
	}
	if err := h.q.RevokeOIDCTrustPolicy(r.Context(), store.RevokeOIDCTrustPolicyParams{
		ID:    id,
		AppID: app.ID,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/tokens")
}

func (h *Handler) newTokenForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	envs, err := h.q.ListEnvironmentsForApp(r.Context(), app.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]EnvView, 0, len(envs))
	for _, env := range envs {
		views = append(views, h.envView(r.Context(), env))
	}
	h.renderPage(r, w, "NewTokenForm", "New deploy token", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envs": views})
}

func (h *Handler) createToken(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	var envID pgtype.UUID
	if v := strings.TrimSpace(r.FormValue("environment_id")); v != "" {
		id, err := deploy.ParseUUID(v)
		if err != nil {
			badRequest(w, "invalid environment id")
			return
		}
		envID = id
	}
	plain, hash, err := deploy.NewToken()
	if err != nil {
		serverError(w, err)
		return
	}
	if _, err := h.q.CreateDeployToken(r.Context(), store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: hash, EnvironmentID: envID,
	}); err != nil {
		serverError(w, err)
		return
	}
	// Show the plain token exactly once; only the hash is stored.
	h.renderPage(r, w, "SecretPage", "Deploy token", "workspaces", false, httpx.Props{
		"title":     "Deploy token",
		"secret":    plain,
		"backURL":   "/workspaces/" + wsName + "/apps/" + appName + "/tokens",
		"backLabel": "Back to tokens",
	})
}

func (h *Handler) revokeToken(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	app, err := h.requireApp(r, wsName, appName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid token id")
		return
	}
	if err := h.q.RevokeDeployToken(r.Context(), store.RevokeDeployTokenParams{ID: id, AppID: app.ID}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/tokens")
}

// ---- agent registration ----

func (h *Handler) newAgentForm(w http.ResponseWriter, r *http.Request) {
	h.renderPage(r, w, "NewAgentForm", "Register agent", "clusters", false, nil)
}

func (h *Handler) previewAgent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	if cluster == "" {
		badRequest(w, "cluster is required")
		return
	}
	h.renderPage(r, w, "ConfirmAgent", "Confirm agent", "clusters", false, httpx.Props{"cluster": cluster})
}

func (h *Handler) createAgent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	if cluster == "" {
		badRequest(w, "cluster is required")
		return
	}
	plain, hash, err := deploy.NewToken()
	if err != nil {
		serverError(w, err)
		return
	}
	version := "v0.1.0"
	if _, err := h.q.UpsertAgent(r.Context(), store.UpsertAgentParams{
		Cluster: cluster, AgentTokenHash: hash, Version: &version,
	}); err != nil {
		serverError(w, err)
		return
	}
	h.renderPage(r, w, "SecretPage", "Agent token", "clusters", false, httpx.Props{
		"title":     "Agent token",
		"secret":    plain,
		"backURL":   "/clusters",
		"backLabel": "Back to clusters",
	})
}
