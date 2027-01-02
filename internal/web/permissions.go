package web

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/oullin/inertia-go/core/inertia"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// guard decides whether the request's subject may use a route. The resource
// comes from the route parameters.
type guard func(r *http.Request, s rbac.Subject, res rbac.Resource) bool

// route declares one route's authorization and its name in the audit trail.
type route struct {
	allow     guard
	requires  string // permission shown on the 403 page
	action    string
	resource  string
	auditRead bool // record this GET: it exposes customer data
}

func need(permission, action, resource string) route {
	return route{requires: permission, action: action, resource: resource,
		allow: func(_ *http.Request, s rbac.Subject, res rbac.Resource) bool { return s.Can(permission, res) }}
}

func needAny(action, resource string, permissions ...string) route {
	return route{requires: strings.Join(permissions, " or "), action: action, resource: resource,
		allow: func(_ *http.Request, s rbac.Subject, res rbac.Resource) bool {
			for _, p := range permissions {
				if s.Can(p, res) {
					return true
				}
			}
			return false
		}}
}

// superAdminOnly cannot be delegated through grants.
func superAdminOnly(action, resource string) route {
	return route{requires: "super admin", action: action, resource: resource,
		allow: func(_ *http.Request, s rbac.Subject, _ rbac.Resource) bool { return s.SuperAdmin }}
}

func auditedRead(rt route) route { rt.auditRead = true; return rt }

func always(*http.Request, rbac.Subject, rbac.Resource) bool { return true }

func seesWorkspace(_ *http.Request, s rbac.Subject, res rbac.Resource) bool {
	return res.WorkspaceID.Valid && s.SeesWorkspace(res.WorkspaceID)
}

func managesUsers(_ *http.Request, s rbac.Subject, _ rbac.Resource) bool { return canOpenUsers(s) }

func canOpenUsers(s rbac.Subject) bool {
	return s.Can(rbac.SettingsUsersManage, rbac.Resource{}) || s.CanAnywhere(rbac.WorkspaceMembersManage)
}

// onboarding is open to whoever entered the setup token while the instance has
// no administrator, and to super admins afterwards.
func onboarding(r *http.Request, s rbac.Subject, _ rbac.Resource) bool {
	st, ok := instance.StateFrom(r.Context())
	return ok && (st.OnboardingOpen && st.Unlocked || s.SuperAdmin)
}

// onboardingEntry also admits visitors who still have to enter the setup token.
func onboardingEntry(r *http.Request, s rbac.Subject, res rbac.Resource) bool {
	st, ok := instance.StateFrom(r.Context())
	return ok && st.OnboardingOpen || onboarding(r, s, res)
}

const (
	wsPath  = "/workspaces/{workspace}"
	appPath = wsPath + "/apps/{app}"
	envPath = appPath + "/environments/{env}"
)

