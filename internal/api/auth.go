package api

import (
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/store"
	"github.com/zkingboos/verto/internal/web"
)

// uiAuth protects the browser UI with the GitHub OAuth session when auth is
// configured. API routes and the health check are registered outside this
// middleware. In dev (auth not configured) the UI stays open.
func (s *Server) uiAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			next.ServeHTTP(w, r)
			return
		}
		if !s.auth.Enabled() {
			ctx := auth.WithRequestAuth(r.Context(), auth.RequestAuth{Enabled: false})
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if c, err := r.Cookie(auth.SessionCookie); err == nil {
			if u, ok := s.auth.ParseSession(c.Value, time.Now()); ok {
				ctx := auth.WithRequestAuth(r.Context(), auth.RequestAuth{
					Enabled: true, Authenticated: true, User: u,
				})
				next.ServeHTTP(w, r.WithContext(ctx))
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

// loginPage shows the GitHub sign-in screen and any OAuth error message.
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	msg := ""
	switch r.URL.Query().Get("error") {
	case "not_allowed":
		msg = "This GitHub account is not a member of an allowed organization."
	case "oauth_failed":
		msg = "GitHub sign-in failed. Please try again."
	}
	next := safeRedirect(r.URL.Query().Get("next"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := web.LoginPage(msg, next).Render(r.Context(), w); err != nil {
		http.Error(w, "render error: "+err.Error(), http.StatusInternalServerError)
	}
}

// authGitHub starts the OAuth flow: signed state cookie + redirect to GitHub.
func (s *Server) authGitHub(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	nonce, err := auth.RandomNonce()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	next := safeRedirect(r.URL.Query().Get("next"))
	state := s.auth.SignState(nonce, next, time.Now())
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookie,
		Value:    state,
		Path:     "/",
		MaxAge:   int(auth.StateTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	http.Redirect(w, r, s.auth.AuthorizeURL(s.oauthRedirectURI(r), state), http.StatusFound)
}

// oauthCallback finishes the flow: verify state, exchange code, check the org
// allow list, upsert the operator and set the signed session cookie.
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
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
	st, ok := s.auth.ParseState(stateParam, time.Now())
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
	token, err := s.auth.Exchange(ctx, code, s.oauthRedirectURI(r))
	if err != nil {
		log.Printf("github oauth exchange: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	ghUser, err := s.auth.FetchUser(ctx, token)
	if err != nil {
		log.Printf("github oauth user: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	// Keep the operator's token inside the signed session so onboarding can
	// list their realms and repositories.
	ghUser.Token = token
	orgs, err := s.auth.UserOrgs(ctx, token)
	if err != nil {
		log.Printf("github oauth orgs: %v", err)
		http.Redirect(w, r, "/login?error=oauth_failed", http.StatusSeeOther)
		return
	}
	if !s.auth.Allowed(ghUser.Login, orgs) {
		log.Printf("github oauth: user %s not in an allowed organization", ghUser.Login)
		http.Redirect(w, r, "/login?error=not_allowed", http.StatusSeeOther)
		return
	}
	if _, err := s.q.UpsertUser(ctx, store.UpsertUserParams{
		GithubID: ghUser.GitHubID,
		Login:    ghUser.Login,
	}); err != nil {
		log.Printf("upsert user %s: %v", ghUser.Login, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    s.auth.SignSession(ghUser, time.Now()),
		Path:     "/",
		MaxAge:   int(auth.SessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureRequest(r),
	})
	http.Redirect(w, r, safeRedirect(st.Redirect), http.StatusSeeOther)
}

// logout clears the session cookie.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) oauthRedirectURI(r *http.Request) string {
	if u := s.auth.Config().RedirectURL; u != "" {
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
