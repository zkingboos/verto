package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/zkingboos/verto/internal/agentrpc"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/provision"
)

// TestAgentProvisionsRedisDatabaseMode covers the in-cluster path: the central
// sends the allocated index, the agent applies it against the cluster-local
// Valkey, and refuses, as text the central can match, when the index is taken
// or the server cannot do database isolation.
func TestAgentProvisionsRedisDatabaseMode(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Docker")
	}
	ctx := context.Background()
	c, err := testcontainers.Run(ctx, "valkey/valkey:9.1-alpine",
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithCmd("valkey-server", "--requirepass", "admin-secret"),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	host, _ := c.Host(ctx)
	port, _ := c.MappedPort(ctx, "6379/tcp")
	addr := host + ":" + port.Port()
	t.Setenv("VERTO_IN_CLUSTER_REDIS_ADMIN_URL", "redis://:admin-secret@"+addr)

	ag := New(config.Config{Cluster: "cluster-a"})
	run := func(p agentrpc.ProvisionPayload) error {
		raw, _ := json.Marshal(p)
		_, err := ag.executeCommand(ctx, rpcCommand{ID: "c", Kind: agentrpc.KindProvision, Payload: raw})
		return err
	}
	base := agentrpc.ProvisionPayload{Kind: "redis", Name: "acme_api_dev", Secret: "pw-dev", Endpoint: addr,
		RedisIsolation: "database", RedisDB: 1, RedisDBFresh: true}
	if err := run(base); err != nil {
		t.Fatalf("database-mode provision: %v", err)
	}
	app := redis.NewClient(&redis.Options{Addr: addr, Username: "acme_api_dev", Password: "pw-dev", DB: 1})
	defer app.Close()
	if err := app.Set(ctx, "k", "v", 0).Err(); err != nil {
		t.Fatalf("write in own database: %v", err)
	}
	if err := app.Do(ctx, "SELECT", 0).Err(); err == nil {
		t.Error("agent-provisioned user can SELECT database 0")
	}

	// A second environment asking for the same, now non-empty, fresh index.
	taken := base
	taken.Name, taken.Secret = "acme_api_prod", "pw-prod"
	if err := run(taken); !provision.IsRedisDBNotEmpty(err) {
		t.Fatalf("taken index: got %v, want a database-not-empty refusal the central can match", err)
	}
	// Re-applying the owner (not fresh) is fine.
	again := base
	again.RedisDBFresh = false
	if err := run(again); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	// Switching back: prefix rules, and the database is flushed.
	back := agentrpc.ProvisionPayload{Kind: "redis", Name: "acme_api_dev", Secret: "pw-dev", Endpoint: addr, RedisFlushDB: 1}
	if err := run(back); err != nil {
		t.Fatalf("switch back: %v", err)
	}
	if n, _ := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret", DB: 1}).DBSize(ctx).Result(); n != 0 {
		t.Errorf("database 1 holds %d keys after switching back", n)
	}
	bad := base
	bad.RedisIsolation = "everything"
	if err := run(bad); err == nil || !strings.Contains(err.Error(), "unknown redis isolation") {
		t.Errorf("unknown isolation: %v", err)
	}
	// Deprovision flushes a database-mode index.
	if err := run(base); err != nil {
		t.Fatal(err)
	}
	_ = app.Set(ctx, "k", "v", 0)
	raw, _ := json.Marshal(agentrpc.DeprovisionPayload{Kind: "redis", Name: "acme_api_dev", Endpoint: addr, RedisDB: 1})
	if _, err := ag.executeCommand(ctx, rpcCommand{ID: "d", Kind: agentrpc.KindDeprovision, Payload: raw}); err != nil {
		t.Fatal(err)
	}
	if n, _ := redis.NewClient(&redis.Options{Addr: addr, Password: "admin-secret", DB: 1}).DBSize(ctx).Result(); n != 0 {
		t.Errorf("database 1 holds %d keys after deprovision", n)
	}
}
