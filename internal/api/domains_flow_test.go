package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestDomainsFlowEndToEnd boots Postgres (testcontainers) and walks the
// per-environment domains UI + deploy job: the recipe's Service gets an
// Ingress with the automatic hostname; the add-domain form/preview/confirm
// flow adds a custom host/path that appears in the next deploy's Ingress;
// invalid hosts and duplicates are rejected; removing the domain goes through
// a confirmation page and drops it from later Ingresses.
func TestDomainsFlowEndToEnd(t *testing.T) {
	ctx := context.Background()

	pg, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("verto"),
		postgres.WithUsername("verto"),
		postgres.WithPassword("verto"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	connStr, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}
	if err := Migrate(ctx, connStr); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := store.New(pool)

	recipeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy.yaml"),
		[]byte("app: backend\nimage: registry.example.com/acme/backend\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeRoot, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeRoot, "deploy", "app.yaml"),
		[]byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: api\nspec:\n  ports:\n  - port: 80\n    targetPort: 8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-domains", Cluster: "domains-cluster", BaseDomain: "*.domains.example.com",
	})
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID, Name: "backend", Repo: "example/backend",
		RecipePath: "deploy.yaml", Image: "registry.example.com/acme/backend",
	})
	if err != nil {
		t.Fatalf("seed app: %v", err)
	}
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-domains-staging", Mode: "auto",
	}); err != nil {
		t.Fatalf("seed environment: %v", err)
	}
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deploy.HashToken("vt_domains_test"),
	}); err != nil {
		t.Fatalf("seed deploy token: %v", err)
	}
	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "domains-cluster", AgentTokenHash: deploy.HashToken("vt_domains_agent"), Version: &version,
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	cfg := config.Config{
		Addr:        ":0",
		DatabaseURL: connStr,
		Cluster:     "domains-cluster",
		DryRun:      true,
		RecipeRoot:  recipeRoot,
		PollHold:    2 * time.Second,
	}
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := NewServer(cfg, svc, q, recipes)
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	envPath := "/workspaces/acme-domains/apps/backend/environments/staging"
	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	postForm := func(path string, form url.Values) *http.Response {
		t.Helper()
		req := mustReq(t, http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}
	get := func(path string) *http.Response {
		t.Helper()
		resp, err := noRedirect.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return resp
	}
	deployAndPoll := func(sha string) deploy.Job {
		t.Helper()
		req := mustReq(t, http.MethodPost, ts.URL+"/api/deploy",
			strings.NewReader(`{"env":"staging","sha":"`+sha+`","image":"registry.example.com/acme/backend","actor":"test"}`))
		req.Header.Set("Authorization", "Bearer vt_domains_test")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST deploy: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST deploy: status %d", resp.StatusCode)
		}
		req = mustReq(t, http.MethodPost, ts.URL+"/api/agent/poll",
			strings.NewReader(`{"cluster":"domains-cluster"}`))
		req.Header.Set("Authorization", "Bearer vt_domains_agent")
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("agent poll: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("agent poll: status %d", resp.StatusCode)
		}
		var job deploy.Job
		if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
			t.Fatalf("decode job: %v", err)
		}
		return job
	}
	ingressOf := func(job deploy.Job) string {
		for _, m := range job.Manifests {
			if m.Name == "verto-ingress.yaml" {
				return m.Content
			}
		}
		return ""
	}

	// 1. the environment page shows the automatic hostname.
	page := readAll(t, get(envPath))
	envPage := requirePage(t, page, "EnvironmentPage")
	if !strings.Contains(propJSON(t, envPage, "access"), "backend-staging-domains-cluster.domains.example.com") {
		t.Error("environment page missing automatic hostname")
	}

	// 2. first deploy: Ingress with only the automatic hostname routing to api:80.
	ing := ingressOf(deployAndPoll("domsha001"))
	if ing == "" {
		t.Fatal("deploy job has no verto-ingress.yaml")
	}
	for _, want := range []string{
		"kind: Ingress", "name: verto-backend-staging", "namespace: acme-domains-staging",
		"- host: backend-staging-domains-cluster.domains.example.com", "- path: /",
		"name: api", "number: 80", "pathType: Prefix",
	} {
		if !strings.Contains(ing, want) {
			t.Errorf("auto ingress missing %q:\n%s", want, ing)
		}
	}
	if strings.Contains(ing, "custom.example.com") {
		t.Errorf("auto ingress unexpectedly has custom host:\n%s", ing)
	}

	// 3. invalid host / duplicate of automatic hostname are rejected.
	for _, tc := range []struct {
		host, path, want string
	}{
		{"https://bad.example.com", "/", "DNS name"},
		{"*.wild.example.com", "/", "DNS name"},
		{"bad host", "/", "DNS name"},
		{"ok.example.com", "noslash", "path must start"},
		{"backend-staging-domains-cluster.domains.example.com", "/", "already the automatic"},
	} {
		resp := postForm(envPath+"/domains/preview", url.Values{"host": {tc.host}, "path": {tc.path}})
		body := readAll(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, tc.want) {
			t.Errorf("preview host=%q path=%q: status %d body %q, want 400 %q", tc.host, tc.path, resp.StatusCode, body, tc.want)
		}
	}

	// 4. domain form -> preview -> confirm.
	resp := get(envPath + "/domains/new")
	formBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("domain form: status %d body:\n%s", resp.StatusCode, formBody)
	} else {
		formPage := requirePage(t, formBody, "DomainForm")
		if formPage.Props["autoHost"] != "backend-staging-domains-cluster.domains.example.com" ||
			formPage.Props["wsName"] != "acme-domains" || formPage.Props["appName"] != "backend" ||
			formPage.Props["envName"] != "staging" {
			t.Errorf("domain form props = %+v", formPage.Props)
		}
	}
	resp = postForm(envPath+"/domains/preview", url.Values{"host": {"App.Example.com."}, "path": {"/api"}})
	confirmBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("domain preview: status %d body:\n%s", resp.StatusCode, confirmBody)
	} else {
		confirmPage := requirePage(t, confirmBody, "ConfirmDomain")
		if confirmPage.Props["host"] != "app.example.com" || confirmPage.Props["path"] != "/api" ||
			confirmPage.Props["autoHost"] != "backend-staging-domains-cluster.domains.example.com" {
			t.Errorf("domain preview props = %+v", confirmPage.Props)
		}
	}
	resp = postForm(envPath+"/domains", url.Values{"host": {"app.example.com"}, "path": {"/api"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create domain: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()

	// duplicate is rejected.
	resp = postForm(envPath+"/domains", url.Values{"host": {"app.example.com"}, "path": {"/api"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("duplicate domain: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// 5. page lists the custom domain; next deploy's Ingress has both hosts.
	page = readAll(t, get(envPath))
	envPage = requirePage(t, page, "EnvironmentPage")
	domains := decodeProp[[]struct {
		ID   string
		Host string
		Path string
	}](t, envPage, "domains")
	if len(domains) != 1 || domains[0].Host != "app.example.com" || domains[0].Path != "/api" {
		t.Errorf("environment domains prop = %+v", domains)
	}
	ing = ingressOf(deployAndPoll("domsha002"))
	for _, want := range []string{
		"- host: backend-staging-domains-cluster.domains.example.com",
		"- host: app.example.com",
		"- path: /api",
	} {
		if !strings.Contains(ing, want) {
			t.Errorf("ingress with custom domain missing %q:\n%s", want, ing)
		}
	}

	// 6. remove goes through a confirmation page and the next Ingress drops it.
	domainID := ""
	if len(domains) == 1 {
		domainID = domains[0].ID
	}
	if domainID == "" {
		t.Fatalf("could not find domain id in props: %+v", domains)
	}
	resp = get(envPath + "/domains/" + domainID + "/delete")
	confirmDel := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("delete confirm page: status %d body:\n%s", resp.StatusCode, confirmDel)
	} else {
		confirmDelPage := requirePage(t, confirmDel, "ConfirmDeleteDomain")
		if confirmDelPage.Props["host"] != "app.example.com" || confirmDelPage.Props["path"] != "/api" ||
			confirmDelPage.Props["id"] != domainID {
			t.Errorf("delete confirm props = %+v", confirmDelPage.Props)
		}
	}
	resp = postForm(envPath+"/domains/"+domainID+"/delete", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete domain: status %d body %s", resp.StatusCode, readAll(t, resp))
	}
	resp.Body.Close()
	page = readAll(t, get(envPath))
	envPage = requirePage(t, page, "EnvironmentPage")
	if got := decodeProp[[]struct {
		ID string
	}](t, envPage, "domains"); len(got) != 0 {
		t.Errorf("custom domain still shown after removal: %+v", got)
	}
	ing = ingressOf(deployAndPoll("domsha003"))
	if strings.Contains(ing, "app.example.com") {
		t.Errorf("removed domain still in ingress:\n%s", ing)
	}
	if !strings.Contains(ing, "backend-staging-domains-cluster.domains.example.com") {
		t.Errorf("automatic host missing after removal:\n%s", ing)
	}
	// deleting an unknown id is a 400.
	resp = get(envPath + "/domains/not-a-uuid/delete")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad domain id: status %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}
