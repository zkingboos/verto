package api

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/access"
	"github.com/zkingboos/verto/internal/auth"
	"github.com/zkingboos/verto/internal/instance"
	"github.com/zkingboos/verto/internal/rbac"
	"github.com/zkingboos/verto/internal/store"
)

// Verto-native access. A reverse proxy asks accessVerify about every request
// to an environment (Traefik ForwardAuth, Nginx auth_request). Visitors sign
// in on the central's hostname, and accessAuthorize then carries the result
// to the environment's hostname in a single-use one-minute ticket, which accessVerify
// swaps for a cookie valid on that hostname only. The central's own session
// cookie, which holds the GitHub token, never reaches a hosted app.

const accessAuthorizePath = "/access/authorize"

var (
	errUnknownReturn = errors.New("return_to is not a protected environment of this instance")
	errBadReturn     = errors.New("return_to is not a valid URL")
)

// GET /api/access/verify
//
//	200  public environment, or signed in with the required permission
//	302  sign in first (401 with ?redirect=off or for non-navigation requests)
//	403  unknown hostname, or signed in without the required permission
func (s *Server) accessVerify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, hostport, ok := access.SplitHost(r.Header.Get("X-Forwarded-Host"))
	if !ok || len(r.Header.Values("X-Forwarded-Host")) != 1 {
		http.Error(w, "a single valid X-Forwarded-Host is required", http.StatusForbidden)
		return
	}
	targets, err := access.Resolve(r.Context(), s.q, host)
	if err != nil {
		log.Printf("access verify: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if len(targets) == 0 {
		http.Error(w, "unknown host", http.StatusForbidden)
		return
	}
	// Cloudflare Access is enforced at Cloudflare's edge, before the proxy.
	protected := vertoTargets(targets)
	if len(protected) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}
	st, ok := s.loadState(w, r)
	if !ok {
		return
	}
	if st.Gate != instance.GateLogin {
		http.Error(w, "Verto sign-in is not configured", http.StatusForbidden)
		return
	}

	proto := strings.ToLower(r.Header.Get("X-Forwarded-Proto"))
	// TLS ending before the proxy: the environment's own Middleware says so
	// (a client cannot add query parameters to that address).
	if r.URL.Query().Get(access.SchemeParam) == "https" {
		proto = "https"
	}
	uri := r.Header.Get("X-Forwarded-Uri")
	if path, _, _ := strings.Cut(uri, "?"); path == access.CallbackPath {
		s.accessCallback(w, r, st.Auth, host, proto, uri)
		return
	}

	githubID, signedIn := accessIdentity(r, st.Auth, host)
	if signedIn {
		subject, _, err := s.inst.Subject(r.Context(), githubID)
		switch {
		case err == nil && permitted(subject, protected):
			w.Header().Set(access.UserHeader, subject.Login)
			w.WriteHeader(http.StatusOK)
			return
		case err != nil && !isLoginRejection(err):
			log.Printf("access verify: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		http.Error(w, "your account has no access to this environment", http.StatusForbidden)
		return
	}

	loginURL := ""
	if returnTo, ok := access.ReturnURL(proto, hostport, uri); ok && st.PublicURL != "" {
		loginURL = st.PublicURL + "/login?return_to=" + url.QueryEscape(returnTo)
		w.Header().Set(access.LoginHeader, loginURL)
	}
	if loginURL == "" || r.URL.Query().Get("redirect") == "off" || !isNavigation(r) {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, loginURL, http.StatusFound)
}

// accessCallback finishes the handshake on the environment's hostname.
func (s *Server) accessCallback(w http.ResponseWriter, r *http.Request, a *auth.Service, host, proto, uri string) {
	u, err := url.Parse(uri)
	if err != nil {
		http.Error(w, "invalid sign-in ticket", http.StatusForbidden)
		return
	}
	now := time.Now()
	ticket, ok := a.ParseAccess(auth.PurposeAccessTicket, u.Query().Get("ticket"), host, now)
	if !ok {
		http.Error(w, "invalid or expired sign-in ticket; open the page again", http.StatusForbidden)
		return
	}
	// The ticket is signed by us, but re-check that it stays on this host.
	target, targetHost, ok := access.ParseReturnURL(ticket.ReturnTo)
	if !ok || targetHost != host {
		http.Error(w, "invalid sign-in ticket", http.StatusForbidden)
		return
	}
	// A leaked callback URL (history, proxy log) must not sign anyone in.
	first, err := s.q.RedeemAccessTicket(r.Context(), store.RedeemAccessTicketParams{
		ID: ticket.Nonce, ExpiresAt: pgtype.Timestamptz{Time: time.Unix(ticket.Exp, 0), Valid: true},
	})
	if err != nil {
		log.Printf("access callback: redeem ticket: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if first == 0 || ticket.Nonce == "" {
		http.Error(w, "this sign-in ticket was already used; open the page again", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: auth.AccessCookie,
		Value: a.SignAccess(auth.PurposeAccessCookie, auth.AccessClaims{
			GitHubID: ticket.GitHubID, Host: host, Exp: now.Add(auth.AccessCookieTTL).Unix(),
		}),
		Path:     "/",
		MaxAge:   int(auth.AccessCookieTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   proto == "https",
	})
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// GET /access/authorize?return_to= runs on the central's hostname: it checks
// the session's permission and sends the visitor back with a ticket.
func (s *Server) accessAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	st, ok := s.loginState(w, r)
	if !ok {
		return
	}
	raw := r.URL.Query().Get("return_to")
	target, protected, err := s.accessReturn(r.Context(), raw)
	if err != nil {
		writeAccessReturnError(w, err)
		return
	}
	u, ok := sessionUser(r, st.Auth)
	if !ok {
		http.Redirect(w, r, "/login?return_to="+url.QueryEscape(raw), http.StatusSeeOther)
		return
	}
	subject, _, err := s.inst.Subject(r.Context(), u.GitHubID)
	if err != nil && !isLoginRejection(err) {
		log.Printf("access authorize: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err != nil || !permitted(subject, protected) {
		http.Error(w, "Your Verto account ("+u.Login+") has no access to "+target.Host+". Ask an administrator for access.", http.StatusForbidden)
		return
	}
	host, _, _ := access.SplitHost(target.Host)
	ticket := st.Auth.SignAccess(auth.PurposeAccessTicket, auth.AccessClaims{
		GitHubID: u.GitHubID, Host: host, ReturnTo: target.String(), Exp: time.Now().Add(auth.AccessTicketTTL).Unix(),
		Nonce: rand.Text(),
	})
	callback := url.URL{Scheme: target.Scheme, Host: target.Host, Path: access.CallbackPath,
		RawQuery: url.Values{"ticket": {ticket}}.Encode()}
	http.Redirect(w, r, callback.String(), http.StatusSeeOther)
}

// accessReturn validates a return_to: only hostnames of registered
// environments in Verto Access mode are ever redirected to.
func (s *Server) accessReturn(ctx context.Context, raw string) (*url.URL, []access.Target, error) {
	target, host, ok := access.ParseReturnURL(raw)
	if !ok {
		return nil, nil, errBadReturn
	}
	targets, err := access.Resolve(ctx, s.q, host)
	if err != nil {
		return nil, nil, err
	}
	protected := vertoTargets(targets)
	if len(protected) == 0 {
		return nil, nil, errUnknownReturn
	}
	return target, protected, nil
}

func writeAccessReturnError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBadReturn) || errors.Is(err, errUnknownReturn) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	log.Printf("access return: %v", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func vertoTargets(targets []access.Target) []access.Target {
	var out []access.Target
	for _, t := range targets {
		if t.Provider == access.ProviderVerto {
			out = append(out, t)
		}
	}
	return out
}

func permitted(subject rbac.Subject, targets []access.Target) bool {
	for _, t := range targets {
		if !subject.Can(t.RequiredPermission, t.Resource) {
			return false
		}
	}
	return true
}

// accessIdentity reads the central's session (when the environment shares its
// hostname) or the environment's own access cookie.
func accessIdentity(r *http.Request, a *auth.Service, host string) (int64, bool) {
	if u, ok := sessionUser(r, a); ok {
		return u.GitHubID, true
	}
	if c, err := r.Cookie(auth.AccessCookie); err == nil {
		if claims, ok := a.ParseAccess(auth.PurposeAccessCookie, c.Value, host, time.Now()); ok {
			return claims.GitHubID, true
		}
	}
	return 0, false
}

// isNavigation reports whether redirecting to a login page makes sense: a
// fetch() or a form post would only break on it.
func isNavigation(r *http.Request) bool {
	if m := r.Header.Get("X-Forwarded-Method"); m != "" && m != http.MethodGet && m != http.MethodHead {
		return false
	}
	mode := r.Header.Get("Sec-Fetch-Mode")
	return mode == "" || mode == "navigate"
}
