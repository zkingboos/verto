package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testService(t *testing.T, apiURL, oauthURL string, orgs []string) *Service {
	t.Helper()
	return NewService(Config{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		OAuthURL:     oauthURL,
		APIURL:       apiURL,
		Secret:       "hmac-secret",
		AllowedOrgs:  orgs,
	})
}

func TestEnabled(t *testing.T) {
	full := NewService(Config{ClientID: "a", ClientSecret: "b", Secret: "c"})
	if !full.Enabled() {
		t.Error("full config should be enabled")
	}
	for _, cfg := range []Config{
		{},
		{ClientID: "a", ClientSecret: "b"},
		{ClientID: "a", Secret: "c"},
		{ClientSecret: "b", Secret: "c"},
	} {
		if NewService(cfg).Enabled() {
			t.Errorf("config %+v should be disabled", cfg)
		}
	}
	if (*Service)(nil).Enabled() {
		t.Error("nil service should be disabled")
	}
}

func TestAuthorizeURL(t *testing.T) {
	s := testService(t, "https://api.example.com", "https://gh.example.com/", nil)
	u, err := url.Parse(s.AuthorizeURL("https://verto.example.com/oauth/callback", "st4te"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "gh.example.com" || u.Path != "/login/oauth/authorize" {
		t.Errorf("authorize url = %s", u)
	}
	q := u.Query()
	if q.Get("client_id") != "client-id" || q.Get("redirect_uri") != "https://verto.example.com/oauth/callback" ||
		q.Get("state") != "st4te" {
		t.Errorf("authorize query = %v", q)
	}
	if !strings.Contains(q.Get("scope"), "read:org") {
		t.Errorf("scope = %q", q.Get("scope"))
	}
}

func TestExchangeAndFetch(t *testing.T) {
	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			if r.Method != http.MethodPost {
				t.Errorf("token method = %s", r.Method)
			}
			_ = r.ParseForm()
			gotForm = r.PostForm
			if gotForm.Get("code") == "bad" {
				_, _ = w.Write([]byte(`{"error":"bad_verification_code","error_description":"The code passed is incorrect"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"gho_token","token_type":"bearer","scope":"read:user,read:org"}`))
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gho_token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"id":123,"login":"alice"}`))
		case "/user/orgs":
			if r.URL.Query().Get("per_page") != "100" {
				t.Errorf("orgs per_page = %q", r.URL.Query().Get("per_page"))
			}
			_, _ = w.Write([]byte(`[{"login":"acme"},{"login":"partner"}]`))
		case "/user/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`oops`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	svc := testService(t, srv.URL, srv.URL, []string{"acme"})

	tok, err := svc.Exchange(ctx, "good", "https://verto.example.com/oauth/callback")
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if tok != "gho_token" {
		t.Errorf("token = %q", tok)
	}
	if gotForm.Get("client_id") != "client-id" || gotForm.Get("client_secret") != "client-secret" ||
		gotForm.Get("redirect_uri") != "https://verto.example.com/oauth/callback" {
		t.Errorf("exchange form = %v", gotForm)
	}
	if _, err := svc.Exchange(ctx, "bad", "https://verto.example.com/oauth/callback"); err == nil || !strings.Contains(err.Error(), "bad_verification_code") {
		t.Errorf("bad code err = %v", err)
	}

	u, err := svc.FetchUser(ctx, "gho_token")
	if err != nil {
		t.Fatalf("FetchUser: %v", err)
	}
	if u.GitHubID != 123 || u.Login != "alice" {
		t.Errorf("user = %+v", u)
	}
	orgs, err := svc.UserOrgs(ctx, "gho_token")
	if err != nil {
		t.Fatalf("UserOrgs: %v", err)
	}
	if len(orgs) != 2 || orgs[0] != "acme" || orgs[1] != "partner" {
		t.Errorf("orgs = %v", orgs)
	}
	if _, err := svc.FetchUser(ctx, "wrong-token"); err == nil {
		t.Error("wrong token accepted")
	}

	// disabled service cannot exchange
	disabled := NewService(Config{})
	if _, err := disabled.Exchange(ctx, "good", ""); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("disabled exchange err = %v", err)
	}
}

func TestAllowed(t *testing.T) {
	open := testService(t, "", "", nil)
	if !open.Allowed("anyone", nil) {
		t.Error("no allowed orgs should allow any user")
	}
	restricted := testService(t, "", "", []string{"Acme", "partner"})
	if !restricted.Allowed("alice", []string{"other", "acme"}) {
		t.Error("org member should be allowed (case-insensitive)")
	}
	if restricted.Allowed("mallory", []string{"evil"}) {
		t.Error("user outside allowed orgs should be rejected")
	}
	if restricted.Allowed("mallory", nil) {
		t.Error("user with no orgs should be rejected")
	}
}

func TestSessionCookies(t *testing.T) {
	svc := testService(t, "", "", nil)
	now := time.Unix(1700000000, 0)
	val := svc.SignSession(User{GitHubID: 42, Login: "alice"}, now)
	u, ok := svc.ParseSession(val, now.Add(time.Hour))
	if !ok || u.GitHubID != 42 || u.Login != "alice" {
		t.Errorf("ParseSession = %+v %v", u, ok)
	}
	// expired
	if _, ok := svc.ParseSession(val, now.Add(SessionTTL+time.Second)); ok {
		t.Error("expired session accepted")
	}
	// tampered payload or signature
	parts := strings.Split(val, ".")
	if _, ok := svc.ParseSession(parts[0]+"x."+parts[1], now); ok {
		t.Error("tampered payload accepted")
	}
	if _, ok := svc.ParseSession(parts[0]+".AAAA", now); ok {
		t.Error("tampered signature accepted")
	}
	if _, ok := svc.ParseSession("garbage", now); ok {
		t.Error("garbage session accepted")
	}
	// signed by another secret
	other := NewService(Config{ClientID: "client-id", ClientSecret: "client-secret", Secret: "other-secret"})
	if _, ok := other.ParseSession(val, now); ok {
		t.Error("session from another secret accepted")
	}
	if _, ok := svc.ParseSession("", now); ok {
		t.Error("empty session accepted")
	}
}

func TestStateCookie(t *testing.T) {
	svc := testService(t, "", "", nil)
	now := time.Unix(1700000000, 0)
	nonce, err := RandomNonce()
	if err != nil || len(nonce) < 16 {
		t.Fatalf("RandomNonce = %q, %v", nonce, err)
	}
	val := svc.SignState(nonce, "/workspaces/acme", now)
	st, ok := svc.ParseState(val, now.Add(time.Minute))
	if !ok || st.Nonce != nonce || st.Redirect != "/workspaces/acme" {
		t.Errorf("ParseState = %+v %v", st, ok)
	}
	if _, ok := svc.ParseState(val, now.Add(StateTTL+time.Second)); ok {
		t.Error("expired state accepted")
	}
	if _, ok := svc.ParseState(val+"x", now); ok {
		t.Error("tampered state accepted")
	}
}

func TestRequestAuthContext(t *testing.T) {
	ctx := context.Background()
	if ra := RequestAuthFromContext(ctx); ra.Enabled || ra.Authenticated {
		t.Errorf("empty context auth = %+v", ra)
	}
	want := RequestAuth{Enabled: true, Authenticated: true, User: User{GitHubID: 1, Login: "alice"}}
	ctx = WithRequestAuth(ctx, want)
	got := RequestAuthFromContext(ctx)
	if got != want {
		t.Errorf("context auth = %+v, want %+v", got, want)
	}
	// the context value must survive JSON-ish usage without mutating others
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), "alice") {
		t.Errorf("marshal = %s", b)
	}
}

func TestListOrgs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/orgs" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer gho_tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[
			{"login":"acme-corp","name":"Acme Corp","avatar_url":"https://avatars.githubusercontent.com/u/100?v=4","description":"Example org"},
			{"login":"beta-labs","avatar_url":"https://avatars.githubusercontent.com/u/200?v=4"}
		]`))
	}))
	defer srv.Close()

	svc := testService(t, srv.URL, srv.URL, nil)
	orgs, err := svc.ListOrgs(context.Background(), "gho_tok")
	if err != nil {
		t.Fatalf("ListOrgs: %v", err)
	}
	if len(orgs) != 2 {
		t.Fatalf("len(orgs) = %d, want 2", len(orgs))
	}
	if orgs[0].Login != "acme-corp" || orgs[0].Name != "Acme Corp" ||
		orgs[0].AvatarURL != "https://avatars.githubusercontent.com/u/100?v=4" ||
		orgs[0].Description != "Example org" {
		t.Errorf("orgs[0] = %+v", orgs[0])
	}
	if orgs[1].Login != "beta-labs" || orgs[1].Name != "beta-labs" {
		t.Errorf("orgs[1] = %+v (expected Name fallback to Login)", orgs[1])
	}
}
