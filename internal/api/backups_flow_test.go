package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zkingboos/verto/internal/backup"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

// TestBackupsFlow drives backups through the HTTP surface with GitHub login
// configured: who may use them, settings, "Backup now", download, both restores
// and the restore from onboarding.
func TestBackupsFlow(t *testing.T) {
	ctx := context.Background()
	q, connStr := governanceDB(t)
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	seedGovernance(t, q)
	// Every settings permission there is, short of being a super admin.
	dev, err := q.GetUserByGitHubID(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.CreateGrant(ctx, store.CreateGrantParams{UserID: dev.ID, Permission: "*", Scope: "global"}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	objects := map[string][]byte{}
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
		case http.MethodGet, http.MethodHead:
			w.Header().Set("Content-Length", strconv.Itoa(len(objects[r.URL.Path])))
			_, _ = w.Write(objects[r.URL.Path])
		}
	}))
	t.Cleanup(s3.Close)

	cfg := envAuthConfig(multiGitHub(t, map[string]int64{"root": 1}))
	cfg.PublicURL = "" // plain http cookies
	cfg.RecipeRoot = testRecipeRoot
	backups := backup.NewService(ctx, pool, backup.Options{MaxUploadBytes: 1 << 20})
	srv := NewServer(cfg, deploy.NewService(q), q, deploy.FileSource{Root: cfg.RecipeRoot}).WithBackups(backups)
	base := newTestServer(t, srv)
	root, anonymous := as(t, base, 1, "root"), newVisitor(t, base)

	form := func(path string, values url.Values) (int, string) {
		t.Helper()
		req := mustReq(t, http.MethodPost, base+path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		r := root.do(req)
		return r.status, r.body
	}
	upload := func(v *visitor, path string, data []byte, passphrase string, headers ...string) (int, string) {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("passphrase", passphrase)
		fw, _ := mw.CreateFormFile("backup", "backup.verto.tar.gz")
		_, _ = fw.Write(data)
		_ = mw.Close()
		req := mustReq(t, http.MethodPost, base+path, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Accept", "application/json")
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		r := v.do(req)
		return r.status, r.body
	}
	expect := func(what string, gotStatus, wantStatus int, body, wantBody string) {
		t.Helper()
		if gotStatus != wantStatus || !strings.Contains(body, wantBody) {
			t.Fatalf("%s: HTTP %d %s, want %d containing %q", what, gotStatus, truncate(body), wantStatus, wantBody)
		}
	}
	workspaceCount := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM workspaces").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Super admins only: full access on everything else is not enough.
	const someRun = "/settings/backups/runs/00000000-0000-0000-0000-000000000001"
	granted := as(t, base, 2, "dev")
	if r := granted.get("/settings/integrations"); r.status != http.StatusOK || strings.Contains(r.body, `"SuperAdmin":true`) {
		t.Fatalf("the granted user must reach the other settings without being a super admin: HTTP %d", r.status)
	}
	for _, route := range []string{
		"GET /settings/backups", "POST /settings/backups", "POST /settings/backups/run", "POST /settings/backups/restore",
		"GET " + someRun + "/download", "POST " + someRun + "/restore",
	} {
		method, path, _ := strings.Cut(route, " ")
		if r := granted.do(mustReq(t, method, base+path, nil)); r.status != http.StatusForbidden {
			t.Errorf("%s without super admin: HTTP %d, want 403", route, r.status)
		}
		if r := anonymous.do(mustReq(t, method, base+path, nil)); r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login") {
			t.Errorf("anonymous %s: HTTP %d %s", route, r.status, r.location)
		}
	}

	status, body := form("/settings/backups/run", nil)
	expect("backup without a target", status, http.StatusBadRequest, body, "not_configured")

	const secretKey, passphrase = "s3-secret-value", "backup passphrase value"
	settings := url.Values{
		"enabled": {"true"}, "interval_hours": {"6"}, "retention_count": {"3"},
		"endpoint": {s3.URL}, "region": {"us-east-1"}, "bucket": {"verto-backups"}, "prefix": {"central"},
		"access_key": {"access-key-value"}, "secret_key": {secretKey},
		"encryption_enabled": {"true"}, "passphrase": {passphrase},
	}
	status, body = form("/settings/backups", settings)
	expect("save settings", status, http.StatusOK, body, "saved")
	// Blank secrets keep the stored ones.
	for _, k := range []string{"access_key", "secret_key", "passphrase"} {
		settings.Set(k, "")
	}
	status, body = form("/settings/backups", settings)
	expect("save settings again", status, http.StatusOK, body, "saved")
	status, body = form("/settings/backups", url.Values{"interval_hours": {"0"}, "retention_count": {"3"}})
	expect("invalid interval", status, http.StatusBadRequest, body, "interval")

	status, body = form("/settings/backups/run", nil)
	expect("backup now", status, http.StatusOK, body, "run_id")
	backups.Wait()

	body = root.get("/settings/backups").body
	page := requirePage(t, body, "BackupsPage")
	for _, secret := range []string{secretKey, passphrase, "access-key-value"} {
		if strings.Contains(body, secret) {
			t.Errorf("page leaks %q", secret)
		}
	}
	runs := decodeProp[[]struct {
		ID        string `json:"id"`
		Status    string `json:"status"`
		SHA256    string `json:"sha256"`
		Available bool   `json:"available"`
	}](t, page, "runs")
	if len(runs) != 1 || runs[0].Status != "succeeded" || !runs[0].Available || len(runs[0].SHA256) != 64 {
		t.Fatalf("history = %+v", runs)
	}

	dl := root.get("/settings/backups/runs/" + runs[0].ID + "/download")
	if dl.status != http.StatusOK || !backup.IsEncrypted([]byte(dl.body)) || !strings.Contains(dl.header.Get("Content-Disposition"), ".verto.tar.gz.enc") {
		t.Fatalf("download: HTTP %d %v", dl.status, dl.header)
	}
	file := []byte(dl.body)

	// The schedule finds the same content and records a skip instead of a copy.
	if err := backups.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	body = root.get("/settings/backups").body
	history := propJSON(t, requirePage(t, body, "BackupsPage"), "runs")
	if !strings.Contains(history, `"status":"skipped"`) || !strings.Contains(history, `s ago","encrypted"`) {
		t.Errorf("history does not show the skipped run and the backup it matches: %s", history)
	}

	// Restore from S3 and by upload as the signed-in super admin.
	if _, err := pool.Exec(ctx, "DELETE FROM workspaces"); err != nil {
		t.Fatal(err)
	}
	status, body = form("/settings/backups/runs/"+runs[0].ID+"/restore", nil)
	expect("restore from S3", status, http.StatusOK, body, "restored")
	if workspaceCount() != 2 {
		t.Fatal("restore from S3 did not bring the workspaces back")
	}
	status, body = upload(root, "/settings/backups/restore", file, "not the passphrase")
	expect("wrong passphrase", status, http.StatusUnprocessableEntity, body, "wrong_passphrase")
	status, body = upload(root, "/settings/backups/restore", []byte("not a backup"), "")
	expect("not a backup", status, http.StatusUnprocessableEntity, body, "invalid_backup")
	status, body = upload(root, "/settings/backups/restore", make([]byte, 2<<20), "")
	expect("oversized upload", status, http.StatusRequestEntityTooLarge, body, "too_large")
	status, body = upload(root, "/settings/backups/restore", make([]byte, 1<<20+10), "")
	expect("barely oversized upload", status, http.StatusRequestEntityTooLarge, body, "too_large")
	status, _ = upload(root, "/settings/backups/restore", file, "", "Sec-Fetch-Site", "cross-site")
	if status != http.StatusForbidden {
		t.Errorf("cross-site restore: HTTP %d, want 403", status)
	}
	status, body = upload(root, "/settings/backups/restore", file, "")
	expect("restore by upload", status, http.StatusOK, body, "restored")

	actions := map[string]bool{}
	for _, row := range auditRows(t, q) {
		actions[row.Action+" by "+row.ActorName] = true
		for _, secret := range []string{secretKey, passphrase} {
			if strings.Contains(string(row.MetadataJson), secret) {
				t.Errorf("audit entry %s leaks %q", row.Action, secret)
			}
		}
	}
	for _, want := range []string{"backup.settings_update by root", "backup.run by root", "backup.download by root", "backup.restore by root", "backup.restore by dev"} {
		if !actions[want] {
			t.Errorf("the audit trail misses %q: %v", want, actions)
		}
	}

	// Onboarding: closed for everyone once an administrator exists.
	for who, v := range map[string]*visitor{"anonymous": anonymous, "super admin": root, "user": granted} {
		if status, _ = upload(v, "/onboarding/restore", file, passphrase); status != http.StatusForbidden {
			t.Errorf("onboarding restore on a claimed instance as %s: HTTP %d, want 403", who, status)
		}
	}

	// Unclaimed, but not empty: even the setup token does not allow overwriting.
	clear := func(tables ...string) {
		t.Helper()
		for _, table := range tables {
			if _, err := pool.Exec(ctx, "DELETE FROM "+table); err != nil {
				t.Fatal(err)
			}
		}
	}
	clear("users", "central_settings")
	operator := newVisitor(t, base).unlockSetup(q)
	status, body = upload(operator, "/onboarding/restore", file, passphrase)
	expect("onboarding restore over existing data", status, http.StatusForbidden, body, "initialized")
	option := func() string {
		return propJSON(t, requirePage(t, operator.get("/onboarding").body, "OnboardingPage"), "restore")
	}
	if o := option(); !strings.Contains(o, `"available":false`) || !strings.Contains(o, `"hasData":true`) {
		t.Errorf("onboarding offers a restore over existing data: %s", o)
	}

	// Empty: the setup token is what opens the restore.
	clear("workspaces")
	if o := option(); !strings.Contains(o, `"available":true`) || !strings.Contains(o, `"maxUploadBytes":1048576`) {
		t.Errorf("onboarding restore option = %s", o)
	}
	if status, _ = upload(anonymous, "/onboarding/restore", file, passphrase); status != http.StatusForbidden || workspaceCount() != 0 {
		t.Errorf("onboarding restore without the setup token: HTTP %d, want 403", status)
	}
	status, body = upload(operator, "/onboarding/restore", make([]byte, 2<<20), "")
	expect("onboarding restore, oversized", status, http.StatusRequestEntityTooLarge, body, "too_large")
	status, body = upload(operator, "/onboarding/restore", file, "")
	expect("onboarding restore, no passphrase", status, http.StatusUnprocessableEntity, body, "passphrase_required")
	status, _ = upload(operator, "/onboarding/restore", file, passphrase, "Sec-Fetch-Site", "cross-site")
	if status != http.StatusForbidden || workspaceCount() != 0 {
		t.Errorf("cross-site onboarding restore: HTTP %d", status)
	}
	status, body = upload(operator, "/onboarding/restore", file, passphrase)
	expect("onboarding restore", status, http.StatusOK, body, "restored")
	var answer map[string]any
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer["redirect"] != "/" {
		t.Errorf("onboarding restore answer = %s", body)
	}
	if workspaceCount() != 2 {
		t.Fatal("the onboarding restore did not load the workspaces")
	}
	// The restored administrator claims the instance: the wizard is closed and
	// the setup token is gone.
	if status, _ = upload(operator, "/onboarding/restore", file, passphrase); status != http.StatusForbidden {
		t.Errorf("second onboarding restore: HTTP %d, want 403", status)
	}
	if token, err := q.GetSetting(ctx, "setup_token"); err == nil {
		t.Errorf("setup token %q outlived the restore", token)
	}
	if r := newVisitor(t, base).login("root", "/settings/backups"); r.location != "/settings/backups" {
		t.Errorf("login of the restored administrator = %d %q", r.status, r.location)
	}
}

