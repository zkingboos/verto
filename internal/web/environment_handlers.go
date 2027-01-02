package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// ---- environment ----

func (h *Handler) newEnvironmentForm(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	if _, err := h.requireApp(r, wsName, appName); err != nil {
		notFound(w, r, err)
		return
	}
	h.renderPage(r, w, "NewEnvironmentForm", "New environment", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName})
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
	branch, err := deploy.ValidateBranch(r.FormValue("branch"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	imageTemplate, err := deploy.ValidateImageTemplate(r.FormValue("image_template"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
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
	h.renderPage(r, w, "ConfirmEnvironment", "Confirm environment", "workspaces", false, httpx.Props{
		"wsName":        wsName,
		"appName":       appName,
		"name":          name,
		"mode":          mode,
		"namespace":     namespace,
		"branch":        branch,
		"imageTemplate": imageTemplate,
	})
}

func (h *Handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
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
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	namespace := strings.TrimSpace(r.FormValue("namespace"))
	branch, err := deploy.ValidateBranch(r.FormValue("branch"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	imageTemplate, err := deploy.ValidateImageTemplate(r.FormValue("image_template"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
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
		AppID:         app.ID,
		Name:          name,
		Namespace:     namespace,
		Mode:          mode,
		Branch:        branch,
		ImageTemplate: imageTemplate,
	})
	if err != nil {
		if isUniqueViolation(err) {
			if strings.Contains(err.Error(), "environments_app_branch_unique_idx") {
				badRequest(w, "branch "+branch+" is already bound to another environment in app "+appName)
				return
			}
			badRequest(w, "environment "+name+" already exists for app "+appName)
			return
		}
		serverError(w, err)
		return
	}
	// Managed provisioning: resolve the 2-layer service provider (in-cluster
	// via agent RPC > external provider > central env fallback) for each data
	// service. A failure here does not roll back the environment — resources
	// can be re-provisioned idempotently.
	if h.prov != nil {
		if _, err := h.prov.EnsureForCluster(r.Context(), env.ID, ws.Cluster, wsName, appName, name); err != nil {
			log.Printf("provisioning environment %s/%s (cluster %s): %v", wsName, name, ws.Cluster, err)
		}
	}
	if h.integ.GlitchTipEnabled(r.Context()) {
		if _, err := h.integ.EnsureGlitchTip(r.Context(), env.ID, wsName, appName, name); err != nil {
			log.Printf("glitchtip provisioning environment %s/%s: %v", wsName, name, err)
		}
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName)
}

func (h *Handler) updateEnvironmentBinding(w http.ResponseWriter, r *http.Request) {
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
	branch, err := deploy.ValidateBranch(r.FormValue("branch"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	imageTemplate, err := deploy.ValidateImageTemplate(r.FormValue("image_template"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	if _, err := h.q.UpdateEnvironmentBinding(r.Context(), store.UpdateEnvironmentBindingParams{
		ID:            env.ID,
		Branch:        branch,
		ImageTemplate: imageTemplate,
	}); err != nil {
		if isUniqueViolation(err) {
			badRequest(w, "branch "+branch+" is already bound to another environment in app "+appName)
			return
		}
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

// switchRedisIsolation moves the environment's Redis between key-prefix and
// one-logical-database isolation. It is the only way an existing environment
// changes mode, and it never moves data: the form must carry confirm=1, which
// the UI only sends after showing the consequences (provision.RedisSwitchWarning).
func (h *Handler) switchRedisIsolation(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if h.prov == nil {
		badRequest(w, "managed provisioning is not configured")
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	to := r.FormValue("mode")
	if to != provision.RedisIsolationDatabase && to != provision.RedisIsolationPrefix {
		badRequest(w, "mode must be database or prefix")
		return
	}
	if to == provision.RedisIsolationPrefix && !can(r, rbac.ProjectDelete) {
		h.forbidden(w, r, rbac.ProjectDelete) // deletes the database's keys
		return
	}
	if r.FormValue("confirm") != "1" {
		badRequest(w, "confirm the data consequences first: "+map[string]string{
			provision.RedisIsolationDatabase: provision.RedisSwitchWarning,
			provision.RedisIsolationPrefix:   provision.RedisSwitchBackWarning,
		}[to])
		return
	}
	resources, err := h.q.ListManagedResourcesForEnvironment(r.Context(), env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	var res *store.ManagedResource
	for i := range resources {
		if resources[i].Kind == "redis" {
			res = &resources[i]
		}
	}
	if res == nil {
		badRequest(w, "this environment has no managed Redis")
		return
	}
	if _, err := h.prov.SwitchRedisIsolation(r.Context(), *res, ws.Cluster, wsName, appName, envName, to); err != nil {
		log.Printf("switch redis isolation %s/%s/%s to %s: %v", wsName, appName, envName, to, err)
		if provision.IsRedisDatabaseACLUnsupported(err) || provision.IsRedisDefaultUserOpen(err) || strings.Contains(err.Error(), "no free logical database") {
			badRequest(w, "not switched, the environment keeps its current isolation: "+err.Error())
			return
		}
		badRequest(w, "switching failed; the details are in the central's log")
		return
	}
	redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
}

func (h *Handler) triggerEnvironmentDeploy(w http.ResponseWriter, r *http.Request) {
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
	ref := deploy.NormalizeBranch(r.FormValue("ref"))
	if ref == "" {
		ref = env.Branch
	}
	if ref == "" {
		badRequest(w, "ref or commit SHA is required (bind a branch on this environment or specify ref)")
		return
	}
	ref, err = deploy.ValidateRef(ref)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	image, err := deploy.ValidateImageRef(r.FormValue("image"))
	if err != nil {
		badRequest(w, err.Error())
		return
	}

	// Validate the recipe is reachable from the configured recipe source
	// (GitHub repo or local recipe root) before enqueueing the rollout job.
	if h.recipes != nil {
		if _, err := h.recipes.Load(r.Context(), app.Repo, app.RecipePath, ref); err != nil {
			log.Printf("ui deploy recipe load failed for %s/%s/%s (repo=%s ref=%s): %v", wsName, appName, envName, app.Repo, ref, err)
			http.Error(w, "failed to load deployment recipe for this ref; verify repository access and recipe path", http.StatusBadGateway)
			return
		}
	}

	actor := "ui"
	if ra := auth.RequestAuthFromContext(r.Context()); ra.Authenticated && ra.User.Login != "" {
		actor = ra.User.Login
	}

	svc := deploy.NewService(h.q)
	res, err := svc.CreateDirect(r.Context(), deploy.CreateDirectInput{
		AppID:         app.ID,
		AppName:       app.Name,
		EnvironmentID: env.ID,
		EnvName:       env.Name,
		Branch:        env.Branch,
		ImageTemplate: env.ImageTemplate,
		BaseDomain:    ws.BaseDomain,
		Cluster:       ws.Cluster,
		Ref:           ref,
		Image:         image,
		Actor:         actor,
	})
	if err != nil {
		if errors.Is(err, deploy.ErrMissingSHA) || errors.Is(err, deploy.ErrInvalidInput) {
			badRequest(w, err.Error())
			return
		}
		serverError(w, err)
		return
	}
	if !can(r, rbac.ProjectDeploysRead) { // may start deploys but not open them
		redirect(w, r, "/workspaces/"+wsName+"/apps/"+appName+"/environments/"+envName)
		return
	}
	redirect(w, r, "/deploys/"+res.DeployID)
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
	if pol, err := h.integ.AccessPolicy(ctx, env.ID); err == nil && pol != nil && pol.Provider != "public" {
		view.AccessAppID = pol.AppID
	}
	if ints, err := h.integ.Integrations(ctx, env.ID); err == nil {
		for _, in := range ints {
			view.Integrations = append(view.Integrations, IntegrationView{Kind: in.Kind, ExternalID: in.ExternalID})
		}
	}
	h.renderPage(r, w, "RemoveEnvironment", "Remove "+envName, "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "view": view})
}

func (h *Handler) removeEnvironment(w http.ResponseWriter, r *http.Request) {
	wsName := chi.URLParam(r, "workspace")
	appName := chi.URLParam(r, "app")
	envName := chi.URLParam(r, "env")
	ws, _, env, err := h.requireEnvironment(r, wsName, appName, envName)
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
		if err := h.prov.TeardownForCluster(ctx, ws.Cluster, resources); err != nil {
			errs = append(errs, fmt.Errorf("provisioned data: %w", err))
		}
	}
	if err := h.integ.TeardownForWorkspace(ctx, env.ID, wsName); err != nil {
		errs = append(errs, fmt.Errorf("integrations: %w", err))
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
	h.renderPage(r, w, "DomainForm", "Add domain", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "autoHost": envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)})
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
	h.renderPage(r, w, "ConfirmDomain", "Confirm domain", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "host": host, "path": path, "autoHost": autoHost})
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
	if taken, err := h.hostBelongsToOthers(r, env, host); err != nil {
		serverError(w, err)
		return
	} else if taken {
		badRequest(w, "host "+host+" is already used by another project")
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

// hostBelongsToOthers reports whether host already serves an environment of a
// project whose domains the subject may not manage. Without this check a
// domain manager could route another project's hostname to their own.
func (h *Handler) hostBelongsToOthers(r *http.Request, env store.Environment, host string) (bool, error) {
	targets, err := access.Resolve(r.Context(), h.q, host)
	if err != nil {
		return false, err
	}
	subject := rbac.SubjectFrom(r.Context())
	for _, t := range targets {
		if t.EnvironmentID != env.ID && !subject.Can(rbac.ProjectDomainsManage, t.Resource) {
			return true, nil
		}
	}
	return false, nil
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
	h.renderPage(r, w, "ConfirmDeleteDomain", "Remove domain", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "id": deploy.UUIDString(dom.ID), "host": dom.Host, "path": dom.Path})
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
