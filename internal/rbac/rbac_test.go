package rbac

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func id(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }

// Every entry declares a Parent that exists and whose chain ends at "*".
func TestCatalogParentChains(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Catalog() {
		if seen[p.Key] {
			t.Errorf("duplicate permission %q", p.Key)
		}
		seen[p.Key] = true
		if p.Key == All {
			if p.Parent != "" {
				t.Errorf("root has parent %q", p.Parent)
			}
			continue
		}
		if !seen[p.Parent] {
			t.Errorf("%s: parent %q missing or declared after its child", p.Key, p.Parent)
		}
		if !Covers(All, p.Key) {
			t.Errorf("%s is not reachable from *", p.Key)
		}
		if len(p.Scopes) == 0 {
			t.Errorf("%s cannot be granted anywhere", p.Key)
		}
	}
}

func TestCoversFollowsParentOnlyDownwards(t *testing.T) {
	cases := []struct {
		granted, required string
		want              bool
	}{
		{Project, ProjectPodLogsRead, true},
		{Project, Project, true},
		{ProjectPodLogsRead, ProjectPodLogsRead, true},
		{ProjectPodLogsRead, Project, false},
		{ProjectPodLogsRead, ProjectPodsRead, false},
		{Workspace, ProjectRead, false},
		{Settings, SettingsAuditRead, true},
		{Settings, All, false},
		{All, SettingsUsersManage, true},
		{"", ProjectRead, false},
		{"project:made_up", "project:made_up", false},
		{All, "project:made_up", false},
	}
	for _, c := range cases {
		if got := Covers(c.granted, c.required); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.granted, c.required, got, c.want)
		}
	}
}

func TestFrontendDevOnlyReadsPodLogsOfOneProject(t *testing.T) {
	wsA, appX, appY := id(1), id(2), id(3)
	dev := Subject{Grants: []Grant{
		{ProjectRead, ScopeProject, wsA, appX},
		{ProjectPodLogsRead, ScopeProject, wsA, appX},
	}}
	x, y := Resource{wsA, appX}, Resource{wsA, appY}
	allowed := map[string]bool{ProjectRead: true, ProjectPodLogsRead: true}
	for _, p := range Catalog() {
		if got := dev.Can(p.Key, x); got != allowed[p.Key] {
			t.Errorf("project X: Can(%s) = %v, want %v", p.Key, got, allowed[p.Key])
		}
		if dev.Can(p.Key, y) {
			t.Errorf("project Y: Can(%s) leaked from project X", p.Key)
		}
		if dev.Can(p.Key, Resource{}) {
			t.Errorf("instance: Can(%s) leaked from project X", p.Key)
		}
	}
	if !dev.SeesWorkspace(wsA) || dev.SeesWorkspace(id(9)) {
		t.Error("workspace visibility must follow the project grant")
	}
}

func TestScopes(t *testing.T) {
	wsA, wsB, app := id(1), id(2), id(3)
	lead := Subject{Grants: []Grant{{Permission: Project, Scope: ScopeWorkspace, WorkspaceID: wsA}}}
	if !lead.Can(ProjectEnvVarsWrite, Resource{wsA, app}) {
		t.Error("workspace-scoped parent must cover its projects")
	}
	if lead.Can(ProjectRead, Resource{wsB, app}) || lead.Can(ProjectRead, Resource{}) {
		t.Error("workspace grant leaked outside the workspace")
	}
	if (Subject{}).Can(ProjectRead, Resource{wsA, app}) || (Subject{}).SeesWorkspace(wsA) {
		t.Error("zero subject must have no access")
	}
	// A malformed grant without ids must not match the instance resource.
	broken := Subject{Grants: []Grant{{Permission: All, Scope: ScopeWorkspace}, {Permission: All, Scope: ScopeProject}}}
	if broken.Can(SettingsUsersManage, Resource{}) {
		t.Error("grant without an id matched the instance")
	}
	if Grantable(SettingsAuditRead, ScopeWorkspace) || Grantable(ClusterRead, ScopeProject) || Grantable("nope", ScopeGlobal) {
		t.Error("instance permissions must only be grantable globally")
	}
}

func TestCanManageGrantPreventsEscalation(t *testing.T) {
	wsA, wsB, app := id(1), id(2), id(3)
	users := Subject{Grants: []Grant{
		{Permission: SettingsUsersManage, Scope: ScopeGlobal},
		{Permission: ProjectRead, Scope: ScopeGlobal},
	}}
	if !users.CanManageGrant(Grant{ProjectRead, ScopeProject, wsA, app}) {
		t.Error("user manager must be able to grant what they hold")
	}
	for _, g := range []Grant{{Permission: All, Scope: ScopeGlobal}, {ProjectEnvVarsRead, ScopeProject, wsA, app}} {
		if users.CanManageGrant(g) {
			t.Errorf("escalation allowed: %+v", g)
		}
	}
	member := Subject{Grants: []Grant{
		{Permission: Workspace, Scope: ScopeWorkspace, WorkspaceID: wsA},
		{Permission: Project, Scope: ScopeWorkspace, WorkspaceID: wsA},
	}}
	if !member.CanManageGrant(Grant{ProjectPodLogsRead, ScopeProject, wsA, app}) {
		t.Error("members_manage must work inside its workspace")
	}
	if member.CanManageGrant(Grant{ProjectPodLogsRead, ScopeProject, wsB, app}) ||
		member.CanManageGrant(Grant{Permission: ProjectRead, Scope: ScopeGlobal}) {
		t.Error("members_manage leaked outside its workspace")
	}
}
