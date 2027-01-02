package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// ---- users, invitations and permissions ----

const maxGrantsPerRequest = 1000

var githubLoginPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

// GrantView is one permission on one scope. ID is the workspace or project id.
type GrantView struct {
	Permission string `json:"permission"`
	Scope      string `json:"scope"`
	ID         string `json:"id"`
	// Locked grants are shown but cannot be changed by the viewer.
	Locked bool `json:"locked"`
}

type UserView struct {
	ID         string      `json:"id"`
	Login      string      `json:"login"`
	AvatarURL  string      `json:"avatarURL"`
	Status     string      `json:"status"`
	SuperAdmin bool        `json:"superAdmin"`
	Self       bool        `json:"self"`
	LastLogin  string      `json:"lastLogin"`
	Grants     []GrantView `json:"grants"`
}

type InvitationView struct {
	ID        string      `json:"id"`
	Login     string      `json:"login"`
	AvatarURL string      `json:"avatarURL"`
	Created   string      `json:"created"`
	Grants    []GrantView `json:"grants"`
}

type scopeProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type scopeWorkspace struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Projects []scopeProject `json:"projects"`
}

func grantID(g rbac.Grant) string {
	switch g.Scope {
	case rbac.ScopeWorkspace:
		return deploy.UUIDString(g.WorkspaceID)
	case rbac.ScopeProject:
		return deploy.UUIDString(g.AppID)
	}
	return ""
}

