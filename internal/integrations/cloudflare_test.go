package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestParseAllowList(t *testing.T) {
	rules, canonical, err := ParseAllowList(" Alice@Example.com , @example.org; *@partner.example.com\nbob@example.com\nbob@example.com")
	if err != nil {
		t.Fatalf("ParseAllowList: %v", err)
	}
	if canonical != "alice@example.com, @example.org, @partner.example.com, bob@example.com" {
		t.Errorf("canonical = %q", canonical)
	}
	if len(rules) != 4 {
		t.Fatalf("rules = %d, want 4", len(rules))
	}
	if rules[0].Email != "alice@example.com" || rules[1].Domain != "example.org" ||
		rules[2].Domain != "partner.example.com" || rules[3].Email != "bob@example.com" {
		t.Errorf("rules = %+v", rules)
	}
	if _, _, err := ParseAllowList("not-an-email"); err == nil {
		t.Error("invalid email accepted")
	}
	if _, _, err := ParseAllowList("@not a domain"); err == nil {
		t.Error("invalid domain accepted")
	}
	if rules, canonical, err := ParseAllowList(" , \n "); err != nil || len(rules) != 0 || canonical != "" {
		t.Errorf("empty list = %v %q %v", rules, canonical, err)
	}
}

// fakeCloudflare is an in-memory Cloudflare Access API v4 fake.
type fakeCloudflare struct {
	mu       sync.Mutex
	apps     map[string]map[string]any
	policies map[string]map[string]any
	nextID   int
	appBody  map[string]any
	polBody  map[string]any
	created  int
	updated  int
	deleted  int
	putApp   bool
	putPol   bool
}

func newFakeCloudflare() *fakeCloudflare {
	return &fakeCloudflare{
		apps:     map[string]map[string]any{},
		policies: map[string]map[string]any{},
	}
}

func (f *fakeCloudflare) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"auth"}]}`))
			return
		}
		write := func(result any) {
			b, _ := json.Marshal(map[string]any{"success": true, "errors": []any{}, "result": result})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
		}
		notFound := func() {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1,"message":"not found"}]}`))
		}
		const prefix = "/accounts/acct-1/access"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			notFound()
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, prefix)
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch {
		case rest == "/apps" && r.Method == http.MethodPost:
			f.nextID++
			id := "app-" + string(rune('0'+f.nextID))
			f.created++
			f.appBody = body
			app := map[string]any{"id": id, "aud": "aud-" + id, "name": body["name"], "domain": body["domain"]}
			f.apps[id] = app
			write(app)
		case strings.HasPrefix(rest, "/apps/") && strings.Contains(rest, "/policies"):
			appID := strings.Split(strings.TrimPrefix(rest, "/apps/"), "/")[0]
			polPath := strings.Split(strings.TrimPrefix(rest, "/apps/"+appID+"/policies"), "/")
			if _, ok := f.apps[appID]; !ok {
				notFound()
				return
			}
			f.polBody = body
			switch {
			case len(polPath) == 1 && polPath[0] == "" && r.Method == http.MethodPost:
				f.nextID++
				pid := "pol-" + string(rune('0'+f.nextID))
				f.created++
				pol := map[string]any{"id": pid, "name": body["name"], "decision": body["decision"]}
				f.policies[pid] = pol
				write(pol)
			case len(polPath) == 1 && polPath[0] == "" && r.Method == http.MethodGet:
				write([]any{})
			case len(polPath) == 2 && r.Method == http.MethodPut:
				pid := polPath[1]
				if _, ok := f.policies[pid]; !ok {
					notFound()
					return
				}
				f.updated++
				write(map[string]any{"id": pid, "name": body["name"], "decision": body["decision"]})
			default:
				notFound()
			}
		case strings.HasPrefix(rest, "/apps/"):
			appID := strings.TrimPrefix(rest, "/apps/")
			switch r.Method {
			case http.MethodPut:
				if _, ok := f.apps[appID]; !ok {
					notFound()
					return
				}
				f.updated++
				f.appBody = body
				write(map[string]any{"id": appID, "aud": "aud-" + appID})
			case http.MethodDelete:
				if _, ok := f.apps[appID]; !ok {
					notFound()
					return
				}
				delete(f.apps, appID)
				f.deleted++
				write(map[string]any{"id": appID})
			default:
				notFound()
			}
		default:
			notFound()
		}
	})
}

