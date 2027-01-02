package web

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// ---- app ----

func (h *Handler) newAppForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	if _, err := h.q.GetWorkspaceByName(r.Context(), wsName); err != nil {
		notFound(w, r, err)
		return
	}
	render(r, w, NewAppForm(h.chrome(r), wsName))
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
	render(r, w, ConfirmApp(h.chrome(r), wsName, name, repo, recipe, image))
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
	_, err = h.q.CreateApp(r.Context(), store.CreateAppParams{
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
	render(r, w, TokensPage(h.chrome(r), wsName, appName, views))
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
	render(r, w, NewTokenForm(h.chrome(r), wsName, appName, views))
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
	render(r, w, SecretPage(h.chrome(r), "Deploy token", plain,
		"/workspaces/"+wsName+"/apps/"+appName+"/tokens", "Back to tokens"))
}

func (h *Handler) revokeToken(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	if _, err := h.requireApp(r, wsName, appName); err != nil {
		notFound(w, r, err)
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid token id")
		return
	}
	if err := h.q.RevokeDeployToken(r.Context(), id); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/tokens")
}

// ---- agent registration ----

func (h *Handler) newAgentForm(w http.ResponseWriter, r *http.Request) {
	render(r, w, NewAgentForm(h.chrome(r)))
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
	render(r, w, ConfirmAgent(h.chrome(r), cluster))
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
	render(r, w, SecretPage(h.chrome(r), "Agent token", plain, "/clusters", "Back to clusters"))
}