func (h *Handler) usersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	subject := rbac.SubjectFrom(ctx)
	managesAll := subject.Can(rbac.SettingsUsersManage, rbac.Resource{})

	users, err := h.q.ListUsers(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	invitations, err := h.q.ListPendingInvitations(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	grants, err := h.q.ListAllGrants(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	targets, err := h.q.ListScopeTargets(ctx)
	if err != nil {
		serverError(w, err)
		return
	}

	// Workspace member managers only learn about grants they could change.
	byOwner := map[pgtype.UUID][]GrantView{}
	for _, g := range grants {
		grant := rbac.Grant{Permission: g.Permission, Scope: g.Scope, WorkspaceID: g.WorkspaceID, AppID: g.AppID}
		if g.Scope == rbac.ScopeProject {
			grant.WorkspaceID = g.AppWorkspaceID
		}
		manageable := subject.CanManageGrant(grant)
		if !manageable && !managesAll {
			continue
		}
		owner := g.UserID
		if !owner.Valid {
			owner = g.InvitationID
		}
		byOwner[owner] = append(byOwner[owner], GrantView{
			Permission: g.Permission, Scope: g.Scope, ID: grantID(grant), Locked: !manageable,
		})
	}
	orEmpty := func(v []GrantView) []GrantView {
		if v == nil {
			return []GrantView{}
		}
		return v
	}

	userViews := make([]UserView, 0, len(users))
	for _, u := range users {
		userViews = append(userViews, UserView{
			ID: deploy.UUIDString(u.ID), Login: u.Login, AvatarURL: safeAvatar(u.AvatarUrl), Status: u.Status,
			SuperAdmin: u.IsSuperAdmin, Self: u.ID == subject.UserID, LastLogin: timeAgo(u.LastLoginAt),
			Grants: orEmpty(byOwner[u.ID]),
		})
	}
	invViews := make([]InvitationView, 0, len(invitations))
	for _, inv := range invitations {
		if !managesAll && len(byOwner[inv.ID]) == 0 {
			continue
		}
		invViews = append(invViews, InvitationView{
			ID: deploy.UUIDString(inv.ID), Login: inv.Login, AvatarURL: safeAvatar(inv.AvatarUrl),
			Created: timeAgo(inv.CreatedAt), Grants: orEmpty(byOwner[inv.ID]),
		})
	}

	// Offer only scopes and permissions the viewer could actually hand out.
	offered := map[string][]string{}
	offer := func(key string, g rbac.Grant) {
		for _, p := range rbac.Catalog() {
			g.Permission = p.Key
			if rbac.Grantable(p.Key, g.Scope) && subject.CanManageGrant(g) {
				offered[key] = append(offered[key], p.Key)
			}
		}
	}
	offer("", rbac.Grant{Scope: rbac.ScopeGlobal})
	scopes := []scopeWorkspace{}
	for _, t := range targets {
		wsID := deploy.UUIDString(t.WorkspaceID)
		if len(scopes) == 0 || scopes[len(scopes)-1].ID != wsID {
			offer(wsID, rbac.Grant{Scope: rbac.ScopeWorkspace, WorkspaceID: t.WorkspaceID})
			scopes = append(scopes, scopeWorkspace{ID: wsID, Name: t.WorkspaceName, Projects: []scopeProject{}})
		}
		if t.AppID.Valid && t.AppName != nil {
			appID := deploy.UUIDString(t.AppID)
			offer(appID, rbac.Grant{Scope: rbac.ScopeProject, WorkspaceID: t.WorkspaceID, AppID: t.AppID})
			ws := &scopes[len(scopes)-1]
			ws.Projects = append(ws.Projects, scopeProject{ID: appID, Name: *t.AppName})
		}
	}
	visible := scopes[:0]
	for _, ws := range scopes {
		usable := len(offered[ws.ID]) > 0
		for _, p := range ws.Projects {
			usable = usable || len(offered[p.ID]) > 0
		}
		if usable {
			visible = append(visible, ws)
		}
	}

	st, _ := instance.StateFrom(ctx)
	h.renderPage(r, w, "UsersPage", "Users & access", "users", false, httpx.Props{
		"users": userViews, "invitations": invViews, "scopes": visible, "offered": offered,
		"catalog":          rbac.Catalog(),
		"registrationMode": st.RegistrationMode,
		"authEnabled":      st.Gate == instance.GateLogin,
		"canManageAll":     managesAll,
		"isSuperAdmin":     subject.SuperAdmin,
	})
}

func safeAvatar(raw string) string {
	safe, err := ValidateAvatarURL(raw)
	if err != nil {
		return ""
	}
	return safe
}

func (h *Handler) saveRegistrationPolicy(w http.ResponseWriter, r *http.Request) {
	if err := h.inst.SetRegistrationMode(r.Context(), strings.TrimSpace(r.FormValue("registration_mode"))); err != nil {
		writeInstanceError(w, err)
		return
	}
	redirect(w, r, "/settings/users")
}

func writeInstanceError(w http.ResponseWriter, err error) {
	var invalid instance.ValidationError
	if errors.As(err, &invalid) {
		badRequest(w, invalid.Msg)
		return
	}
	serverError(w, err)
}

// parseGrants reads the "grants" form field (a JSON array of permission,
// scope and id), validates it against the catalog and the existing scopes,
// and removes duplicates.
func parseGrants(ctx context.Context, q *store.Queries, raw string) ([]rbac.Grant, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var in []GrantView
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, instance.ValidationError{Msg: "invalid permissions"}
	}
	if len(in) > maxGrantsPerRequest {
		return nil, instance.ValidationError{Msg: "too many permissions"}
	}
	targets, err := q.ListScopeTargets(ctx)
	if err != nil {
		return nil, err
	}
	scopes := map[string]rbac.Grant{rbac.ScopeGlobal + "/": {Scope: rbac.ScopeGlobal}}
	for _, t := range targets {
		scopes[rbac.ScopeWorkspace+"/"+deploy.UUIDString(t.WorkspaceID)] = rbac.Grant{Scope: rbac.ScopeWorkspace, WorkspaceID: t.WorkspaceID}
		if t.AppID.Valid {
			scopes[rbac.ScopeProject+"/"+deploy.UUIDString(t.AppID)] = rbac.Grant{Scope: rbac.ScopeProject, WorkspaceID: t.WorkspaceID, AppID: t.AppID}
		}
	}
	seen := map[rbac.Grant]bool{}
	out := make([]rbac.Grant, 0, len(in))
	for _, v := range in {
		g, ok := scopes[v.Scope+"/"+v.ID]
		if !ok || !rbac.Grantable(v.Permission, v.Scope) {
			return nil, instance.ValidationError{Msg: "unknown permission or scope"}
		}
		g.Permission = v.Permission
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out, nil
}

func describeGrant(g rbac.Grant) string {
	if g.Scope == rbac.ScopeGlobal {
		return g.Permission + " on " + g.Scope
	}
	return g.Permission + " on " + g.Scope + " " + grantID(g)
}

func grantParams(g rbac.Grant, createdBy pgtype.UUID) store.CreateGrantParams {
	p := store.CreateGrantParams{Permission: g.Permission, Scope: g.Scope, CreatedBy: createdBy}
	switch g.Scope {
	case rbac.ScopeWorkspace:
		p.WorkspaceID = g.WorkspaceID
	case rbac.ScopeProject:
		p.AppID = g.AppID
	}
	return p
}

var errForbiddenGrant = errors.New("grant exceeds the caller's own access")

func (h *Handler) createInvitation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	subject := rbac.SubjectFrom(ctx)
	login := strings.TrimPrefix(strings.TrimSpace(r.FormValue("login")), "@")
	if !githubLoginPattern.MatchString(login) {
		badRequest(w, "a valid GitHub username is required")
		return
	}
	grants, err := parseGrants(ctx, h.q, r.FormValue("grants"))
	if err != nil {
		writeInstanceError(w, err)
		return
	}
	for _, g := range grants {
		if !subject.CanManageGrant(g) {
			h.forbidden(w, r, g.Permission)
			return
		}
	}
	if len(grants) == 0 && !subject.Can(rbac.SettingsUsersManage, rbac.Resource{}) {
		badRequest(w, "select at least one permission")
		return
	}
	params := store.CreateInvitationParams{Login: login, InvitedBy: subject.UserID}
	// Pin the invitation to the account that owns the username today. This is
	// best effort: GitHub being unreachable must not block invitations.
	if ra := auth.RequestAuthFromContext(ctx); ra.User.Token != "" {
		gh, err := h.auth.LookupUser(ctx, ra.User.Token, login)
		switch {
		case err == nil:
			params.Login, params.GithubID, params.AvatarUrl = gh.Login, &gh.GitHubID, gh.AvatarURL
			if _, err := h.q.GetUserByGitHubID(ctx, gh.GitHubID); err == nil {
				badRequest(w, login+" already has an account here")
				return
			}
		case errors.Is(err, auth.ErrNotFound):
			badRequest(w, "GitHub user "+login+" does not exist")
			return
		}
	}
	if _, err := h.q.GetUserByLogin(ctx, params.Login); err == nil {
		badRequest(w, login+" already has an account here")
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		serverError(w, err)
		return
	}
	err = h.q.InTx(ctx, func(q *store.Queries) error {
		inv, err := q.CreateInvitation(ctx, params)
		if err != nil {
			return err
		}
		for _, g := range grants {
			p := grantParams(g, subject.UserID)
			p.InvitationID = inv.ID
			if err := q.CreateGrant(ctx, p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if isUniqueViolation(err) {
			badRequest(w, login+" is already invited")
			return
		}
		serverError(w, err)
		return
	}
	var added []string
	for _, g := range grants {
		added = append(added, describeGrant(g))
	}
	audit.SetResource(ctx, "invitation", params.Login)
	audit.AddList(ctx, "grants_added", added)
	redirect(w, r, "/settings/users")
}

func (h *Handler) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid invitation id")
		return
	}
	inv, err := h.q.GetInvitation(ctx, id)
	if err != nil {
		notFound(w, r, err)
		return
	}
	subject := rbac.SubjectFrom(ctx)
	if !subject.Can(rbac.SettingsUsersManage, rbac.Resource{}) {
		// Member managers may only withdraw invitations entirely within reach.
		all, err := h.q.ListAllGrants(ctx)
		if err != nil {
			serverError(w, err)
			return
		}
		reachable := 0
		for _, g := range all {
			if g.InvitationID != id {
				continue
			}
			grant := rbac.Grant{Permission: g.Permission, Scope: g.Scope, WorkspaceID: g.WorkspaceID, AppID: g.AppID}
			if g.Scope == rbac.ScopeProject {
				grant.WorkspaceID = g.AppWorkspaceID
			}
			if !subject.CanManageGrant(grant) {
				h.forbidden(w, r, rbac.SettingsUsersManage)
				return
			}
			reachable++
		}
		if reachable == 0 {
			h.forbidden(w, r, rbac.SettingsUsersManage)
			return
		}
	}
	if err := h.q.RevokeInvitation(ctx, id); err != nil {
		serverError(w, err)
		return
	}
	audit.SetResource(ctx, "invitation", inv.Login)
	redirect(w, r, "/settings/users")
}

// targetUser loads the user in the route.
func (h *Handler) targetUser(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	id, err := deploy.ParseUUID(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid user id")
		return store.User{}, false
	}
	u, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		notFound(w, r, err)
		return store.User{}, false
	}
	audit.SetResource(r.Context(), "user", u.Login)
	return u, true
}

// updateUserGrants replaces the part of a user's grants the caller may
// manage. Grants out of the caller's reach are kept as they are, and adding
// one is refused.
func (h *Handler) updateUserGrants(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user, ok := h.targetUser(w, r)
	if !ok {
		return
	}
	wanted, err := parseGrants(ctx, h.q, r.FormValue("grants"))
	if err != nil {
		writeInstanceError(w, err)
		return
	}
	subject := rbac.SubjectFrom(ctx)
	var added, removed []string
	err = h.q.InTx(ctx, func(q *store.Queries) error {
		if err := q.LockUserAdministration(ctx); err != nil {
			return err
		}
		rows, err := q.ListGrantsForUser(ctx, user.ID)
		if err != nil {
			return err
		}
		keep := map[rbac.Grant]bool{}
		for _, g := range wanted {
			keep[g] = true
		}
		current := map[rbac.Grant]bool{}
		for _, row := range rows {
			g := rbac.Grant{Permission: row.Permission, Scope: row.Scope, WorkspaceID: row.WorkspaceRef, AppID: row.AppID}
			current[g] = true
			if keep[g] || !subject.CanManageGrant(g) {
				continue
			}
			if err := q.DeleteGrant(ctx, row.ID); err != nil {
				return err
			}
			removed = append(removed, describeGrant(g))
		}
		for _, g := range wanted {
			if current[g] {
				continue
			}
			if !subject.CanManageGrant(g) {
				return errForbiddenGrant
			}
			p := grantParams(g, subject.UserID)
			p.UserID = user.ID
			if err := q.CreateGrant(ctx, p); err != nil {
				return err
			}
			added = append(added, describeGrant(g))
		}
		return nil
	})
	if errors.Is(err, errForbiddenGrant) {
		h.forbidden(w, r, rbac.SettingsUsersManage)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	audit.AddList(ctx, "grants_added", added)
	audit.AddList(ctx, "grants_removed", removed)
	redirect(w, r, "/settings/users")
}

var errLastSuperAdmin = errors.New("the last active super admin cannot be disabled or demoted")

// changeSuperAdmin runs a change that may take a super admin away, making
// sure another active one remains. The lock keeps two admins from demoting
// each other at the same time.
func (h *Handler) changeSuperAdmin(ctx context.Context, user store.User, removes bool, change func(*store.Queries) error) error {
	return h.q.InTx(ctx, func(q *store.Queries) error {
		if err := q.LockUserAdministration(ctx); err != nil {
			return err
		}
		if removes && user.IsSuperAdmin {
			others, err := q.CountOtherActiveSuperAdmins(ctx, user.ID)
			if err != nil {
				return err
			}
			if others == 0 {
				return errLastSuperAdmin
			}
		}
		return change(q)
	})
}

func (h *Handler) finishUserChange(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errLastSuperAdmin):
		badRequest(w, err.Error())
	case err != nil:
		serverError(w, err)
	default:
		redirect(w, r, "/settings/users")
	}
}