// routes is the single authorization table of the browser UI. A route missing
// here is denied to everyone but super admins, and TestEveryRouteIsDeclared
// fails, so new routes have to state the permission they need.
var routes = map[string]route{
	"GET /assets/app.js":  {allow: always},
	"GET /assets/app.css": {allow: always},
	"GET /favicon.svg":    {allow: always},

	// Lists are filtered to what the subject can see.
	"GET /":              {allow: always},
	"GET /github/owners": {allow: always},
	"GET /github/orgs":   {allow: always},
	"GET /github/repos":  {allow: always},

	"GET /onboarding":          {allow: onboardingEntry, requires: "super admin"},
	"POST /onboarding/unlock":  {allow: onboardingEntry, requires: "super admin", action: "onboarding.unlock", resource: "instance"},
	"POST /onboarding/github":  {allow: onboarding, requires: "super admin", action: "onboarding.github_update", resource: "instance"},
	"POST /onboarding/policy":  {allow: onboarding, requires: "super admin", action: "onboarding.policy_update", resource: "instance"},
	"POST /onboarding/restore": {allow: onboarding, requires: "super admin", action: "onboarding.restore", resource: "instance"},

	"GET /clusters":                 need(rbac.ClusterRead, "", ""),
	"GET /clusters/new":             need(rbac.ClusterManage, "", ""),
	"POST /clusters/preview":        need(rbac.ClusterManage, "cluster.preview", "cluster"),
	"POST /clusters":                need(rbac.ClusterManage, "cluster.register", "cluster"),
	"POST /clusters/{cluster}/sync": need(rbac.ClusterRead, "cluster.refresh", "cluster"),

	"GET /settings/domains":               need(rbac.SettingsIntegrationsManage, "", ""),
	"POST /settings/domains":              need(rbac.SettingsIntegrationsManage, "base_domain.create", "base_domain"),
	"POST /settings/domains/delete":       need(rbac.SettingsIntegrationsManage, "base_domain.delete", "base_domain"),
	"GET /settings/integrations":          need(rbac.SettingsIntegrationsManage, "", ""),
	"POST /settings/integrations":         need(rbac.SettingsIntegrationsManage, "integration.update", "integration"),
	"POST /settings/integrations/disable": need(rbac.SettingsIntegrationsManage, "integration.disable", "integration"),

	// cluster:services_manage is further limited to in-cluster providers by
	// the handlers (canManageProvider).
	"GET /settings/services":              needAny("", "", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"GET /api/services/providers":         needAny("", "", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"POST /settings/services":             needAny("service.create", "service", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"POST /settings/services/{id}":        needAny("service.update", "service", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"POST /settings/services/{id}/toggle": needAny("service.toggle", "service", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"POST /settings/services/{id}/delete": needAny("service.delete", "service", rbac.SettingsServicesManage, rbac.ClusterServicesManage),
	"POST /settings/services/{id}/sync":   needAny("service.sync", "service", rbac.SettingsServicesManage, rbac.ClusterServicesManage),

	// Every change is checked grant by grant (rbac.Subject.CanManageGrant).
	"GET /settings/users":                          {allow: managesUsers, requires: rbac.SettingsUsersManage},
	"POST /settings/users/policy":                  need(rbac.SettingsUsersManage, "user.registration_update", "instance"),
	"POST /settings/users/invitations":             {allow: managesUsers, requires: rbac.SettingsUsersManage, action: "user.invite", resource: "invitation"},
	"POST /settings/users/invitations/{id}/revoke": {allow: managesUsers, requires: rbac.SettingsUsersManage, action: "user.invite_revoke", resource: "invitation"},
	"POST /settings/users/{id}/grants":             {allow: managesUsers, requires: rbac.SettingsUsersManage, action: "user.grants_update", resource: "user"},
	"POST /settings/users/{id}/status":             need(rbac.SettingsUsersManage, "user.status_update", "user"),
	"POST /settings/users/{id}/super-admin":        need(rbac.SettingsUsersManage, "user.super_admin_update", "user"),
	"GET /settings/audit":                          need(rbac.SettingsAuditRead, "", ""),

	// A backup holds every stored credential and a restore replaces every user.
	"GET " + backupsPath:                         superAdminOnly("", ""),
	"POST " + backupsPath:                        superAdminOnly("backup.settings_update", "backup"),
	"POST " + backupsPath + "/run":               superAdminOnly("backup.run", "backup"),
	"POST " + backupsPath + "/restore":           superAdminOnly("backup.restore", "backup"),
	"GET " + backupsPath + "/runs/{id}/download": auditedRead(superAdminOnly("backup.download", "backup")),
	"POST " + backupsPath + "/runs/{id}/restore": superAdminOnly("backup.restore", "backup"),

	// Creating a workspace takes the whole workspace permission globally.
	"GET /workspaces/new":              need(rbac.Workspace, "", ""),
	"POST /workspaces/preview":         need(rbac.Workspace, "workspace.preview", "workspace"),
	"POST /workspaces":                 need(rbac.Workspace, "workspace.create", "workspace"),
	"GET " + wsPath:                    {allow: seesWorkspace, requires: rbac.WorkspaceRead},
	"GET " + wsPath + "/avatar":        {allow: seesWorkspace, requires: rbac.WorkspaceRead},
	"POST " + wsPath + "/avatar":       need(rbac.WorkspaceUpdate, "workspace.avatar_update", "workspace"),
	"POST " + wsPath + "/domain":       need(rbac.WorkspaceUpdate, "workspace.domain_update", "workspace"),
	"GET " + wsPath + "/health":        need(rbac.WorkspaceRead, "", ""),
	"GET " + wsPath + "/shared":        needAny("", "", rbac.WorkspaceRead, rbac.WorkspaceServicesManage),
	"GET " + wsPath + "/apps/new":      need(rbac.WorkspaceAppsCreate, "", ""),
	"POST " + wsPath + "/apps/preview": need(rbac.WorkspaceAppsCreate, "project.preview", "project"),
	"POST " + wsPath + "/apps":         need(rbac.WorkspaceAppsCreate, "project.create", "project"),

	"GET " + appPath:                            need(rbac.ProjectRead, "", ""),
	"GET " + appPath + "/environments/new":      need(rbac.ProjectUpdate, "", ""),
	"POST " + appPath + "/environments/preview": need(rbac.ProjectUpdate, "environment.preview", "environment"),
	"POST " + appPath + "/environments":         need(rbac.ProjectUpdate, "environment.create", "environment"),
	"GET " + appPath + "/tokens":                need(rbac.ProjectTokensManage, "", ""),
	"GET " + appPath + "/tokens/new":            need(rbac.ProjectTokensManage, "", ""),
	"POST " + appPath + "/tokens":               need(rbac.ProjectTokensManage, "deploy_token.create", "deploy_token"),
	"POST " + appPath + "/tokens/{id}/revoke":   need(rbac.ProjectTokensManage, "deploy_token.revoke", "deploy_token"),
	"POST " + appPath + "/oidc":                 need(rbac.ProjectTokensManage, "oidc_policy.create", "oidc_policy"),
	"POST " + appPath + "/oidc/{id}/revoke":     need(rbac.ProjectTokensManage, "oidc_policy.revoke", "oidc_policy"),

	"GET " + envPath:                                           need(rbac.ProjectRead, "", ""),
	"POST " + envPath + "/deploy":                              need(rbac.ProjectDeployTrigger, "deploy.trigger", "environment"),
	"POST " + envPath + "/binding":                             need(rbac.ProjectUpdate, "environment.binding_update", "environment"),
	"GET " + envPath + "/actions":                              need(rbac.ProjectDeploysRead, "", ""),
	"POST " + envPath + "/health/refresh":                      need(rbac.ProjectPodsRead, "environment.health_refresh", "environment"),
	"POST " + envPath + "/secrets/refresh":                     need(rbac.ProjectEnvVarsRead, "environment.secrets_refresh", "environment"),
	"GET " + envPath + "/sealed-secrets":                       needAny("", "", rbac.ProjectSealedSecretsEdit, rbac.ProjectEnvVarsRead),
	"POST " + envPath + "/sealed-secrets/refresh":              needAny("sealed_secret.refresh", "environment", rbac.ProjectSealedSecretsEdit, rbac.ProjectEnvVarsRead),
	"POST " + envPath + "/sealed-secrets/repos":                need(rbac.ProjectUpdate, "sealed_secret.repo_add", "environment"),
	"POST " + envPath + "/sealed-secrets/repos/delete":         need(rbac.ProjectUpdate, "sealed_secret.repo_delete", "environment"),
	"POST " + envPath + "/sealed-secrets/plan":                 need(rbac.ProjectSealedSecretsEdit, "sealed_secret.plan", "environment"),
	"POST " + envPath + "/sealed-secrets/apply":                need(rbac.ProjectSealedSecretsEdit, "sealed_secret.pr_open", "environment"),
	"POST " + envPath + "/sealed-secrets/changes/{id}/refresh": needAny("sealed_secret.change_refresh", "sealed_secret_change", rbac.ProjectSealedSecretsEdit, rbac.ProjectEnvVarsRead),
	"POST " + envPath + "/sealed-secrets/restart":              need(rbac.ProjectPodsRestart, "sealed_secret.workloads_restart", "environment"),
	"GET " + envPath + "/pods/{pod}":                           need(rbac.ProjectPodLogsRead, "", ""),
	"GET " + envPath + "/metrics/{key}":                        need(rbac.ProjectMetricsRead, "", ""),
	"GET " + envPath + "/browse/postgres":                      need(rbac.ProjectDataBrowse, "", ""),
	"POST " + envPath + "/browse/postgres":                     need(rbac.ProjectDataBrowse, "data.postgres_query", "environment"),
	"GET " + envPath + "/browse/redis":                         auditedRead(need(rbac.ProjectDataBrowse, "data.redis_browse", "environment")),
	"GET " + envPath + "/browse/s3":                            auditedRead(need(rbac.ProjectDataBrowse, "data.s3_browse", "environment")),
	"GET " + envPath + "/access":                               need(rbac.ProjectUpdate, "", ""),
	"POST " + envPath + "/access/preview":                      need(rbac.ProjectUpdate, "environment.access_preview", "environment"),
	"POST " + envPath + "/access":                              need(rbac.ProjectUpdate, "environment.access_update", "environment"),
	"POST " + envPath + "/variables":                           need(rbac.ProjectEnvVarsWrite, "variable.set", "environment"),
	"POST " + envPath + "/variables/delete":                    need(rbac.ProjectEnvVarsWrite, "variable.delete", "environment"),
	"GET " + envPath + "/domains/new":                          need(rbac.ProjectDomainsManage, "", ""),
	"POST " + envPath + "/domains/preview":                     need(rbac.ProjectDomainsManage, "domain.preview", "domain"),
	"POST " + envPath + "/domains":                             need(rbac.ProjectDomainsManage, "domain.create", "domain"),
	"GET " + envPath + "/domains/{id}/delete":                  need(rbac.ProjectDomainsManage, "", ""),
	"POST " + envPath + "/domains/{id}/delete":                 need(rbac.ProjectDomainsManage, "domain.delete", "domain"),
	"GET " + envPath + "/delete":                               need(rbac.ProjectDelete, "", ""),
	"POST " + envPath + "/delete":                              need(rbac.ProjectDelete, "environment.delete", "environment"),

	"GET /deploys/{id}": need(rbac.ProjectDeploysRead, "", ""),
}

// Actions of the machine API, which authenticates with its own tokens.
var apiActions = map[string][2]string{
	"POST /api/deploy":                     {"deploy.create", "deploy"},
	"POST /api/agent/poll":                 {"agent.job_claim", "agent"},
	"POST /api/agent/events":               {"agent.deploy_event", "deploy"},
	"POST /api/agent/commands/claim":       {"agent.command_claim", "agent"},
	"POST /api/agent/commands/{id}/result": {"agent.command_result", "agent_command"},
	"POST /logout":                         {"session.logout", "session"},
}

// DescribeRoute names a route for the audit trail.
func DescribeRoute(method, pattern string) (action, resourceType string) {
	key := method + " " + pattern
	if rt, ok := routes[key]; ok && rt.action != "" {
		return rt.action, rt.resource
	}
	if a, ok := apiActions[key]; ok {
		return a[0], a[1]
	}
	if pattern == "" || pattern == "/*" { // matched no route: 404 or 405
		return "", ""
	}
	return key, ""
}

type resourceKey struct{}

// routeResource returns the workspace/project the current route points at.
func routeResource(ctx context.Context) rbac.Resource {
	res, _ := ctx.Value(resourceKey{}).(rbac.Resource)
	return res
}

// Authorize enforces the routes table. It matches the request against mux up
// front, so it covers every handler mounted there, now or later.
func (h *Handler) Authorize(mux chi.Routes) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.RawPath // what chi itself routes on
			if path == "" {
				path = r.URL.Path
			}
			rctx := chi.NewRouteContext()
			pattern := mux.Find(rctx, r.Method, path)
			if pattern == "" {
				next.ServeHTTP(w, r) // 404/405
				return
			}
			res, err := h.resolveResource(r.Context(), pattern, rctx)
			if err != nil {
				log.Printf("authorize %s %s: %v", r.Method, pattern, err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), resourceKey{}, res))
			subject := rbac.SubjectFrom(r.Context())
			rt, declared := routes[r.Method+" "+pattern]
			if declared && rt.allow(r, subject, res) || !declared && subject.SuperAdmin {
				if rt.auditRead {
					audit.Mark(r.Context(), "")
				}
				next.ServeHTTP(w, r)
				return
			}
			action, resourceType := DescribeRoute(r.Method, pattern)
			audit.SetRoute(r.Context(), action, resourceType, rctx)
			h.forbidden(w, r, rt.requires)
		})
	}
}

