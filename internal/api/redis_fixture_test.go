package api

import (
	"context"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// testRedisAdminPassword locks the default user of every Redis/Valkey test
// server. Verto refuses to provision on a server whose default user has no
// password (per-environment ACLs would isolate nothing), so the fixtures
// mirror a real deployment.
const testRedisAdminPassword = "admin-secret"

// startTestRedisServer boots a Redis/Valkey server whose default user is
// password-protected and returns its host:port. bin is the server binary
// (redis-server or valkey-server); extra are additional server arguments.
func startTestRedisServer(t *testing.T, image, bin string, extra ...string) string {
	t.Helper()
	ctx := context.Background()
	cmd := append([]string{bin, "--requirepass", testRedisAdminPassword}, extra...)
	c, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithCmd(cmd...),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	host, err := c.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := c.MappedPort(ctx, "6379/tcp")
	if err != nil {
		t.Fatal(err)
	}
	return host + ":" + port.Port()
}

// startLockedRedis boots redis:7 with a password-protected default user and
// returns the admin URL Verto is configured with, plus host:port.
func startLockedRedis(t *testing.T) (adminURL, addr string) {
	t.Helper()
	addr = startTestRedisServer(t, "redis:7-alpine", "redis-server")
	return "redis://:" + testRedisAdminPassword + "@" + addr, addr
}

// startTestOpenRedis boots a stock Redis whose default user has no password,
// the configuration Verto refuses to provision on.
func startTestOpenRedis(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	c, err := testcontainers.Run(ctx, "redis:7-alpine",
		testcontainers.WithExposedPorts("6379/tcp"),
		testcontainers.WithWaitStrategy(wait.ForLog("Ready to accept connections").WithStartupTimeout(60*time.Second)),
	)
	if err != nil {
		t.Fatalf("start open redis: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	host, _ := c.Host(ctx)
	port, _ := c.MappedPort(ctx, "6379/tcp")
	return host + ":" + port.Port()
}
