package api

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zkingboos/verto/internal/audit"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/web"
)

// uiAuth decides who a browser request acts as and stores the subject for the
// route authorization that follows. Machine API routes, login and the health
// check are registered outside this middleware.
func (s *Server) uiAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") || r.URL.Path == "/favicon.svg" {
			next.ServeHTTP(w, r)
			return
		}
		st, ok := s.loadState(w, r)
		if !ok {
			return
		}
		st.Unlocked = st.SetupUnlocked(r)
		ctx := instance.WithState(r.Context(), st)
		onboarding := r.URL.Path == "/onboarding" || strings.HasPrefix(r.URL.Path, "/onboarding/")

		if r.URL.Path == "/onboarding/restore" && !st.OnboardingOpen {
			// Claimed: refused for everyone, signed in or not.
			http.Error(w, "this instance is already set up", http.StatusForbidden)
			return
		}

		switch {
		case onboarding && st.OnboardingOpen:
			// Nobody administers the instance yet: the setup token stands in
			// for a session. Without it only the form asking for it works.
			if st.Unlocked {
				audit.SetActor(ctx, audit.ActorSystem, "", "setup")
			} else if r.URL.Path != "/onboarding" && r.URL.Path != "/onboarding/unlock" {
				http.Error(w, "the setup token is required; open /onboarding", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		case st.Gate == instance.GateOnboarding:
			http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
			return
		case st.Gate == instance.GateLocked:
			signInUnavailable(w)
			return
		case st.Gate == instance.GateOpen:
			if onboarding {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			audit.SetActor(ctx, audit.ActorUser, "", "local operator")
			ctx = auth.WithRequestAuth(ctx, auth.RequestAuth{Enabled: false})
			next.ServeHTTP(w, r.WithContext(rbac.WithSubject(ctx, rbac.LocalOperator())))
			return
		}

		if u, ok := sessionUser(r, st.Auth); ok {
			subject, row, err := s.inst.Subject(r.Context(), u.GitHubID)
			if errors.Is(err, instance.ErrUnknownUser) && st.NeedsSetup() {
				// A valid session already passed GitHub login and the org allow
				// list, so it bootstraps the instance like a fresh login would.
				if _, err = s.inst.CompleteLogin(r.Context(), u, !st.OnboardingOpen); err == nil {
					subject, row, err = s.inst.Subject(r.Context(), u.GitHubID)
				}
			}
			switch {
			case err == nil:
				u.Login, u.AvatarURL = row.Login, row.AvatarUrl
				if subject.SuperAdmin || len(subject.Grants) > 0 {
					audit.SetActor(ctx, audit.ActorUser, deploy.UUIDString(row.ID), row.Login)
				} else { // with open registration this can be anyone
					audit.SetUnverifiedActor(ctx, audit.ActorUser, deploy.UUIDString(row.ID), row.Login)
				}
				ctx = auth.WithRequestAuth(ctx, auth.RequestAuth{Enabled: true, Authenticated: true, User: u})
				next.ServeHTTP(w, r.WithContext(rbac.WithSubject(ctx, subject)))
				return
			case !isLoginRejection(err):
				log.Printf("load session subject: %v", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
		}
		target := "/login"
		if r.Method == http.MethodGet {
			if nextPath := safeRedirect(r.URL.RequestURI()); nextPath != "/" {
				target += "?next=" + url.QueryEscape(nextPath)
			}
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	})
}

// loadState resolves the instance state, answering 500 when it cannot: a
// request must never fall back to open access because the database failed.
func (s *Server) loadState(w http.ResponseWriter, r *http.Request) (instance.State, bool) {
	st, err := s.inst.Load(r.Context())
	if err != nil {
		log.Printf("instance state: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return st, false
	}
	return st, true
}

func sessionUser(r *http.Request, a *auth.Service) (auth.User, bool) {
	c, err := r.Cookie(auth.SessionCookie)
	if err != nil {
		return auth.User{}, false
	}
	return a.ParseSession(c.Value, time.Now())
}

func isLoginRejection(err error) bool {
	return errors.Is(err, instance.ErrUnknownUser) || errors.Is(err, instance.ErrDisabled) || errors.Is(err, instance.ErrNotInvited)
}

func signInUnavailable(w http.ResponseWriter) {
	http.Error(w, "This Verto instance is set up, but its GitHub sign-in settings are missing. "+
		"Set VERTO_GITHUB_OAUTH_CLIENT_ID and VERTO_GITHUB_OAUTH_CLIENT_SECRET and restart.", http.StatusServiceUnavailable)
}

// loginState loads the state for the login routes and answers the cases in
// which there is nothing to log in to.
func (s *Server) loginState(w http.ResponseWriter, r *http.Request) (instance.State, bool) {
	st, ok := s.loadState(w, r)
	if !ok {
		return st, false
	}
	switch {
	case st.Gate == instance.GateOpen:
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return st, false
	case st.Gate == instance.GateLocked:
		signInUnavailable(w)
		return st, false
	case !st.Auth.Enabled(), st.OnboardingOpen && !st.SetupUnlocked(r):
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return st, false
	}
	return st, true
}

// loginPage shows the GitHub sign-in screen and any OAuth error message.
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.loginState(w, r)
	if !ok {
		return
	}
	if st.Gate == instance.GateOnboarding {
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return
	}
	msg := ""
	switch r.URL.Query().Get("error") {
	case "not_allowed":
		msg = "This GitHub account is not a member of an allowed organization."
	case "not_invited":
		msg = "This Verto instance is invite-only. Ask an administrator to invite your GitHub username."
	case "disabled":
		msg = "This account has been disabled by an administrator."
	case "oauth_failed":
		msg = "GitHub sign-in failed. Please try again."
	}
	next := safeRedirect(r.URL.Query().Get("next"))
	// A protected environment sent the visitor here to sign in.
	if returnTo := r.URL.Query().Get("return_to"); returnTo != "" {
		if _, _, err := s.accessReturn(r.Context(), returnTo); err != nil {
			writeAccessReturnError(w, err)
			return
		}
		next = accessAuthorizePath + "?return_to=" + url.QueryEscape(returnTo)
		if _, ok := sessionUser(r, st.Auth); ok {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
	}
	web.RenderLogin(w, r, msg, next)
}

// authGitHub starts the OAuth flow: signed state cookie + redirect to GitHub.
func (s *Server) authGitHub(w http.ResponseWriter, r *http.Request) {
	st, ok := s.loginState(w, r)
	if !ok {
		return
	}
	nonce, err := auth.RandomNonce()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	next := safeRedirect(r.URL.Query().Get("next"))
	state := st.Auth.SignState(nonce, next, time.Now())
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookie,
		Value:    state,
		Path:     "/",
		MaxAge:   int(auth.StateTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	http.Redirect(w, r, st.Auth.AuthorizeURL(s.oauthRedirectURI(r, st.Auth), state), http.StatusFound)
}

// oauthCallback finishes the flow: verify state, exchange code, check the org
// allow list, upsert the operator and set the signed session cookie.
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	inst, ok := s.loginState(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("error") != "" {
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	stateParam := q.Get("state")
	stateCookie, err := r.Cookie(auth.StateCookie)
	if err != nil || stateParam == "" || stateCookie.Value != stateParam {
		http.Error(w, "invalid oauth state", http.StatusBadRequest)
		return
	}
	st, ok := inst.Auth.ParseState(stateParam, time.Now())
	if !ok {
		http.Error(w, "invalid or expired oauth state", http.StatusBadRequest)
		return
	}
	// state cookie is single-use.
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	code := q.Get("code")
	if code == "" {
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	token, err := inst.Auth.Exchange(ctx, code, s.oauthRedirectURI(r, inst.Auth))
	if err != nil {
		log.Printf("github oauth exchange: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	ghUser, err := inst.Auth.FetchUser(ctx, token)
	if err != nil {
		log.Printf("github oauth user: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	// Keep the operator's token inside the signed session so onboarding can
	// list their realms and repositories.
	ghUser.Token = token
	orgs, err := inst.Auth.UserOrgs(ctx, token)
	if err != nil {
		log.Printf("github oauth orgs: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	if !inst.Auth.Allowed(ghUser.Login, orgs) {
		log.Printf("github oauth: user %s not in an allowed organization", ghUser.Login)
		http.Redirect(w, r, "/login?error=not_allowed", http.StatusSeeOther)
		return
	}
	login, err := s.inst.CompleteLogin(ctx, ghUser, !inst.OnboardingOpen || inst.SetupUnlocked(r))
	switch {
	case errors.Is(err, instance.ErrNotInvited):
		log.Printf("github oauth: user %s is not invited", ghUser.Login)
		http.Redirect(w, r, "/login?error=not_invited", http.StatusSeeOther)
		return
	case errors.Is(err, instance.ErrSetupLocked):
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return
	case errors.Is(err, instance.ErrDisabled):
		http.Redirect(w, r, "/login?error=disabled", http.StatusSeeOther)
		return
	case err != nil:
		log.Printf("complete login of %s: %v", ghUser.Login, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if login.Bootstrapped {
		// The moment an instance gets its first administrator is worth a
		// record even though the OAuth callback is a GET.
		audit.SetActor(ctx, audit.ActorUser, deploy.UUIDString(login.User.ID), login.User.Login)
		audit.Mark(ctx, "onboarding.first_admin")
		audit.SetResource(ctx, "user", login.User.Login)
		log.Printf("first administrator created: %s", login.User.Login)
		http.SetCookie(w, &http.Cookie{Name: instance.SetupCookie, Path: "/", MaxAge: -1, HttpOnly: true})
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    inst.Auth.SignSession(ghUser, time.Now()),
		Path:     "/",
		MaxAge:   int(auth.SessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	target := safeRedirect(st.Redirect)
	if !login.Bootstrapped && target == "/onboarding" {
		target = "/" // someone else finished the setup first
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// logout clears the session cookie.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if st, err := s.inst.Load(r.Context()); err == nil {
		if u, ok := sessionUser(r, st.Auth); ok {
			audit.SetActor(r.Context(), audit.ActorUser, "", u.Login)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) oauthRedirectURI(r *http.Request, a *auth.Service) string {
	if u := a.Config().RedirectURL; u != "" {
		return u
	}
	scheme := "http"
	if s.secureRequest(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/oauth/callback"
}

// safeRedirect only allows local absolute paths as post-login targets.
func safeRedirect(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(p, "\\") {
		return "/"
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	for _, prefix := range []string{"/login", "/auth/", "/oauth/", "/logout"} {
		if p == prefix || strings.HasPrefix(p, prefix) {
			return "/"
		}
	}
	return p
}
