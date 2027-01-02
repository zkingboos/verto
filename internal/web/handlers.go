// Package web serves the server-rendered UI (templ): workspaces, apps,
// environments, clusters and the live deploy timeline. Read-only in this
// phase; mutations (create workspace/app/token) come with onboarding.
package web

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/metrics"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

type Handler struct {
	q        *store.Queries
	prov     *provision.Manager
	integ    *integrations.Service
	metrics  *metrics.Client
	recipes  deploy.RecipeSource
	cmds     *agentrpc.Service
	auth     *auth.Service
	settings integrations.SettingFunc
	inst     *instance.Service
	// restore handles the onboarding "Restore from backup" upload.
	restore http.Handler
}

func NewHandler(q *store.Queries, prov *provision.Manager, integ *integrations.Service, m *metrics.Client, recipes deploy.RecipeSource, a *auth.Service, settings integrations.SettingFunc) *Handler {
	if integ == nil {
		integ = integrations.NewService(q, integrations.Config{}, settings)
	}
	if m == nil {
		m = metrics.New("")
	}
	if a == nil {
		a = auth.NewService(auth.Config{})
	}
	return &Handler{q: q, prov: prov, integ: integ, metrics: m, recipes: recipes, cmds: agentrpc.New(q), auth: a, settings: settings}
}

// WithInstance enables onboarding and user management.
func (h *Handler) WithInstance(inst *instance.Service) *Handler {
	h.inst = inst
	return h
}

// WithRestore plugs the backup engine into onboarding Step 1. The handler
// receives POST /onboarding/restore as multipart/form-data (file field
// "backup", optional "passphrase") while the instance has no administrator
// yet, and after the setup token was entered. It answers with JSON or a
// redirect. Without one, Step 1 explains that restore
// is unavailable.
func (h *Handler) WithRestore(restore http.Handler) *Handler {
	h.restore = restore
	return h
}

// metricClient builds the VictoriaMetrics client from the current interactive
// settings (falling back to the bootstrap env value), so changing vm_url on
// the Integrations page takes effect immediately.
func (h *Handler) metricClient(ctx context.Context) *metrics.Client {
	if h.settings != nil {
		if url := h.settings(ctx, integrations.SettingVMURL); url != "" {
			return metrics.New(url)
		}
	}
	return h.metrics
}