// Without sign-in everyone is the local operator, a super admin: backups must
// stay closed, both in open mode and on an instance from before the wizard.
func TestBackupsNeedSignIn(t *testing.T) {
	ctx := context.Background()
	const s3Secret = "s3-secret-value"
	for name, tc := range map[string]struct {
		mode     string
		canSetUp bool
	}{
		"open mode":       {config.AuthModeOpen, false},
		"never set up":    {config.AuthModeAuto, true},
		"embedded server": {config.AuthModeUnset, false},
	} {
		t.Run(name, func(t *testing.T) {
			q, connStr := governanceDB(t)
			pool, err := pgxpool.New(ctx, connStr)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			if _, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{Name: "legacy", Cluster: "c", BaseDomain: "*.apps.example.com"}); err != nil {
				t.Fatal(err)
			}
			backups := backup.NewService(ctx, pool, backup.Options{})
			if err := backups.SaveConfig(ctx, store.BackupConfig{
				IntervalHours: 24, RetentionCount: 7, S3Endpoint: "https://backups.acme.example.com",
				S3Bucket: "verto-backups", S3AccessKey: "AK", S3SecretKey: s3Secret,
			}); err != nil {
				t.Fatal(err)
			}
			srv := NewServer(config.Config{AuthMode: tc.mode, RecipeRoot: testRecipeRoot}, nil, q, nil).WithBackups(backups)
			v := newVisitor(t, newTestServer(t, srv))
			if r := v.get("/settings/services"); r.status != http.StatusOK {
				t.Fatalf("the instance is not open: HTTP %d", r.status)
			}

			const someRun = "/settings/backups/runs/00000000-0000-0000-0000-000000000001"
			for _, route := range []string{
				"POST /settings/backups", "POST /settings/backups/run", "POST /settings/backups/restore",
				"GET " + someRun + "/download", "POST " + someRun + "/restore",
			} {
				method, path, _ := strings.Cut(route, " ")
				req := mustReq(t, method, v.base+path, nil)
				req.Header.Set("Accept", "application/json")
				if r := v.do(req); r.status != http.StatusForbidden || !strings.Contains(r.body, "sign_in_required") {
					t.Errorf("%s without sign-in: HTTP %d %s", route, r.status, truncate(r.body))
				}
			}
			r := v.get("/settings/backups")
			page := requirePage(t, r.body, "BackupsPage")
			if page.Props["signInRequired"] != true || page.Props["canSetUpSignIn"] != tc.canSetUp {
				t.Errorf("page does not explain the missing sign-in: %v", page.Props)
			}
			if page.Props["config"] != nil || page.Props["runs"] != nil || strings.Contains(r.body, "backups.acme.example.com") {
				t.Error("page reveals the backup settings without sign-in")
			}
		})
	}
}
