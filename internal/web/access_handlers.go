package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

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
		ProxyMode:          proxyAuto,
	}
	if pol, err := h.integ.AccessPolicy(ctx, env.ID); err != nil {
		log.Printf("access view: load policy for environment %s: %v", env.Name, err)
	} else if pol != nil {
		view.Provider = pol.Provider
		view.AllowedEmails = pol.AllowedEmails
		view.AppID = pol.AppID
		view.RequiredPermission = pol.RequiredPermission
		view.ProxyMode = pol.ProxyMode
		view.ForceHTTPS = pol.ForceHttps
		view.EnforceError = pol.EnforceError
		if pol.EnforcedAt.Valid {
			view.EnforcedAt = pol.EnforcedAt.Time.UTC().Format(time.RFC3339)
		}
	}
	if st, ok := instance.StateFrom(ctx); ok {
		view.PublicHTTPS = strings.HasPrefix(st.PublicURL, "https://")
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
	h.renderPage(r, w, "ConfirmAccess", "Confirm access", "workspaces", false, httpx.Props{"wsName": wsName, "appName": appName, "envName": envName, "provider": provider, "allowedEmails": canonical, "hostname": hostname, "requiredPermission": required, "proxyMode": proxyModeFrom(r), "forceHttps": r.FormValue("force_https") == "1"})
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
	proxyMode := proxyModeFrom(r)
	before, _ := h.integ.AccessPolicy(r.Context(), env.ID)
	wasAuto := before != nil && before.Provider == access.ProviderVerto && before.ProxyMode != proxyManual
	publicURL := ""
	if st, ok := instance.StateFrom(r.Context()); ok {
		publicURL = st.PublicURL
	}

	forceHTTPS := r.FormValue("force_https") == "1"
	// Turning Verto Access on: wire Traefik first and save only once the agent
	// confirms, so the UI never shows "protected" for an open environment.
	var enforcedAt *time.Time
	if provider == access.ProviderVerto && proxyMode == proxyAuto {
		// A deploy already handed to the agent may have its manifests built
		// without the protection; wait for it rather than race it.
		if n, err := h.q.CountInFlightDeploysForEnvironment(r.Context(), env.ID); err != nil {
			serverError(w, err)
			return
		} else if n > 0 {
			http.Error(w, "A deploy of this environment is queued or running. Try again when it finishes, so the new Ingress is protected from the start.", http.StatusConflict)
			return
		}
		res, err := h.enforceProxy(r.Context(), env.ID, true, forceHTTPS, publicURL)
		if err != nil {
			msg := "Verto could not protect this environment automatically, so nothing was changed: " + err.Error()
			if errors.Is(err, errProxyTimeout) {
				msg = "Verto could not confirm the protection: " + err.Error()
			}
			http.Error(w, msg+". If this cluster does not use Traefik, or the Ingress is not managed by Verto, choose \"I wire the proxy myself\".", http.StatusBadGateway)
			return
		}
		if res.Applied {
			now := time.Now()
			enforcedAt = &now
		}
	}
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
	if provider != access.ProviderVerto {
		proxyMode = proxyAuto
	}
	if _, err := h.integ.SetAccessProxy(r.Context(), env.ID, proxyMode, forceHTTPS && provider == access.ProviderVerto, enforcedAt); err != nil {
		serverError(w, err)
		return
	}
	// Turning it off (or to Cloudflare, or to manual wiring): take Verto's
	// Middleware back out. The policy is already saved and the verify endpoint
	// answers 200 for it, so a failure here leaves a harmless leftover that the
	// next deploy replaces.
	if wasAuto && !(provider == access.ProviderVerto && proxyMode == proxyAuto) {
		if _, err := h.enforceProxy(r.Context(), env.ID, false, false, publicURL); err != nil {
			log.Printf("access: remove proxy wiring for %s/%s: %v", appName, envName, err)
		}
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

// proxyModeFrom reads the "I wire the proxy myself" choice; anything but an
// explicit "manual" means Verto wires Traefik.
func proxyModeFrom(r *http.Request) string {
	if r.FormValue("proxy_mode") == proxyManual {
		return proxyManual
	}
	return proxyAuto
}
