package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/integrations"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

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
	return h.accessView(ctx, env, envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster))
}

// accessView builds the environment's access state. Without a readable policy
// the provider is reported as public, which is also what a missing row means.
func (h *Handler) accessView(ctx context.Context, env store.Environment, hostname string) AccessView {
	view := AccessView{
		Provider:           access.ProviderPublic,
		Hostname:           hostname,
		CloudflareEnabled:  h.integ.CloudflareEnabled(ctx),
		RequiredPermission: rbac.ProjectRead,
	}
	if pol, err := h.integ.AccessPolicy(ctx, env.ID); err != nil {
		log.Printf("access view: load policy for environment %s: %v", env.Name, err)
	} else if pol != nil {
		view.Provider = pol.Provider
		view.AllowedEmails = pol.AllowedEmails
		view.AppID = pol.AppID
		view.RequiredPermission = pol.RequiredPermission
	}
	if st, ok := instance.StateFrom(ctx); ok {
		view.VertoEnabled = st.Gate == instance.GateLogin && st.PublicURL != ""
		if view.VertoEnabled || view.Provider == access.ProviderVerto {
			view.Snippets = access.Snippets(st.PublicURL, env.Namespace, hostname)
		}
	}
	return view
}

// projectPermissions are the choices for what Verto Access requires.
func projectPermissions() []rbac.Permission {
	var out []rbac.Permission
	for _, p := range rbac.Catalog() {
		if p.Key == rbac.Project || p.Parent == rbac.Project {
			out = append(out, p)
		}
	}
	return out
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
	h.renderPage(r, w, "AccessForm", "Access", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "cur": cur, "permissions": projectPermissions()})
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
	required := strings.TrimSpace(r.FormValue("required_permission"))
	if err := h.validateAccess(r.Context(), provider, emails, required); err != nil {
		badRequest(w, err.Error())
		return
	}
	hostname := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	canonical := ""
	if provider != access.ProviderPublic && provider != access.ProviderVerto {
		_, canonical, _ = integrations.ParseAllowList(emails)
	}
	h.renderPage(r, w, "ConfirmAccess", "Confirm access", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "provider": provider, "allowedEmails": canonical, "hostname": hostname, "requiredPermission": required})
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
	required := strings.TrimSpace(r.FormValue("required_permission"))
	if err := h.validateAccess(r.Context(), provider, emails, required); err != nil {
		badRequest(w, err.Error())
		return
	}
	hostname := envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster)
	if _, err := h.integ.ApplyAccess(r.Context(), env.ID, appName+" "+envName, hostname, provider, emails, required); err != nil {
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
func (h *Handler) validateAccess(ctx context.Context, provider, emails, required string) error {
	switch provider {
	case access.ProviderPublic:
		return nil
	case access.ProviderVerto:
		if st, ok := instance.StateFrom(ctx); !ok || st.Gate != instance.GateLogin || st.PublicURL == "" {
			return errors.New("Verto Access needs GitHub sign-in and a public URL; set them up under Onboarding first")
		}
		if required != "" && !rbac.Covers(rbac.Project, required) {
			return errors.New("required permission must be a project permission")
		}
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
