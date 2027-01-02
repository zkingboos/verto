package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

// MountOnboarding registers the create/register routes (forms + confirmation
// steps). Every creation goes through a preview/confirm pair, per the design.
func (h *Handler) MountOnboarding(r chi.Router) {
	// workspace
	r.Get("/workspaces/new", h.newWorkspaceForm)
	r.Post("/workspaces/preview", h.previewWorkspace)
	r.Post("/workspaces", h.createWorkspace)
	// app
	r.Get("/workspaces/{workspace}/apps/new", h.newAppForm)
	r.Post("/workspaces/{workspace}/apps/preview", h.previewApp)
	r.Post("/workspaces/{workspace}/apps", h.createApp)
	// environment
	r.Get("/workspaces/{workspace}/apps/{app}/environments/new", h.newEnvironmentForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/preview", h.previewEnvironment)
	r.Post("/workspaces/{workspace}/apps/{app}/environments", h.createEnvironment)
	// deploy tokens
	r.Get("/workspaces/{workspace}/apps/{app}/tokens", h.tokensPage)
	r.Get("/workspaces/{workspace}/apps/{app}/tokens/new", h.newTokenForm)
	r.Post("/workspaces/{workspace}/apps/{app}/tokens", h.createToken)
	r.Post("/workspaces/{workspace}/apps/{app}/tokens/{id}/revoke", h.revokeToken)
	// agent registration
	r.Get("/clusters/new", h.newAgentForm)
	r.Post("/clusters/preview", h.previewAgent)
	r.Post("/clusters", h.createAgent)
	// per-environment access (Cloudflare Access)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/access", h.accessForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/access/preview", h.previewAccess)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/access", h.applyAccess)
	// per-environment variables
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/variables", h.upsertVariable)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/variables/delete", h.deleteVariable)
	// per-environment custom domains
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/new", h.domainForm)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/preview", h.previewDomain)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains", h.createDomain)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/{id}/delete", h.confirmDeleteDomain)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/domains/{id}/delete", h.deleteDomain)
	// environment removal (confirmation + provisioning/integration teardown)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/delete", h.confirmRemoveEnvironment)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/delete", h.removeEnvironment)
}