// Mount registers the UI routes on the given router.
func (h *Handler) Mount(r chi.Router) {
	r.Get("/", h.workspaces)
	r.Get("/clusters", h.clusters)
	// GitHub-driven onboarding: realms (login + orgs) and account repositories.
	r.Get("/github/owners", h.githubOwners)
	r.Get("/github/orgs", h.githubOrgs)
	r.Get("/github/repos", h.githubRepos)
	// domains registry: pre-registered workspace base domains (DNS/Cloudflare).
	r.Get("/settings/domains", h.domainsPage)
	r.Post("/settings/domains", h.createManagedDomain)
	r.Post("/settings/domains/delete", h.deleteManagedDomain)
	r.Post("/workspaces/{workspace}/domain", h.updateWorkspaceDomain)
	r.Get("/workspaces/{workspace}/avatar", h.workspaceAvatar)
	r.Post("/workspaces/{workspace}/avatar", h.updateWorkspaceAvatar)
	// interactive integration configuration (Cloudflare/GlitchTip/VictoriaMetrics).
	r.Get("/settings/integrations", h.integrationsPage)
	r.Post("/settings/integrations", h.saveIntegrations)
	r.Post("/settings/integrations/disable", h.disableIntegration)
	// 2-layer managed / shared service providers (external + in-cluster).
	r.Get("/settings/services", h.servicesPage)
	r.Post("/settings/services", h.createServiceProvider)
	r.Post("/settings/services/{id}", h.updateServiceProvider)
	r.Post("/settings/services/{id}/toggle", h.toggleServiceProvider)
	r.Post("/settings/services/{id}/delete", h.deleteServiceProvider)
	r.Post("/settings/services/{id}/sync", h.syncRegistryProvider)
	r.Get("/api/services/providers", h.listServiceProvidersAPI)
	r.Get("/workspaces/{workspace}", h.workspace)
	r.Get("/workspaces/{workspace}/apps/{app}", h.app)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}", h.environment)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/deploy", h.triggerEnvironmentDeploy)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/binding", h.updateEnvironmentBinding)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/actions", h.environmentActions)
	r.Get("/deploys/{id}", h.deploy)
	// first-access onboarding, users + permissions, audit trail
	r.Get("/onboarding", h.onboardingPage)
	r.Post("/onboarding/unlock", h.unlockOnboarding)
	r.Post("/onboarding/github", h.saveOnboardingGitHub)
	r.Post("/onboarding/policy", h.saveOnboardingPolicy)
	r.Post("/onboarding/restore", h.restoreOnboarding)
	r.Get("/settings/users", h.usersPage)
	r.Post("/settings/users/policy", h.saveRegistrationPolicy)
	r.Post("/settings/users/invitations", h.createInvitation)
	r.Post("/settings/users/invitations/{id}/revoke", h.revokeInvitation)
	r.Post("/settings/users/{id}/grants", h.updateUserGrants)
	r.Post("/settings/users/{id}/status", h.updateUserStatus)
	r.Post("/settings/users/{id}/super-admin", h.updateUserSuperAdmin)
	r.Get("/settings/audit", h.auditPage)
	// agent RPC views: health, pod logs, live secrets, cluster snapshots
	r.Post("/clusters/{cluster}/sync", h.syncCluster)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/health/refresh", h.refreshHealth)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/secrets/refresh", h.refreshSecrets)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/pods/{pod}", h.podPage)
	// built-in browsers + workspace shared services catalog
	r.Get("/workspaces/{workspace}/health", h.workspaceHealth)
	r.Get("/workspaces/{workspace}/shared", h.sharedServices)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/metrics/{key}", h.metricDetail)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/browse/postgres", h.browsePostgres)
	r.Post("/workspaces/{workspace}/apps/{app}/environments/{env}/browse/postgres", h.browsePostgres)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/browse/redis", h.browseRedis)
	r.Get("/workspaces/{workspace}/apps/{app}/environments/{env}/browse/s3", h.browseS3)
	r.Handle("/assets/app.js", http.HandlerFunc(serveJS))
	r.Handle("/assets/app.css", http.HandlerFunc(serveCSS))
	r.Handle("/favicon.svg", http.HandlerFunc(serveFavicon))
}

func (h *Handler) workspaces(w http.ResponseWriter, r *http.Request) {
	wsList, err := h.q.ListWorkspaces(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	views := make([]WorkspaceView, 0, len(wsList))
	subject := rbac.SubjectFrom(r.Context())
	for _, ws := range wsList {
		if !subject.SeesWorkspace(ws.ID) {
			continue
		}
		apps, _, err := h.appsWith(r.Context(), ws, rbac.ProjectRead)
		if err != nil {
			serverError(w, err)
			return
		}
		views = append(views, WorkspaceView{
			Name:      ws.Name,
			Cluster:   ws.Cluster,
			AppCount:  len(apps),
			AvatarURL: workspaceAvatarSrc(ws),
		})
	}
	h.renderPage(r, w, "WorkspacesPage", "Workspaces", "workspaces", false, httpx.Props{"workspaces": views})
}

func (h *Handler) clusters(w http.ResponseWriter, r *http.Request) {
	agents, err := h.q.ListAgents(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	providers, err := h.q.ListEnabledServiceProviders(r.Context())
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
			Snapshot: h.clusterSnapshot(r.Context(), ag.Cluster),
			Services: h.clusterServicesFor(r.Context(), providers, ag.Cluster),
		})
	}
	h.renderPage(r, w, "ClustersPage", "Clusters", "clusters", false, httpx.Props{"agents": views})
}

