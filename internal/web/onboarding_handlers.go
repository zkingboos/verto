package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/rbac"
)

// ---- first-access onboarding ----

const maxOnboardingFormBytes = 64 << 10

// Onboarding steps, in order.
const (
	stepUnlock  = "unlock" // asks for the setup token first
	stepWelcome = "welcome"
	stepGitHub  = "github"
	stepAdmin   = "admin"
	stepPolicy  = "policy"
)

// onboardingStep resolves the step to show: nothing can be skipped, and once
// an administrator exists only the settings and the access policy remain.
func onboardingStep(st instance.State, requested string) string {
	if !st.OnboardingOpen {
		if requested == stepGitHub {
			return stepGitHub
		}
		return stepPolicy
	}
	switch requested {
	case stepGitHub:
		return stepGitHub
	case stepAdmin:
		if st.Auth.Enabled() {
			return stepAdmin
		}
		return stepGitHub
	}
	return stepWelcome
}

func (h *Handler) renderOnboarding(w http.ResponseWriter, r *http.Request, status int, step, message string, form *instance.GitHubSettings) {
	st, _ := instance.StateFrom(r.Context())
	if st.OnboardingOpen && !st.Unlocked { // reveal nothing about the instance yet
		renderBare(w, r, status, "OnboardingPage", "Set up Verto", httpx.Props{"step": stepUnlock, "errorMessage": message})
		return
	}
	// Secrets are write-only: the page only learns whether one is stored.
	github := map[string]any{
		"publicURL": st.PublicURL, "publicURLFromEnv": st.PublicURLFromEnv,
		"clientID": st.OAuthClientID, "clientSecretSet": st.OAuthSecretSet, "oauthFromEnv": st.OAuthFromEnv,
		"appID": st.AppID, "appInstallationID": st.AppInstallation,
		"appPrivateKeySet": st.AppPrivateKeySet, "appFromEnv": st.AppFromEnv,
		"callbackOverride": "",
	}
	if st.OAuthFromEnv {
		callback := st.Auth.Config().RedirectURL
		if callback == "" {
			callback = instance.CallbackURL(requestOrigin(r))
		}
		github["callbackOverride"] = callback
	}
	if st.PublicURL == "" {
		github["publicURL"] = requestOrigin(r)
	}
	if form != nil {
		if !st.PublicURLFromEnv {
			github["publicURL"] = form.PublicURL
		}
		if !st.OAuthFromEnv {
			github["clientID"] = form.ClientID
		}
		if !st.AppFromEnv {
			github["appID"], github["appInstallationID"] = form.AppID, form.AppInstallationID
		}
	}
	restore, err := h.restoreOption(r, st)
	if err != nil {
		serverError(w, err)
		return
	}
	renderBare(w, r, status, "OnboardingPage", "Set up Verto", httpx.Props{
		"step":             step,
		"setupCompleted":   !st.OnboardingOpen,
		"authReady":        st.Auth.Enabled(),
		"github":           github,
		"registrationMode": st.RegistrationMode,
		"authURL":          authStartURL("/onboarding"),
		"saved":            r.URL.Query().Get("saved") == "1",
		"errorMessage":     message,
		"restore":          restore,
	})
}

// restoreOption describes "Restore from backup" in Step 1. An unclaimed
// instance can already hold data, which that restore never overwrites.
func (h *Handler) restoreOption(r *http.Request, st instance.State) (map[string]any, error) {
	option := map[string]any{"available": false, "action": "/onboarding/restore"}
	if h.restore == nil || !st.OnboardingOpen {
		return option, nil
	}
	hasData, err := h.q.IsInstanceInitialized(r.Context())
	if err != nil {
		return nil, err
	}
	option["available"], option["hasData"] = !hasData, hasData
	if limit, ok := h.restore.(interface{ MaxUploadBytes() int64 }); ok {
		option["maxUploadBytes"] = limit.MaxUploadBytes()
	}
	return option, nil
}

func (h *Handler) onboardingPage(w http.ResponseWriter, r *http.Request) {
	st, _ := instance.StateFrom(r.Context())
	message := ""
	if r.URL.Query().Get("error") == "restore_failed" {
		message = "The backup could not be restored. Check the file and the passphrase, then try again."
	}
	h.renderOnboarding(w, r, http.StatusOK, onboardingStep(st, r.URL.Query().Get("step")), message, nil)
}

// unlockOnboarding exchanges the setup token from the server log for a cookie
// that the following steps, including the GitHub sign-in, require.
func (h *Handler) unlockOnboarding(w http.ResponseWriter, r *http.Request) {
	st, _ := instance.StateFrom(r.Context())
	if !st.OnboardingOpen {
		redirect(w, r, "/onboarding")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxOnboardingFormBytes)
	if !st.CheckSetupToken(r.FormValue("setup_token")) {
		h.renderOnboarding(w, r, http.StatusForbidden, stepUnlock, "That is not the setup token. Copy it from the latest server log.", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: instance.SetupCookie, Value: st.SetupCookieValue(), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(requestOrigin(r), "https://"),
	})
	redirect(w, r, "/onboarding")
}

func (h *Handler) saveOnboardingGitHub(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOnboardingFormBytes)
	if err := r.ParseForm(); err != nil {
		badRequest(w, "invalid form")
		return
	}
	in := instance.GitHubSettings{
		PublicURL:         strings.TrimSpace(r.FormValue("public_url")),
		ClientID:          strings.TrimSpace(r.FormValue("client_id")),
		ClientSecret:      r.FormValue("client_secret"),
		AppID:             strings.TrimSpace(r.FormValue("app_id")),
		AppInstallationID: strings.TrimSpace(r.FormValue("app_installation_id")),
		AppPrivateKey:     r.FormValue("app_private_key"),
	}
	if err := h.inst.SaveGitHub(r.Context(), in); err != nil {
		var invalid instance.ValidationError
		if errors.As(err, &invalid) {
			h.renderOnboarding(w, r, http.StatusBadRequest, stepGitHub, invalid.Msg, &in)
			return
		}
		serverError(w, err)
		return
	}
	if st, _ := instance.StateFrom(r.Context()); !st.OnboardingOpen {
		redirect(w, r, "/onboarding?step="+stepGitHub+"&saved=1")
		return
	}
	redirect(w, r, "/onboarding?step="+stepAdmin)
}

// saveOnboardingPolicy is Step 4. It needs the administrator created in Step
// 3, unlike the earlier steps.
func (h *Handler) saveOnboardingPolicy(w http.ResponseWriter, r *http.Request) {
	st, _ := instance.StateFrom(r.Context())
	if st.OnboardingOpen || !rbac.SubjectFrom(r.Context()).SuperAdmin {
		redirect(w, r, "/onboarding?step="+stepAdmin)
		return
	}
	if err := h.inst.SetRegistrationMode(r.Context(), strings.TrimSpace(r.FormValue("registration_mode"))); err != nil {
		writeInstanceError(w, err)
		return
	}
	redirect(w, r, "/")
}

// restoreOnboarding hands the upload to the backup engine (WithRestore),
// only while the instance is still unclaimed.
func (h *Handler) restoreOnboarding(w http.ResponseWriter, r *http.Request) {
	st, _ := instance.StateFrom(r.Context())
	switch {
	case !st.OnboardingOpen:
		h.forbidden(w, r, "an instance that has not been set up")
	case h.restore == nil:
		h.renderOnboarding(w, r, http.StatusNotImplemented, stepWelcome, "Restoring from a backup is not available in this build.", nil)
	default:
		h.restore.ServeHTTP(w, r)
	}
}