func (h *Handler) updateUserStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.targetUser(w, r)
	if !ok {
		return
	}
	status := strings.TrimSpace(r.FormValue("status"))
	if status != instance.StatusActive && status != instance.StatusDisabled {
		badRequest(w, "status must be active or disabled")
		return
	}
	subject := rbac.SubjectFrom(r.Context())
	if user.IsSuperAdmin && !subject.SuperAdmin {
		h.forbidden(w, r, "super admin")
		return
	}
	h.finishUserChange(w, r, h.changeSuperAdmin(r.Context(), user, status == instance.StatusDisabled, func(q *store.Queries) error {
		return q.SetUserStatus(r.Context(), store.SetUserStatusParams{ID: user.ID, Status: status})
	}))
}

func (h *Handler) updateUserSuperAdmin(w http.ResponseWriter, r *http.Request) {
	if !rbac.SubjectFrom(r.Context()).SuperAdmin {
		h.forbidden(w, r, "super admin")
		return
	}
	user, ok := h.targetUser(w, r)
	if !ok {
		return
	}
	promote := r.FormValue("super_admin") == "true"
	h.finishUserChange(w, r, h.changeSuperAdmin(r.Context(), user, !promote, func(q *store.Queries) error {
		return q.SetUserSuperAdmin(r.Context(), store.SetUserSuperAdminParams{ID: user.ID, IsSuperAdmin: promote})
	}))
}