func TestCloudflareApplyAccess(t *testing.T) {
	fake := newFakeCloudflare()
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	cf := NewCloudflare("acct-1", "cf-token", srv.URL, "idp-gh", "idp-google")
	rules, _, err := ParseAllowList("alice@example.com, @example.org")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// create OTP app + policy
	res, err := cf.ApplyAccess(ctx, AccessSpec{
		Name: "backend staging", Domain: "backend-staging.example.com",
		Provider: "otp", Rules: rules,
	})
	if err != nil {
		t.Fatalf("ApplyAccess otp create: %v", err)
	}
	if res.AppID == "" || res.PolicyID == "" || res.AUD == "" {
		t.Fatalf("empty result: %+v", res)
	}
	if fake.created != 2 {
		t.Errorf("created requests = %d, want 2 (app + policy)", fake.created)
	}
	includes, _ := fake.polBody["include"].([]any)
	if len(includes) != 2 {
		t.Fatalf("policy include = %v", fake.polBody["include"])
	}
	first, _ := includes[0].(map[string]any)
	if first["email"] == nil {
		t.Errorf("first include = %v, want email rule", first)
	}
	second, _ := includes[1].(map[string]any)
	if dm, ok := second["email_domain"].(map[string]any); !ok || dm["domain"] != "example.org" {
		t.Errorf("second include = %v, want email_domain rule", second)
	}
	if _, hasIDP := fake.appBody["allowed_idps"]; hasIDP {
		t.Errorf("otp app should not pin allowed_idps: %v", fake.appBody)
	}

	// update existing app + policy in place
	res2, err := cf.ApplyAccess(ctx, AccessSpec{
		Name: "backend staging", Domain: "backend-staging.example.com",
		Provider: "github", Rules: rules,
		ExistingAppID: res.AppID, ExistingPolicyID: res.PolicyID,
	})
	if err != nil {
		t.Fatalf("ApplyAccess github update: %v", err)
	}
	if res2.AppID != res.AppID || res2.PolicyID != res.PolicyID {
		t.Errorf("ids changed on update: %+v -> %+v", res, res2)
	}
	if fake.updated != 2 || fake.created != 2 {
		t.Errorf("updated=%d created=%d, want 2/2", fake.updated, fake.created)
	}
	idps, _ := fake.appBody["allowed_idps"].([]any)
	if len(idps) != 1 || idps[0] != "idp-gh" {
		t.Errorf("allowed_idps = %v, want [idp-gh]", fake.appBody["allowed_idps"])
	}
	if fake.appBody["auto_redirect_to_identity"] != true {
		t.Errorf("auto_redirect_to_identity not set: %v", fake.appBody)
	}

	// google provider pins google idp
	if _, err := cf.ApplyAccess(ctx, AccessSpec{
		Name: "backend staging", Domain: "backend-staging.example.com",
		Provider: "google", Rules: rules,
		ExistingAppID: res.AppID, ExistingPolicyID: res.PolicyID,
	}); err != nil {
		t.Fatalf("ApplyAccess google update: %v", err)
	}
	idps, _ = fake.appBody["allowed_idps"].([]any)
	if len(idps) != 1 || idps[0] != "idp-google" {
		t.Errorf("google allowed_idps = %v", fake.appBody["allowed_idps"])
	}

	// public deletes the existing app
	if _, err := cf.ApplyAccess(ctx, AccessSpec{
		Provider: "public", ExistingAppID: res.AppID,
	}); err != nil {
		t.Fatalf("ApplyAccess public: %v", err)
	}
	if fake.deleted != 1 || len(fake.apps) != 0 {
		t.Errorf("public did not delete app: deleted=%d apps=%d", fake.deleted, len(fake.apps))
	}
	// deleting a missing app is tolerated
	if _, err := cf.ApplyAccess(ctx, AccessSpec{Provider: "public", ExistingAppID: "gone"}); err != nil {
		t.Errorf("public delete missing app: %v", err)
	}

	// provider-specific configuration errors
	cfNoIDP := NewCloudflare("acct-1", "cf-token", srv.URL, "", "")
	if _, err := cfNoIDP.ApplyAccess(ctx, AccessSpec{
		Name: "n", Domain: "n.example.com", Provider: "github", Rules: rules,
	}); !errors.Is(err, ErrGitHubIDPNotConfigured) {
		t.Errorf("github without idp err = %v", err)
	}
	if _, err := cfNoIDP.ApplyAccess(ctx, AccessSpec{
		Name: "n", Domain: "n.example.com", Provider: "google", Rules: rules,
	}); !errors.Is(err, ErrGoogleIDPNotConfigured) {
		t.Errorf("google without idp err = %v", err)
	}
	if _, err := cfNoIDP.ApplyAccess(ctx, AccessSpec{
		Name: "n", Domain: "n.example.com", Provider: "otp",
	}); !errors.Is(err, ErrNoAllowedEmails) {
		t.Errorf("no emails err = %v", err)
	}
	if _, err := cfNoIDP.ApplyAccess(ctx, AccessSpec{
		Provider: "saml",
	}); !errors.Is(err, ErrInvalidProvider) {
		t.Errorf("invalid provider err = %v", err)
	}
}