func (h *Handler) workspace(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), name)
	if err != nil {
		notFound(w, r, err)
		return
	}
	apps, _, err := h.appsWith(r.Context(), ws, rbac.ProjectRead)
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
	// default-domain switcher: any registry domain can be used (domains are
	// shared across clusters; the cluster is part of the automatic hostname).
	var allDomains []store.ListManagedDomainsRow
	if can(r, rbac.WorkspaceUpdate) {
		if allDomains, err = h.q.ListManagedDomains(r.Context()); err != nil {
			serverError(w, err)
			return
		}
	}
	domainOptions := make([]string, 0, len(allDomains))
	for _, d := range allDomains {
		domainOptions = append(domainOptions, d.Host)
	}
	h.renderPage(r, w, "WorkspacePage", ws.Name, "workspaces", false, httpx.Props{
		"ws": WorkspaceView{
			Name:       ws.Name,
			Cluster:    ws.Cluster,
			BaseDomain: ws.BaseDomain,
			AppCount:   len(views),
			AvatarURL:  workspaceAvatarSrc(ws),
		},
		"apps":          views,
		"domainOptions": domainOptions,
	})
}

// updateWorkspaceDomain switches the workspace's default (automatic-hostname)
// domain to another registry entry (domains are shared across clusters).
func (h *Handler) updateWorkspaceDomain(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), name)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	domain := strings.TrimSpace(r.FormValue("base_domain"))
	if domain == "" {
		badRequest(w, "base domain is required")
		return
	}
	if err := h.validateWorkspaceDomain(r.Context(), ws.Cluster, domain); err != nil {
		badRequest(w, err.Error())
		return
	}
	if err := h.q.UpdateWorkspaceBaseDomain(r.Context(), store.UpdateWorkspaceBaseDomainParams{
		ID: ws.ID, BaseDomain: domain,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+name)
}

// workspaceAvatar serves an uploaded workspace avatar image with strict content-type
// and nosniff headers, or redirects to a validated GitHub avatar URL.
func (h *Handler) workspaceAvatar(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "workspace")
	row, err := h.q.GetWorkspaceAvatarByName(r.Context(), name)
	if err != nil {
		notFound(w, r, err)
		return
	}
	if len(row.AvatarData) > 0 && allowedAvatarContentTypes[row.AvatarContentType] {
		w.Header().Set("Content-Type", row.AvatarContentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(row.AvatarData)
		return
	}
	if safe, err := ValidateAvatarURL(row.AvatarUrl); err == nil && safe != "" {
		http.Redirect(w, r, safe, http.StatusFound)
		return
	}
	http.NotFound(w, r)
}

