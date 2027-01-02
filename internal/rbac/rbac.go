// Package rbac defines Verto's explicit permission catalog and evaluates
// scoped grants against it. Every permission declares its Parent; granting a
// permission on a scope grants every permission whose Parent chain leads to it
// on that same scope.
package rbac

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// Permission keys. Parents ("workspace", "project", "cluster", "settings")
// are grantable themselves and cover all of their children.
const (
	All = "*"

	Workspace               = "workspace"
	WorkspaceRead           = "workspace:read"
	WorkspaceUpdate         = "workspace:update"
	WorkspaceDelete         = "workspace:delete"
	WorkspaceMembersManage  = "workspace:members_manage"
	WorkspaceServicesManage = "workspace:services_manage"
	WorkspaceAppsCreate     = "workspace:apps_create"

	Project                  = "project"
	ProjectRead              = "project:read"
	ProjectUpdate            = "project:update"
	ProjectDelete            = "project:delete"
	ProjectDeployTrigger     = "project:deploy_trigger"
	ProjectEnvVarsRead       = "project:env_vars_read"
	ProjectEnvVarsWrite      = "project:env_vars_write"
	ProjectSealedSecretsEdit = "project:sealed_secrets_edit"
	ProjectDomainsManage     = "project:domains_manage"
	ProjectTokensManage      = "project:tokens_manage"
	ProjectPodsRead          = "project:pods_read"
	ProjectPodsRestart       = "project:pods_restart"
	ProjectPodLogsRead       = "project:pod_logs_read"
	ProjectMetricsRead       = "project:metrics_read"
	ProjectDataBrowse        = "project:data_browse"
	ProjectDeploysRead       = "project:deploys_read"

	Cluster               = "cluster"
	ClusterRead           = "cluster:read"
	ClusterManage         = "cluster:manage"
	ClusterServicesManage = "cluster:services_manage"

	Settings                   = "settings"
	SettingsIntegrationsManage = "settings:integrations_manage"
	SettingsServicesManage     = "settings:services_manage"
	SettingsAuditRead          = "settings:audit_read"
	SettingsUsersManage        = "settings:users_manage"
)

// Grant scopes.
const (
	ScopeGlobal    = "global"
	ScopeWorkspace = "workspace"
	ScopeProject   = "project"
)

