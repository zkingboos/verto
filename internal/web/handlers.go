// Package web serves the server-rendered UI (templ): workspaces, apps,
// environments, clusters and the live deploy timeline. Read-only in this
// phase; mutations (create workspace/app/token) come with onboarding.
package web

import (
	"context"
	"net/http"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

type Handler struct {
	q    *store.Queries
	prov *provision.Manager
}

func NewHandler(q *store.Queries, prov *provision.Manager) *Handler {
	return &Handler{q: q, prov: prov}
}

// Mount registers the UI routes on the given router.
func (h *Handler) Mount(r chi.Router) {
	r.Get("/", h.workspaces)
	r.Get("/clusters", h.clusters)
	r.Get("/workspaces/{workspace}", h.workspace)
	r.Get("/workspaces/{workspace}/apps/{app}", h.app)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}", h.environment)
	r.Get("/deploys/{id}", h.deploy)
	r.Handle("/assets/app.css", http.HandlerFunc(serveCSS))
}

func (h *Handler) workspaces(w http.ResponseWriter, r *http.Request) {
	wsList, err := h.q.ListWorkspaces(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]WorkspaceView, 0, len(wsList))
	for _, ws := range wsList {
		apps, err := h.q.ListAppsForWorkspace(r.Context(), ws.Name)
		if err != nil {
			serverError(w, err)
			return
		}
		views = append(views, WorkspaceView{
			Name:     ws.Name,
			Cluster:  ws.Cluster,
			AppCount: len(apps),
		})
	}
	census, err := h.agentCensus(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	render(r, w, WorkspacesPage(views, census))
}

func (h *Handler) clusters(w http.ResponseWriter, r *http.Request) {
	agents, err := h.q.ListAgents(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]AgentView, 0, len(agents))
	census := AgentCensus{Total: len(agents)}
	for _, ag := range agents {
		online := agentOnline(ag.LastSeen)
		if online {
			census.Online++
		}
		version := "—"
		if ag.Version != nil && *ag.Version != "" {
			version = *ag.Version
		}
		status := "disconnected"
		if online {
			status = "connected (outbound)"
		}
		views = append(views, AgentView{
			Cluster:  ag.Cluster,
			Version:  version,
			Status:   status,
			Online:   online,
			LastSeen: timeAgo(ag.LastSeen),
		})
	}
	render(r, w, ClustersPage(views, census))
}

func (h *Handler) workspace(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), name)
	if err != nil {
		notFound(w, r, err)
		return
	}
	apps, err := h.q.ListAppsForWorkspace(r.Context(), name)
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]AppView, 0, len(apps))
	for _, app := range apps {
		envs, err := h.q.ListEnvironmentsForApp(r.Context(), app.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		views = append(views, AppView{
			Name:     app.Name,
			Repo:     app.Repo,
			EnvCount: len(envs),
		})
	}
	render(r, w, WorkspacePage(WorkspaceView{
		Name:     ws.Name,
		Cluster:  ws.Cluster,
		AppCount: len(views),
	}, views))
}

func (h *Handler) app(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	app, err := h.q.GetAppByWorkspaceIDAndName(r.Context(), store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: appName,
	})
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
	render(r, w, AppPage(wsName, app.Name, app.Repo, views))
}

func (h *Handler) environment(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	app, err := h.q.GetAppByWorkspaceIDAndName(r.Context(), store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: appName,
	})
	if err != nil {
		notFound(w, r, err)
		return
	}
	env, err := h.q.GetEnvironmentByName(r.Context(), store.GetEnvironmentByNameParams{
		AppID: app.ID, Name: envName,
	})
	if err != nil {
		notFound(w, r, err)
		return
	}
	deploys, err := h.q.ListDeploysForEnvironment(r.Context(), store.ListDeploysForEnvironmentParams{
		EnvironmentID: env.ID, Limit: 50,
	})
	if err != nil {
		serverError(w, err)
		return
	}
	rows := make([]DeployRow, 0, len(deploys))
	for _, d := range deploys {
		rows = append(rows, DeployRow{
			ID:    deploy.UUIDString(d.ID),
			SHA:   shortSHA(d.Sha),
			State: d.State,
			Actor: orDash(d.Actor),
			When:  timeAgo(d.CreatedAt),
		})
	}
	resources, err := h.q.ListManagedResourcesForEnvironment(r.Context(), env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	resourceViews := make([]ResourceView, 0, len(resources))
	for _, res := range resources {
		resourceViews = append(resourceViews, ResourceView{
			Kind: res.Kind,
			Name: res.Name,
			Ref:  orDash(&res.Ref),
		})
	}
	render(r, w, EnvironmentPage(wsName, appName, h.envView(r.Context(), env), resourceViews, rows))
}

func (h *Handler) deploy(w http.ResponseWriter, r *http.Request) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d, err := h.q.GetDeployDetail(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	events, err := h.q.ListDeployEvents(r.Context(), id)
	if err != nil {
		serverError(w, err)
		return
	}
	eventViews := make([]EventView, 0, len(events))
	for _, e := range events {
		eventViews = append(eventViews, EventView{
			Stage:  e.Stage,
			Detail: orDash(e.Detail),
			When:   e.CreatedAt.Time.UTC().Format("15:04:05"),
		})
	}
	inFlight := d.State == deploy.StatePending || d.State == deploy.StateClaimed || d.State == deploy.StateRunning
	render(r, w, DeployPage(DeployDetailView{
		ID:            deploy.UUIDString(d.ID),
		WorkspaceName: d.WorkspaceName,
		AppName:       d.AppName,
		EnvName:       d.EnvName,
		Namespace:     d.Namespace,
		SHA:           d.Sha,
		Image:         d.Image,
		State:         d.State,
		Actor:         orDash(d.Actor),
		RunURL:        orDash(d.RunUrl),
		Created:       timeAgo(d.CreatedAt),
		Refresh:       inFlight,
		Events:        eventViews,
	}))
}

// envView builds an environment card enriched with its latest deploy.
func (h *Handler) envView(ctx context.Context, env store.Environment) EnvView {
	view := EnvView{
		ID:        deploy.UUIDString(env.ID),
		Name:      env.Name,
		Namespace: env.Namespace,
		Mode:      env.Mode,
	}
	deploys, err := h.q.ListDeploysForEnvironment(ctx, store.ListDeploysForEnvironmentParams{
		EnvironmentID: env.ID, Limit: 1,
	})
	if err == nil && len(deploys) > 0 {
		view.LatestSHA = shortSHA(deploys[0].Sha)
		view.LatestState = deploys[0].State
		view.LatestWhen = timeAgo(deploys[0].CreatedAt)
	}
	return view
}

func (h *Handler) agentCensus(ctx context.Context) (AgentCensus, error) {
	agents, err := h.q.ListAgents(ctx)
	if err != nil {
		return AgentCensus{}, err
	}
	census := AgentCensus{Total: len(agents)}
	for _, ag := range agents {
		if agentOnline(ag.LastSeen) {
			census.Online++
		}
	}
	return census, nil
}

func render(r *http.Request, w http.ResponseWriter, cmp templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := cmp.Render(r.Context(), w); err != nil {
		serverError(w, err)
	}
}

func serverError(w http.ResponseWriter, err error) {
	http.Error(w, "internal error: "+err.Error(), http.StatusInternalServerError)
}

func notFound(w http.ResponseWriter, r *http.Request, err error) {
	if err == pgx.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	serverError(w, err)
}