func TestCloudflareUpdateRecreatesDeletedApp(t *testing.T) {
	fake := newFakeCloudflare()
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	cf := NewCloudflare("acct-1", "cf-token", srv.URL, "", "")
	rules, _, _ := ParseAllowList("alice@example.com")
	ctx := context.Background()

	// existing app/policy ids that no longer exist -> 404 -> recreate.
	res, err := cf.ApplyAccess(ctx, AccessSpec{
		Name: "app", Domain: "app.example.com", Provider: "otp", Rules: rules,
		ExistingAppID: "stale-app", ExistingPolicyID: "stale-pol",
	})
	if err != nil {
		t.Fatalf("ApplyAccess recreate: %v", err)
	}
	if res.AppID == "" || res.PolicyID == "" {
		t.Fatalf("recreate returned empty ids: %+v", res)
	}
	if res.AppID == "stale-app" || res.PolicyID == "stale-pol" {
		t.Errorf("reused stale ids: %+v", res)
	}
	if fake.created != 2 {
		t.Errorf("created = %d, want 2", fake.created)
	}
}

func TestCloudflareNotConfigured(t *testing.T) {
	cf := NewCloudflare("", "", "", "", "")
	if cf.Enabled() {
		t.Error("empty cloudflare should be disabled")
	}
	if _, err := cf.ApplyAccess(context.Background(), AccessSpec{Provider: "otp"}); !errors.Is(err, ErrCloudflareNotConfigured) {
		t.Errorf("err = %v, want ErrCloudflareNotConfigured", err)
	}
}

func TestCloudflareAPIErrorSurfaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"permission denied"}]}`))
	}))
	defer srv.Close()
	cf := NewCloudflare("acct-1", "cf-token", srv.URL, "", "")
	rules, _, _ := ParseAllowList("alice@example.com")
	_, err := cf.ApplyAccess(context.Background(), AccessSpec{
		Name: "app", Domain: "app.example.com", Provider: "otp", Rules: rules,
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("err = %v, want permission denied", err)
	}
}
