package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/backup"
	"github.com/zkingboos/verto/internal/browser"
	"github.com/zkingboos/verto/internal/provision"
	"github.com/zkingboos/verto/internal/store"
)

// TestS3ProvisioningAgainstRealGarage boots a real Garage node (testcontainers,
// single-node layout), provisions an environment's bucket and scoped key
// through the central's provisioner, and checks the real Garage state: bucket
// exists, key has read/write (not owner) on that bucket only, re-provisioning
// is idempotent, and a key deleted behind Verto's back is recreated and the
// stored credential updated.
func TestS3ProvisioningAgainstRealGarage(t *testing.T) {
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

	const adminToken = "verto-test-admin"
	garageCfg := `metadata_dir = "/tmp/garage/meta"
data_dir = "/tmp/garage/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

[s3_api]
s3_region = "garage"
api_bind_addr = "[::]:3900"
root_domain = ".s3.garage"

[s3_web]
bind_addr = "[::]:3902"
root_domain = ".web.garage"

[admin]
api_bind_addr = "[::]:3903"
admin_token = "` + adminToken + `"
`
	garageC, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "dxflrs/garage:v2.6.0",
			ExposedPorts: []string{"3900/tcp", "3903/tcp"},
			Entrypoint:   []string{"/garage"},
			Cmd:          []string{"server", "--single-node"},
			Files: []testcontainers.ContainerFile{{
				Reader:            strings.NewReader(garageCfg),
				ContainerFilePath: "/etc/garage.toml",
				FileMode:          0o644,
			}},
			WaitingFor: wait.ForHTTP("/health").
				WithPort("3903/tcp").
				WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start garage: %v", err)
	}
	t.Cleanup(func() { _ = garageC.Terminate(context.Background()) })

	host, err := garageC.Host(ctx)
	if err != nil {
		t.Fatalf("garage host: %v", err)
	}
	adminPort, err := garageC.MappedPort(ctx, "3903/tcp")
	if err != nil {
		t.Fatalf("garage admin port: %v", err)
	}
	s3Port, err := garageC.MappedPort(ctx, "3900/tcp")
	if err != nil {
		t.Fatalf("garage s3 port: %v", err)
	}
	adminURL := fmt.Sprintf("http://%s:%s", host, adminPort.Port())
	s3URL := fmt.Sprintf("http://%s:%s", host, s3Port.Port())

	adminDo := func(method, path string) (int, []byte) {
		req, err := http.NewRequest(method, adminURL+path, nil)
		if err != nil {
			t.Fatalf("admin request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+adminToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("admin %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	adminGet := func(path string) map[string]any {
		status, body := adminDo(http.MethodGet, path)
		if status != http.StatusOK {
			t.Fatalf("admin GET %s: HTTP %d: %s", path, status, body)
		}
		var out map[string]any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("admin GET %s: decode: %v", path, err)
		}
		return out
	}

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name: "acme-s3", Cluster: "cluster01", BaseDomain: "*.s3.example.com",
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
	env, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "acme-s3-staging", Mode: "auto",
	})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}

	prov := provision.NewManager(q, provision.Config{
		GarageAdminURL:   adminURL,
		GarageAdminToken: adminToken,
		S3Endpoint:       s3URL,
		S3Region:         "garage",
	})
	resources, err := prov.Ensure(ctx, env.ID, "acme-s3", "backend", "staging")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if len(resources) != 1 || resources[0].Kind != "s3" {
		t.Fatalf("resources = %+v, want one s3 resource", resources)
	}
	// Control-plane backups sign PUT/GET/DELETE themselves: prove it against a
	// real S3 implementation, including a key that needs escaping.
	// A restore needs an administrator in the backup.
	admin, err := q.UpsertUser(ctx, store.UpsertUserParams{GithubID: 1, Login: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.SetUserSuperAdmin(ctx, store.SetUserSuperAdminParams{ID: admin.ID, IsSuperAdmin: true}); err != nil {
		t.Fatal(err)
	}
	backups := backup.NewService(ctx, pool, backup.Options{})
	if err := backups.SaveConfig(ctx, store.BackupConfig{
		IntervalHours: 24, RetentionCount: 1, S3Endpoint: s3URL, S3Region: "garage",
		S3Bucket: resources[0].Name, S3Prefix: "control plane/a+b",
		S3AccessKey: resources[0].AccessKeyID, S3SecretKey: resources[0].Secret,
	}); err != nil {
		t.Fatalf("save backup config: %v", err)
	}
	var backupRuns []store.BackupRun
	for range 2 {
		run, err := backups.StartManual(ctx)
		if err != nil {
			t.Fatalf("backup to garage: %v", err)
		}
		backups.Wait()
		if run, err = q.GetBackupRun(ctx, run.ID); err != nil || run.Status != backup.StatusSucceeded {
			t.Fatalf("backup to garage: %+v %v", run, err)
		}
		backupRuns = append(backupRuns, run)
	}
	if first, err := q.GetBackupRun(ctx, backupRuns[0].ID); err != nil || !first.PrunedAt.Valid {
		t.Errorf("retention did not delete the older object from garage: %+v %v", first, err)
	}
	if size, err := browser.S3ObjectSize(ctx, s3URL, "garage", resources[0].AccessKeyID, resources[0].Secret,
		resources[0].Name, backupRuns[1].S3Key); err != nil || size != backupRuns[1].SizeBytes {
		t.Errorf("object size on garage = %d %v, want %d", size, err, backupRuns[1].SizeBytes)
	}
	if _, err := backups.RestoreRun(ctx, backupRuns[1].ID, ""); err != nil {
		t.Errorf("restore from garage: %v", err)
	}

	s3 := resources[0]
	if s3.Name != "acme-s3-backend-staging" {
		t.Errorf("bucket = %q", s3.Name)
	}
	if s3.AccessKeyID == "" || s3.Secret == "" {
		t.Fatalf("missing s3 credentials: %+v", s3)
	}

	// real Garage state: bucket exists and the key is scoped to it read/write.
	bucketInfo := adminGet("/v2/GetBucketInfo?globalAlias=" + url.QueryEscape(s3.Name))
	bucketID, _ := bucketInfo["id"].(string)
	if bucketID == "" {
		t.Fatalf("bucket %q not found in Garage: %+v", s3.Name, bucketInfo)
	}
	keys, _ := bucketInfo["keys"].([]any)
	foundKey := false
	for _, raw := range keys {
		k, _ := raw.(map[string]any)
		if k["accessKeyId"] != s3.AccessKeyID {
			continue
		}
		foundKey = true
		perms, _ := k["permissions"].(map[string]any)
		if perms["read"] != true || perms["write"] != true || perms["owner"] != false {
			t.Errorf("unexpected key permissions: %+v", perms)
		}
	}
	if !foundKey {
		t.Errorf("access key %q not bound to bucket %q", s3.AccessKeyID, s3.Name)
	}

	keyInfo := adminGet("/v2/GetKeyInfo?id=" + url.QueryEscape(s3.AccessKeyID))
	keyBuckets, _ := keyInfo["buckets"].([]any)
	if len(keyBuckets) != 1 {
		t.Errorf("key has %d buckets, want 1: %+v", len(keyBuckets), keyBuckets)
	}

	// idempotent re-provision: same credentials, same Garage objects.
	again, err := prov.Ensure(ctx, env.ID, "acme-s3", "backend", "staging")
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if len(again) != 1 || again[0].AccessKeyID != s3.AccessKeyID || again[0].Secret != s3.Secret {
		t.Errorf("credentials changed on re-provision: %+v -> %+v", s3, again)
	}
	_, bucketsBody := adminDo(http.MethodGet, "/v2/ListBuckets")
	var bucketList []map[string]any
	if err := json.Unmarshal(bucketsBody, &bucketList); err != nil {
		t.Fatalf("decode buckets: %v", err)
	}
	if len(bucketList) != 1 {
		t.Errorf("garage has %d buckets after re-provision, want 1", len(bucketList))
	}

	// key deleted behind Verto's back -> Ensure recreates it and updates the
	// stored credential.
	if status, body := adminDo(http.MethodPost, "/v2/DeleteKey?id="+url.QueryEscape(s3.AccessKeyID)); status != http.StatusOK {
		t.Fatalf("delete key in garage: HTTP %d: %s", status, body)
	}
	repaired, err := prov.Ensure(ctx, env.ID, "acme-s3", "backend", "staging")
	if err != nil {
		t.Fatalf("re-provision after key deletion: %v", err)
	}
	if len(repaired) != 1 || repaired[0].AccessKeyID == s3.AccessKeyID ||
		repaired[0].Secret == s3.Secret || repaired[0].AccessKeyID == "" || repaired[0].Secret == "" {
		t.Fatalf("key not recreated: before %+v after %+v", s3, repaired)
	}
	stored, err := q.ListManagedResourcesForEnvironment(ctx, env.ID)
	if err != nil {
		t.Fatalf("list resources: %v", err)
	}
	if len(stored) != 1 || stored[0].AccessKeyID != repaired[0].AccessKeyID || stored[0].Secret != repaired[0].Secret {
		t.Errorf("stored credentials not updated: %+v", stored)
	}
	adminGet("/v2/GetKeyInfo?id=" + url.QueryEscape(repaired[0].AccessKeyID))
}