// Permission is one catalog entry.
type Permission struct {
	Key         string   `json:"key"`
	Parent      string   `json:"parent"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Scopes      []string `json:"scopes"` // scopes it can be granted on
}

var (
	anyScope       = []string{ScopeGlobal, ScopeWorkspace, ScopeProject}
	workspaceScope = []string{ScopeGlobal, ScopeWorkspace}
	globalScope    = []string{ScopeGlobal}
)

var catalog = []Permission{
	{All, "", "Full access", "Everything on the selected scope", workspaceScope},

	{Workspace, All, "Workspace", "All workspace permissions", workspaceScope},
	{WorkspaceRead, Workspace, "View workspace", "See the workspace and its shared services", workspaceScope},
	{WorkspaceUpdate, Workspace, "Edit workspace", "Change the avatar and default domain", workspaceScope},
	{WorkspaceDelete, Workspace, "Delete workspace", "Remove the workspace", workspaceScope},
	{WorkspaceMembersManage, Workspace, "Manage members", "Invite people and grant access inside the workspace", workspaceScope},
	{WorkspaceServicesManage, Workspace, "Manage shared services", "Work with the workspace's shared services", workspaceScope},
	{WorkspaceAppsCreate, Workspace, "Create projects", "Add projects to the workspace", workspaceScope},

	{Project, All, "Project", "All project permissions", anyScope},
	{ProjectRead, Project, "View project", "See the project and its environments", anyScope},
	{ProjectUpdate, Project, "Edit project", "Create environments and change access protection", anyScope},
	{ProjectDelete, Project, "Delete environments", "Remove environments and their data", anyScope},
	{ProjectDeployTrigger, Project, "Trigger deploys", "Start deploys from the UI", anyScope},
	{ProjectEnvVarsRead, Project, "Read variables", "See variables, secret names and injected values", anyScope},
	{ProjectEnvVarsWrite, Project, "Write variables", "Set and delete variables", anyScope},
	{ProjectSealedSecretsEdit, Project, "Edit sealed secrets", "Open pull requests to update or add SealedSecret keys", anyScope},
	{ProjectDomainsManage, Project, "Manage domains", "Add and remove custom domains", anyScope},
	{ProjectTokensManage, Project, "Manage deploy auth", "Create and revoke deploy tokens and OIDC policies", anyScope},
	{ProjectPodsRead, Project, "View pods", "See pod health, deployments and events", anyScope},
	{ProjectPodsRestart, Project, "Restart pods", "Restart running workloads", anyScope},
	{ProjectPodLogsRead, Project, "Read pod logs", "Open container logs", anyScope},
	{ProjectMetricsRead, Project, "View metrics", "See metric charts", anyScope},
	{ProjectDataBrowse, Project, "Browse data", "Query PostgreSQL, Redis and S3 data", anyScope},
	{ProjectDeploysRead, Project, "View deploys", "See deploy history and timelines", anyScope},

	{Cluster, All, "Cluster", "All cluster permissions", globalScope},
	{ClusterRead, Cluster, "View clusters", "See clusters, nodes and workloads", globalScope},
	{ClusterManage, Cluster, "Manage clusters", "Register agents and rotate their tokens", globalScope},
	{ClusterServicesManage, Cluster, "Manage in-cluster services", "Configure services bound to a cluster", globalScope},

	{Settings, All, "Settings", "All instance settings", globalScope},
	{SettingsIntegrationsManage, Settings, "Manage integrations", "Configure integrations and base domains", globalScope},
	{SettingsServicesManage, Settings, "Manage services", "Configure every service provider", globalScope},
	{SettingsAuditRead, Settings, "Read audit log", "See who changed what", globalScope},
	{SettingsUsersManage, Settings, "Manage users", "Invite people and change their access", globalScope},
}

var byKey = func() map[string]Permission {
	m := make(map[string]Permission, len(catalog))
	for _, p := range catalog {
		m[p.Key] = p
	}
	return m
}()

// Catalog returns every permission, parents before their children.
func Catalog() []Permission { return append([]Permission(nil), catalog...) }

// Lookup returns a catalog entry by key.
func Lookup(key string) (Permission, bool) {
	p, ok := byKey[key]
	return p, ok
}

// Covers reports whether holding granted satisfies required: they are equal,
// or required's explicit Parent chain leads to granted. Unknown keys never
// match.
func Covers(granted, required string) bool {
	if _, ok := byKey[granted]; !ok {
		return false
	}
	for p, ok := byKey[required]; ok; p, ok = byKey[p.Parent] {
		if p.Key == granted {
			return true
		}
	}
	return false
}

// Grantable reports whether permission exists and may be granted on scope.
func Grantable(permission, scope string) bool {
	for _, s := range byKey[permission].Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Grant is one permission held on a scope. For project grants WorkspaceID is
// the workspace the project belongs to.
type Grant struct {
	Permission  string
	Scope       string
	WorkspaceID pgtype.UUID
	AppID       pgtype.UUID
}

// Resource is what a permission is checked against. The zero value is the
// instance itself, which only global grants reach.
type Resource struct {
	WorkspaceID pgtype.UUID
	AppID       pgtype.UUID
}

func (g Grant) applies(r Resource) bool {
	switch g.Scope {
	case ScopeGlobal:
		return true
	case ScopeWorkspace:
		return g.WorkspaceID.Valid && g.WorkspaceID == r.WorkspaceID
	case ScopeProject:
		return g.AppID.Valid && g.AppID == r.AppID
	}
	return false
}

// Resource returns the resource the grant is anchored to.
func (g Grant) Resource() Resource {
	return Resource{WorkspaceID: g.WorkspaceID, AppID: g.AppID}
}

// Subject is who a request acts as. The zero value has no access.
type Subject struct {
	UserID     pgtype.UUID
	Login      string
	SuperAdmin bool // every permission, plus managing other super admins
	Grants     []Grant
}

// LocalOperator is the subject used when authentication is disabled: the
// single operator of an open (development) instance.
func LocalOperator() Subject { return Subject{SuperAdmin: true} }

// Can reports whether the subject holds permission on the resource.
func (s Subject) Can(permission string, r Resource) bool {
	if s.SuperAdmin {
		return true
	}
	for _, g := range s.Grants {
		if g.applies(r) && Covers(g.Permission, permission) {
			return true
		}
	}
	return false
}

// CanAnywhere reports whether the subject holds permission on any scope.
func (s Subject) CanAnywhere(permission string) bool {
	if s.SuperAdmin {
		return true
	}
	for _, g := range s.Grants {
		if Covers(g.Permission, permission) {
			return true
		}
	}
	return false
}

// SeesWorkspace reports whether the workspace should be listed for the
// subject: it can read it, or holds a grant somewhere inside it.
func (s Subject) SeesWorkspace(id pgtype.UUID) bool {
	if s.Can(WorkspaceRead, Resource{WorkspaceID: id}) {
		return true
	}
	for _, g := range s.Grants {
		if g.Scope == ScopeGlobal && Covers(g.Permission, ProjectRead) {
			return true
		}
		if g.Scope != ScopeGlobal && g.WorkspaceID == id {
			return true
		}
	}
	return false
}

// CanManageGrant reports whether the subject may add or remove a grant. It
// must be allowed to manage members there, and must itself hold the
// permission on that scope, so nobody can hand out more than they have.
func (s Subject) CanManageGrant(g Grant) bool {
	if s.SuperAdmin {
		return true
	}
	if !s.Can(g.Permission, g.Resource()) {
		return false
	}
	if s.Can(SettingsUsersManage, Resource{}) {
		return true
	}
	return g.Scope != ScopeGlobal && s.Can(WorkspaceMembersManage, Resource{WorkspaceID: g.WorkspaceID})
}

type ctxKey struct{}

// WithSubject stores the request's subject.
func WithSubject(ctx context.Context, s Subject) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

// SubjectFrom returns the request's subject; without one, nothing is allowed.
func SubjectFrom(ctx context.Context) Subject {
	s, _ := ctx.Value(ctxKey{}).(Subject)
	return s
}
