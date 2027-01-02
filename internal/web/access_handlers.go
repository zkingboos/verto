package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/integrations"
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
	access := AccessView{
		Provider:          "public",
		Hostname:          envHostname(ws.BaseDomain, app.Name, env.Name, ws.Cluster),
		CloudflareEnabled: h.integ.CloudflareEnabled(ctx),
	}
	if pol, err := h.integ.AccessPolicy(ctx, env.ID); err == nil && pol != nil {
		access.Provider = pol.Provider
		access.AllowedEmails = pol.AllowedEmails
		access.AppID = pol.AppID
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
	h.renderPage(r, w, "AccessForm", "Access", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "cur": cur})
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
	h.renderPage(r, w, "ConfirmAccess", "Confirm access", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "provider": provider, "allowedEmails": canonical, "hostname": hostname})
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