// updateWorkspaceAvatar updates or clears a workspace's avatar image/URL.
func (h *Handler) updateWorkspaceAvatar(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "workspace")
	ws, err := h.q.GetWorkspaceByName(r.Context(), name)
	if err != nil {
		notFound(w, r, err)
		return
	}
	cleanup, err := parseWorkspaceForm(w, r)
	defer cleanup()
	if err != nil {
		writeFormParseError(w, err)
		return
	}
	var avatarURL string
	var avatarData []byte
	var avatarCT string
	if r.FormValue("clear") != "1" {
		avatarURL, avatarData, avatarCT, err = extractWorkspaceAvatar(r)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
	}
	if err := h.q.UpdateWorkspaceAvatar(r.Context(), store.UpdateWorkspaceAvatarParams{
		ID:                ws.ID,
		AvatarUrl:         avatarURL,
		AvatarData:        avatarData,
		AvatarContentType: avatarCT,
	}); err != nil {
		serverError(w, err)
		return
	}
	redirect(w, r, "/workspaces/"+name)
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
	h.renderPage(r, w, "AppPage", appName, "workspaces", false, httpx.Props{"wsName": wsName, "appName": app.Name, "repo": app.Repo, "envs": views})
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
	// Everything below is filtered server-side: a section the subject may not
	// read is never sent to the browser.
	var deploys []store.Deploy
	if can(r, rbac.ProjectDeploysRead) {
		if deploys, err = h.q.ListDeploysForEnvironment(r.Context(), store.ListDeploysForEnvironmentParams{
			EnvironmentID: env.ID, Limit: 50,
		}); err != nil {
			serverError(w, err)
			return
		}
	}
	rows := make([]DeployRow, 0, len(deploys))
	for _, d := range deploys {
		rows = append(rows, DeployRow{
			ID:     deploy.UUIDString(d.ID),
			SHA:    shortSHA(d.Sha),
			State:  d.State,
			Actor:  orDash(d.Actor),
			Source: deploy.DescribeSource(d.Source, d.SourceRepo, derefStr(d.Actor), d.DeployTokenID),
			RunURL: deploy.SafeRunURL(derefStr(d.RunUrl)),
			When:   timeAgo(d.CreatedAt),
		})
	}
	resources, err := h.q.ListManagedResourcesForEnvironment(r.Context(), env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	resourceViews := make([]ResourceView, 0, len(resources))
	for _, res := range resources {
		view := ResourceView{Kind: res.Kind, Name: res.Name, Ref: orDash(&res.Ref)}
		if can(r, rbac.ProjectDataBrowse) {
			view.BrowseURL = browseURL(wsName, appName, envName, res.Kind)
		}
		resourceViews = append(resourceViews, view)
	}
	ctx := r.Context()
	ownsNS, nsErr := h.q.EnvironmentOwnsNamespace(ctx, env.ID)
	if nsErr != nil {
		log.Printf("namespace ownership lookup %s/%s/%s: %v", wsName, appName, envName, nsErr)
		ownsNS = false
	}
	access, integrationViews := h.environmentIntegrations(ctx, wsName, appName, env)
	metricViews := make([]MetricView, 0)
	if can(r, rbac.ProjectMetricsRead) && ownsNS {
		metricViews = h.environmentMetrics(ctx, ws.Cluster, wsName, appName, envName, env.Namespace)
	}
	variableViews := make([]VariableView, 0)
	secretsView := SecretsView{}
	if can(r, rbac.ProjectEnvVarsRead) {
		if variableViews, err = h.environmentVariables(ctx, env.ID, resources, integrationViews); err != nil {
			serverError(w, err)
			return
		}
		secretsView = h.environmentSecrets(ctx, ws.Cluster, env.Namespace, app, deploys, resourceViews, variableViews, integrationViews, ownsNS)
	} else {
		integrationViews = []IntegrationView{} // injected values are variables too
		if !can(r, rbac.ProjectDataBrowse) {
			resourceViews = []ResourceView{}
		}
	}
	access.Snippets = nil // only the access form shows them
	if !can(r, rbac.ProjectUpdate) {
		access.AllowedEmails, access.AppID = "", ""
	}
	domainViews, err := h.environmentDomains(ctx, env.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	health := HealthView{Error: store.ErrNamespaceOwned.Error()}
	if ownsNS {
		health = h.healthViewFor(r, ws.Cluster, env.Namespace)
	}
	nsConflict, nsConflicts := h.namespaceConflictViews(ctx, ws, env)
	h.renderPage(r, w, "EnvironmentPage", appName+" · "+envName, "workspaces", false, httpx.Props{
		"namespaceConflict":  nsConflict,
		"namespaceConflicts": nsConflicts,
		"wsName":             wsName,
		"appName":            appName,
		"env":                h.envView(ctx, env),
		"resources":          resourceViews,
		"access":             access,
		"integrations":       integrationViews,
		"domains":            domainViews,
		"variables":          variableViews,
		"secrets":            secretsView,
		"health":             health,
		"metricViews":        metricViews,
		"deploys":            rows,
	})
}

// environmentSecrets inventories the recipe's Secret/SealedSecret names and
// keys (never values) plus the keys Verto injects into verto-managed, and
// links the latest deployed commit. The latest live cluster snapshot (via the
// agent) is attached too. A recipe load failure is reported in the card
// instead of breaking the environment page.
func (h *Handler) environmentSecrets(ctx context.Context, cluster, namespace string, app store.App, deploys []store.Deploy, resources []ResourceView, variables []VariableView, integrations []IntegrationView, ownsNS bool) SecretsView {
	view := SecretsView{Repo: app.Repo}
	injected := map[string]bool{}
	for _, r := range resources {
		switch r.Kind {
		case "postgres":
			injected["DATABASE_URL"] = true
		case "redis":
			injected["REDIS_URL"] = true
		case "s3":
			injected["S3_BUCKET"] = true
			injected["S3_ACCESS_KEY_ID"] = true
			injected["S3_SECRET_ACCESS_KEY"] = true
			injected["S3_ENDPOINT"] = true
			injected["S3_REGION"] = true
		}
	}
	for _, v := range variables {
		injected[v.Key] = true
	}
	for _, in := range integrations {
		if in.Kind == "glitchtip" {
			injected["SENTRY_DSN"] = true
		}
	}
	keys := make([]string, 0, len(injected))
	for k := range injected {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	view.InjectedKeys = keys

	if !ownsNS {
		view.LiveError = store.ErrNamespaceOwned.Error()
	} else if row, ok, err := h.cmds.LatestForNamespace(ctx, cluster, agentrpc.KindSecrets, namespace); err != nil {
		view.LiveError = err.Error()
	} else if ok {
		view.LiveUpdated = timeAgo(row.CompletedAt)
		if row.Status == agentrpc.StatusError {
			view.LiveError = row.Error
		} else {
			var res agentrpc.SecretsResult
			if err := agentrpc.DecodeResult(row, &res); err != nil {
				view.LiveError = "invalid secrets result: " + err.Error()
			} else {
				for _, sec := range res.Secrets {
					view.LiveItems = append(view.LiveItems, SecretLiveView{
						Name: sec.Name, Type: sec.Type, Keys: strings.Join(sec.Keys, ", "), Age: ageRFC3339(sec.CreatedAt),
					})
				}
			}
		}
	}

	ref := ""
	if len(deploys) > 0 {
		ref = deploys[0].Sha
		view.CommitURL = "https://github.com/" + app.Repo + "/commit/" + ref
	}
	if h.recipes == nil {
		return view
	}
	recipe, err := h.recipes.Load(ctx, app.Repo, app.RecipePath, ref)
	if err != nil {
		view.Error = "recipe unavailable: " + err.Error()
		return view
	}
	for _, sec := range deploy.SecretInventory(recipe.Manifests) {
		if sec.Kind == "Secret" && sec.Name == provision.SecretName {
			continue // Verto's injected Secret is listed separately
		}
		view.Items = append(view.Items, SecretView{
			Kind: sec.Kind,
			Name: sec.Name,
			Keys: strings.Join(sec.Keys, ", "),
		})
	}
	return view
}

// environmentVariables loads the environment's plain variables and resolves
// the %VERTO_*% placeholders locally for the resolved preview column.
func (h *Handler) environmentVariables(ctx context.Context, envID pgtype.UUID, resources []store.ManagedResource, integrations []IntegrationView) ([]VariableView, error) {
	vars, err := h.q.ListEnvironmentVariablesForEnvironment(ctx, envID)
	if err != nil {
		return nil, err
	}
	values := h.prov.ValuesFor(resources)
	for _, in := range integrations {
		if in.Kind == "glitchtip" {
			values.SentryDSN = in.Value
		}
	}
	views := make([]VariableView, 0, len(vars))
	for _, v := range vars {
		resolved := provision.ResolvePlaceholders(v.Value, values)
		if resolved == v.Value {
			resolved = ""
		}
		views = append(views, VariableView{
			Key:      v.Key,
			Value:    v.Value,
			Resolved: resolved,
			Updated:  timeAgo(v.UpdatedAt),
			Runtime:  strings.HasPrefix(v.Key, provision.RuntimeEnvKeyPrefix),
		})
	}
	return views, nil
}

// browseURL returns the built-in browser route for a resource kind, or an
// empty string when the kind has no browser.
func browseURL(wsName, appName, envName, kind string) string {
	switch kind {
	case "postgres", "redis", "s3":
		return "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName + "/browse/" + kind
	}
	return ""
}

// envHostname derives the environment's public hostname from the workspace
// base domain (wildcard prefixes such as "*." are dropped).
func envHostname(baseDomain, appName, envName, cluster string) string {
	return deploy.EnvHostname(baseDomain, appName, envName, cluster)
}

// environmentDomains loads the custom domains configured for the environment.
func (h *Handler) environmentDomains(ctx context.Context, envID pgtype.UUID) ([]DomainView, error) {
	rows, err := h.q.ListEnvironmentDomainsForEnvironment(ctx, envID)
	if err != nil {
		return nil, err
	}
	views := make([]DomainView, 0, len(rows))
	for _, d := range rows {
		views = append(views, DomainView{ID: deploy.UUIDString(d.ID), Host: d.Host, Path: d.Path})
	}
	return views, nil
}

// environmentIntegrations loads (and, when configured and missing, provisions)
// the GlitchTip project for the environment, and builds the access + integration
// views for the environment page.
func (h *Handler) environmentIntegrations(ctx context.Context, wsName, appName string, env store.Environment) (AccessView, []IntegrationView) {
	ws, err := h.q.GetWorkspaceByName(ctx, wsName)
	if err != nil {
		log.Printf("access view: load workspace %s: %v", wsName, err)
	}
	hostname := envHostname(wsBaseDomain(ws), appName, env.Name, ws.Cluster)
	if h.integ.GlitchTipEnabled(ctx) {
		if _, err := h.integ.EnsureGlitchTip(ctx, env.ID, wsName, appName, env.Name); err != nil {
			log.Printf("glitchtip provisioning %s/%s/%s: %v", wsName, appName, env.Name, err)
		}
	}
	access := h.accessView(ctx, env, hostname)
	ints, err := h.integ.Integrations(ctx, env.ID)
	if err != nil {
		log.Printf("integrations view: %s/%s/%s: %v", wsName, appName, env.Name, err)
	}
	views := make([]IntegrationView, 0, len(ints))
	for _, in := range ints {
		views = append(views, IntegrationView{Kind: in.Kind, ExternalID: in.ExternalID, Value: in.Value})
	}
	return access, views
}

func wsBaseDomain(ws store.Workspace) string {
	return ws.BaseDomain
}

// environmentMetrics queries the active Prometheus/VictoriaMetrics provider
// for the workspace's cluster over the last 30 minutes.
func (h *Handler) environmentMetrics(ctx context.Context, cluster, wsName, appName, envName, namespace string) []MetricView {
	mc := h.metricClientForCluster(ctx, cluster)
	queries := metrics.DefaultQueries(namespace)
	if mc == nil || !mc.Enabled() {
		return make([]MetricView, 0)
	}
	end := time.Now()
	start := end.Add(-30 * time.Minute)
	base := "/workspaces/" + wsName + "/apps/" + appName + "/environments/" + envName + "/metrics/"
	views := make([]MetricView, 0, len(queries))
	for _, q := range queries {
		view := MetricView{Key: q.Key, Title: q.Title, Unit: q.Unit, URL: base + q.Key}
		series, err := mc.QueryRange(ctx, q.PromQL, start, end, 30*time.Second)
		if err != nil {
			view.Error = "metrics unavailable: " + err.Error()
		} else if len(series.Points) > 0 {
			points, latest := metrics.Sparkline(series.Points, 240, 60)
			view.Points = points
			view.Latest = latest
			view.HasData = true
		}
		views = append(views, view)
	}
	return views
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
	h.renderPage(r, w, "DeployPage", "Deploy "+d.Sha, "workspaces", inFlight, httpx.Props{
		"d": DeployDetailView{
			ID:            deploy.UUIDString(d.ID),
			WorkspaceName: d.WorkspaceName,
			AppName:       d.AppName,
			EnvName:       d.EnvName,
			Namespace:     d.Namespace,
			SHA:           d.Sha,
			Image:         d.Image,
			State:         d.State,
			Actor:         orDash(d.Actor),
			Source:        deploy.DescribeSource(d.Source, d.SourceRepo, derefStr(d.Actor), d.DeployTokenID),
			RunURL:        orDash(ptrOrNil(deploy.SafeRunURL(derefStr(d.RunUrl)))),
			Created:       timeAgo(d.CreatedAt),
			Refresh:       inFlight,
			Events:        eventViews,
		},
	})
}

// envView builds an environment card enriched with its latest deploy.
func (h *Handler) envView(ctx context.Context, env store.Environment) EnvView {
	view := EnvView{
		ID:            deploy.UUIDString(env.ID),
		Name:          env.Name,
		Namespace:     env.Namespace,
		Mode:          env.Mode,
		Branch:        env.Branch,
		ImageTemplate: env.ImageTemplate,
	}
	if !rbac.SubjectFrom(ctx).Can(rbac.ProjectDeploysRead, rbac.Resource{WorkspaceID: env.WorkspaceID, AppID: env.AppID}) {
		return view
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

// serverError logs the cause and returns a generic message: error text can
// carry database or infrastructure detail that must not reach the client.
func serverError(w http.ResponseWriter, err error) {
	log.Printf("web: internal error: %v", err)
	http.Error(w, "Something went wrong on the server. Please try again.", http.StatusInternalServerError)
}

func notFound(w http.ResponseWriter, r *http.Request, err error) {
	if err == pgx.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	serverError(w, err)
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func ptrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// namespaceConflictViews explains pre-existing namespace sharing (from before
// ownership was enforced). For an environment whose namespace belongs to
// another workspace it returns a warning (its deploys are refused); for the
// owning workspace it lists the other environments still sharing the
// namespace so they can be moved.
func (h *Handler) namespaceConflictViews(ctx context.Context, ws store.Workspace, env store.Environment) (string, []string) {
	conflicts, err := h.q.ListNamespaceConflicts(ctx)
	if err != nil {
		log.Printf("namespace conflicts: %v", err)
		return "", []string{}
	}
	subject := rbac.SubjectFrom(ctx)
	envNS := store.NormalizeNamespace(env.Namespace)
	list := []string{}
	hidden := 0
	for _, c := range conflicts {
		if c.Cluster != ws.Cluster || store.NormalizeNamespace(c.Namespace) != envNS {
			continue
		}
		if c.EnvironmentID == env.ID {
			return "Namespace " + env.Namespace + " belongs to another workspace on this cluster, so deploys and live cluster reads for this environment are refused. Delete and recreate this environment in a different namespace.", list
		}
		if c.OwnerWorkspaceID == ws.ID {
			if subject.SuperAdmin || subject.SeesWorkspace(c.WorkspaceID) {
				list = append(list, c.WorkspaceName+"/"+c.AppName+"/"+c.EnvironmentName)
			} else {
				hidden++
			}
		}
	}
	if hidden == 1 {
		list = append(list, "1 other environment in another workspace")
	} else if hidden > 1 {
		list = append(list, fmt.Sprintf("%d other environments in other workspaces", hidden))
	}
	return "", list
}