// resolveResource loads the ids behind the route parameters. Names that do
// not exist resolve to nothing, so scoped subjects get the same 403 for
// unknown and for foreign resources.
func (h *Handler) resolveResource(ctx context.Context, pattern string, rctx *chi.Context) (rbac.Resource, error) {
	var res rbac.Resource
	ignoreMissing := func(err error) error {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if strings.HasPrefix(pattern, "/deploys/{id}") {
		id, err := deploy.ParseUUID(rctx.URLParam("id"))
		if err != nil {
			return res, nil
		}
		d, err := h.q.GetDeployScope(ctx, id)
		if err != nil {
			return res, ignoreMissing(err)
		}
		return rbac.Resource{WorkspaceID: d.WorkspaceID, AppID: d.AppID}, nil
	}
	name := rctx.URLParam("workspace")
	if name == "" {
		return res, nil
	}
	ws, err := h.q.GetWorkspaceByName(ctx, name)
	if err != nil {
		return res, ignoreMissing(err)
	}
	res.WorkspaceID = ws.ID
	if appName := rctx.URLParam("app"); appName != "" {
		app, err := h.q.GetAppByWorkspaceIDAndName(ctx, store.GetAppByWorkspaceIDAndNameParams{WorkspaceID: ws.ID, Name: appName})
		if err != nil {
			return rbac.Resource{}, ignoreMissing(err)
		}
		res.AppID = app.ID
	}
	return res, nil
}

// can checks a permission against the current route's resource.
func can(r *http.Request, permission string) bool {
	return rbac.SubjectFrom(r.Context()).Can(permission, routeResource(r.Context()))
}

// appsWith returns the workspace's projects the subject holds permission on.
func (h *Handler) appsWith(ctx context.Context, ws store.Workspace, permission string) ([]store.App, map[string]bool, error) {
	apps, err := h.q.ListAppsForWorkspace(ctx, ws.Name)
	if err != nil {
		return nil, nil, err
	}
	subject := rbac.SubjectFrom(ctx)
	allowed := make([]store.App, 0, len(apps))
	names := make(map[string]bool, len(apps))
	for _, a := range apps {
		if subject.Can(permission, rbac.Resource{WorkspaceID: ws.ID, AppID: a.ID}) {
			allowed = append(allowed, a)
			names[a.Name] = true
		}
	}
	return allowed, names, nil
}

// statusWriter turns the page renderer's 200 into another status.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if code == http.StatusOK {
		code = w.status
	}
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// forbidden answers 403 as JSON for API clients and as a page otherwise.
func (h *Handler) forbidden(w http.ResponseWriter, r *http.Request, requires string) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/github/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
		return
	}
	h.renderPage(r, &statusWriter{ResponseWriter: w, status: http.StatusForbidden}, "ForbiddenPage", "Access denied", "", false,
		httpx.Props{"requires": requires})
}

// renderBare renders a page outside the application shell.
func renderBare(w http.ResponseWriter, r *http.Request, status int, component, title string, props httpx.Props) {
	props["title"] = title
	ctx := inertia.SetTitle(r.Context(), title+" · Verto")
	if err := pageEngine.Render(&statusWriter{ResponseWriter: w, status: status}, r.WithContext(ctx), component, props); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}