func redirect(w http.ResponseWriter, r *http.Request, url string) {
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// ---- workspace ----

func (h *Handler) newWorkspaceForm(w http.ResponseWriter, r *http.Request) {
	clusters, err := h.q.ListRegisteredClusters(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	domains, err := h.q.ListManagedDomains(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	options := make([]string, 0, len(domains))
	for _, d := range domains {
		options = append(options, d.Host)
	}
	render(r, w, NewWorkspaceForm(h.chrome(r), clusters, options))
}

func (h *Handler) previewWorkspace(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	domain := strings.TrimSpace(r.FormValue("base_domain"))
	if name == "" || cluster == "" || domain == "" {
		badRequest(w, "name, cluster and base domain are required")
		return
	}
	if msg := h.validateWorkspaceDomain(r.Context(), cluster, domain); msg != "" {
		badRequest(w, msg)
		return
	}
	render(r, w, ConfirmWorkspace(h.chrome(r), name, cluster, domain))
}

// validateWorkspaceDomain enforces pre-existing values: the cluster must have
// a registered agent and the base domain must be registered in the domains
// registry. Domains are not bound to a cluster: the automatic hostname carries
// the cluster (<app>-<env>-<cluster>.<domain>), so the same domain works on
// any cluster without collisions.
// Returns an empty string when valid, a user-facing message otherwise.
func (h *Handler) validateWorkspaceDomain(ctx context.Context, cluster, domain string) string {
	if _, err := h.q.GetAgentByCluster(ctx, cluster); err != nil {
		return "cluster " + cluster + " has no registered agent; register one under Clusters first"
	}
	if _, err := h.q.GetManagedDomainByHost(ctx, domain); err != nil {
		return "base domain " + domain + " is not registered; add it under Domains first"
	}
	return ""
}

func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	cluster := strings.TrimSpace(r.FormValue("cluster"))
	domain := strings.TrimSpace(r.FormValue("base_domain"))
	if name == "" || cluster == "" || domain == "" {
		badRequest(w, "name, cluster and base domain are required")
		return
	}
	if msg := h.validateWorkspaceDomain(r.Context(), cluster, domain); msg != "" {
		badRequest(w, msg)
		return
	}
	_, err := h.q.CreateWorkspace(r.Context(), store.CreateWorkspaceParams{
		Name: name, Cluster: cluster, BaseDomain: domain,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "workspace "+name+" already exists")
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+name)
}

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

// ---- environment ----

func (h *Handler) newEnvironmentForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	if _, err := h.requireApp(r, wsName, appName); err != nil {
		notFound(w, r, err)
		return
	}
	render(r, w, NewEnvironmentForm(h.chrome(r), wsName, appName))
}

func (h *Handler) previewEnvironment(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	if _, err := h.requireApp(r, wsName, appName); err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	namespace := strings.TrimSpace(r.FormValue("namespace"))
	if name == "" {
		badRequest(w, "name is required")
		return
	}
	if mode != "auto" && mode != "manual" {
		mode = "auto"
	}
	if namespace == "" {
		namespace = wsName + "-" + name
	}
	render(r, w, ConfirmEnvironment(h.chrome(r), wsName, appName, name, mode, namespace))
}

func (h *Handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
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
	name := strings.TrimSpace(r.FormValue("name"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	namespace := strings.TrimSpace(r.FormValue("namespace"))
	if name == "" {
		badRequest(w, "name is required")
		return
	}
	if mode != "auto" && mode != "manual" {
		mode = "auto"
	}
	if namespace == "" {
		namespace = wsName + "-" + name
	}
	env, err := h.q.CreateEnvironment(r.Context(), store.CreateEnvironmentParams{
		AppID: app.ID, Name: name, Namespace: namespace, Mode: mode,
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "environment "+name+" already exists for app "+appName)
			return
		}
		serverError(w, err)
		return
	}
	// Managed provisioning: create the environment's database/user and Redis
	// ACL user when the central has admin endpoints configured. A failure
	// here does not roll back the environment — the resource can be
	// re-provisioned later (Ensure is idempotent).
	if h.prov != nil && h.prov.Enabled() {
		if _, err := h.prov.Ensure(r.Context(), env.ID, wsName, appName, name); err != nil {
			log.Printf("provisioning environment %s/%s: %v", wsName, name, err)
		}
	}
	if h.integ != nil && h.integ.GlitchTipEnabled(r.Context()) {
		if _, err := h.integ.EnsureGlitchTip(r.Context(), env.ID, wsName, appName, name); err != nil {
			log.Printf("glitchtip provisioning environment %s/%s: %v", wsName, name, err)
		}
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName)
}

// ---- variables ----

func (h *Handler) upsertVariable(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	value := r.FormValue("value")
	if err := provision.ValidateVariableKey(key); err != nil {
		badRequest(w, err.Error())
		return
	}
	if _, err := h.q.UpsertEnvironmentVariable(r.Context(), store.UpsertEnvironmentVariableParams{
		EnvironmentID: env.ID, Key: key, Value: value,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

func (h *Handler) deleteVariable(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	if key == "" {
		badRequest(w, "key is required")
		return
	}
	if err := h.q.DeleteEnvironmentVariable(r.Context(), store.DeleteEnvironmentVariableParams{
		EnvironmentID: env.ID, Key: key,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

// ---- environment removal ----

func (h *Handler) confirmRemoveEnvironment(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	view := RemoveEnvironmentView{Environment: env.Name}
	ctx := r.Context()
	resources, err := h.q.ListManagedResourcesForEnvironment(ctx, env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	for _, res := range resources {
		view.Resources = append(view.Resources, ResourceView{Kind: res.Kind, Name: res.Name, Ref: orDash(&res.Ref)})
	}
	vars, err := h.q.ListEnvironmentVariablesForEnvironment(ctx, env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	view.Variables = len(vars)
	domains, err := h.q.ListEnvironmentDomainsForEnvironment(ctx, env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	view.Domains = len(domains)
	if h.integ != nil {
		if pol, err := h.integ.AccessPolicy(ctx, env.ID); err == nil && pol != nil && pol.Provider != "public" {
			view.AccessAppID = pol.AppID
		}
		if ints, err := h.integ.Integrations(ctx, env.ID); err == nil {
			for _, in := range ints {
				view.Integrations = append(view.Integrations, IntegrationView{Kind: in.Kind, ExternalID: in.ExternalID, Value: in.Value})
			}
		}
	}
	render(r, w, RemoveEnvironment(h.chrome(r), wsName, appName, envName, view))
}

func (h *Handler) removeEnvironment(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	if strings.TrimSpace(r.FormValue("confirm")) != env.Name {
		badRequest(w, "type "+env.Name+" to confirm removal")
		return
	}
	ctx := r.Context()
	resources, err := h.q.ListManagedResourcesForEnvironment(ctx, env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	var errs []error
	if h.prov != nil && len(resources) > 0 {
		if err := h.prov.Teardown(ctx, resources); err != nil {
			errs = append(errs, fmt.Errorf("provisioned data: %w", err))
		}
	}
	if h.integ != nil {
		if err := h.integ.Teardown(ctx, env.ID); err != nil {
			errs = append(errs, fmt.Errorf("integrations: %w", err))
		}
	}
	if len(errs) > 0 {
		err := errors.Join(errs...)
		log.Printf("environment removal %s/%s/%s failed during teardown: %v", wsName, appName, envName, err)
		http.Error(w, "teardown failed, environment not removed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if err := h.q.DeleteEnvironment(ctx, env.ID); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName)
}

// ---- domains ----

var domainHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// normalizeDomain validates and canonicalizes a custom domain host/path pair.
func normalizeDomain(host, path string) (string, string, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", "", errors.New("host is required")
	}
	if len(host) > 253 || !domainHostPattern.MatchString(host) {
		return "", "", errors.New("host must be a lowercase DNS name without scheme, port or wildcard")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " \t\r\n?#") || len(path) > 200 {
		return "", "", errors.New("path must start with / and contain no whitespace, query or fragment")
	}
	return host, path, nil
}

// validateDomain checks the domain and rejects a duplicate of the automatic
// environment hostname/path.
func (h *Handler) validateDomainForEnv(r *http.Request, env store.Environment, host, path, autoHost string) (string, string, error) {
	host, path, err := normalizeDomain(host, path)
	if err != nil {
		return "", "", err
	}
	if host == strings.ToLower(autoHost) && path == "/" {
		return "", "", errors.New("host " + host + " with path / is already the automatic environment hostname")
	}
	return host, path, nil
}

func (h *Handler) domainForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	render(r, w, DomainForm(h.chrome(r), wsName, appName, envName, envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)))
}

func (h *Handler) previewDomain(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	autoHost := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	host, path, err := h.validateDomainForEnv(r, env, r.FormValue("host"), r.FormValue("path"), autoHost)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	render(r, w, ConfirmDomain(h.chrome(r), wsName, appName, envName, host, path, autoHost))
}

func (h *Handler) createDomain(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	autoHost := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	host, path, err := h.validateDomainForEnv(r, env, r.FormValue("host"), r.FormValue("path"), autoHost)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if _, err := h.q.CreateEnvironmentDomain(r.Context(), store.CreateEnvironmentDomainParams{
		EnvironmentID: env.ID, Host: host, Path: path,
	}); err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "domain "+host+path+" already configured for environment "+envName)
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

func (h *Handler) confirmDeleteDomain(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid domain id")
		return
	}
	dom, err := h.q.GetEnvironmentDomain(r.Context(), store.GetEnvironmentDomainParams{ID: id, EnvironmentID: env.ID})
	if err != nil {
		notFound(w, r, err)
		return
	}
	render(r, w, ConfirmDeleteDomain(h.chrome(r), wsName, appName, envName, deploy.UUIDString(dom.ID), dom.Host, dom.Path))
}

func (h *Handler) deleteDomain(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	_, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid domain id")
		return
	}
	if err := h.q.DeleteEnvironmentDomain(r.Context(), store.DeleteEnvironmentDomainParams{ID: id, EnvironmentID: env.ID}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

// ---- access ----

// requireEnvironment resolves workspace, app and environment by name.
func (h *Handler) requireEnvironment(r *http.Request, wsName, appName, envName string) (store.Workspace, store.App, store.Environment, error) {
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		return store.Workspace{}, store.App{}, store.Environment{}, err
	}
	app, err := h.q.GetAppByWorkspaceIDAndName(r.Context(), store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: appName,
	})
	if err != nil {
		return store.Workspace{}, store.App{}, store.Environment{}, err
	}
	env, err := h.q.GetEnvironmentByName(r.Context(), store.GetEnvironmentByNameParams{
		AppID: app.ID, Name: envName,
	})
	if err != nil {
		return store.Workspace{}, store.App{}, store.Environment{}, err
	}
	return ws, app, env, nil
}

func (h *Handler) currentAccessView(ctx context.Context, ws store.Workspace, app store.App, env store.Environment) AccessView {
	access := AccessView{
		Provider:          "public",
		Hostname:          envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster),
		CloudflareEnabled: h.integ != nil && h.integ.CloudflareEnabled(ctx),
	}
	if h.integ != nil {
		if pol, err := h.integ.AccessPolicy(ctx, env.ID); err == nil && pol != nil {
			access.Provider = pol.Provider
			access.AllowedEmails = pol.AllowedEmails
			access.AppID = pol.AppID
		}
	}
	return access
}

func (h *Handler) accessForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	cur := h.currentAccessView(r.Context(), ws, app, env)
	render(r, w, AccessForm(h.chrome(r), wsName, appName, envName, cur))
}

func (h *Handler) previewAccess(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	provider := strings.TrimSpace(r.FormValue("provider"))
	emails := strings.TrimSpace(r.FormValue("allowed_emails"))
	if err := validateAccess(provider, emails); err != nil {
		badRequest(w, err.Error())
		return
	}
	hostname := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	canonical := ""
	if provider != "public" {
		_, canonical, _ = integrations.ParseAllowList(emails)
	}
	render(r, w, ConfirmAccess(h.chrome(r), wsName, appName, envName, provider, canonical, hostname))
}

func (h *Handler) applyAccess(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, app, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	provider := strings.TrimSpace(r.FormValue("provider"))
	emails := strings.TrimSpace(r.FormValue("allowed_emails"))
	if err := validateAccess(provider, emails); err != nil {
		badRequest(w, err.Error())
		return
	}
	hostname := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	if _, err := h.integ.ApplyAccess(r.Context(), env.ID, appName+" "+envName, hostname, provider, emails); err != nil {
		if errors.Is(err, integrations.ErrInvalidProvider) ||
			errors.Is(err, integrations.ErrNoAllowedEmails) ||
			errors.Is(err, integrations.ErrCloudflareNotConfigured) ||
			errors.Is(err, integrations.ErrGitHubIDPNotConfigured) ||
			errors.Is(err, integrations.ErrGoogleIDPNotConfigured) {
			badRequest(w, err.Error())
			return
		}
		var parseErr error
		if _, _, parseErr = integrations.ParseAllowList(emails); parseErr != nil {
			badRequest(w, parseErr.Error())
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

// validateAccess checks the provider and allow list before previewing/applying.
func validateAccess(provider, emails string) error {
	switch provider {
	case "public":
		return nil
	case "otp", "github", "google":
		rules, _, err := integrations.ParseAllowList(emails)
		if err != nil {
			return err
		}
		if len(rules) == 0 {
			return integrations.ErrNoAllowedEmails
		}
		return nil
	default:
		return integrations.ErrInvalidProvider
	}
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

// ---- helpers ----

// requireApp resolves workspace+app by name, returning the app row.
func (h *Handler) requireApp(r *http.Request, wsName, appName string) (store.App, error) {
	ws, err := h.q.GetWorkspaceByName(r.Context(), wsName)
	if err != nil {
		return store.App{}, err
	}
	return h.q.GetAppByWorkspaceIDAndName(r.Context(), store.GetAppByWorkspaceIDAndNameParams{
		WorkspaceID: ws.ID, Name: appName,
	})
}

// isUniqueViolation reports a Postgres unique-constraint violation (23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func badRequest(w http.ResponseWriter, msg string) {
	http.Error(w, msg, http.StatusBadRequest)
}
