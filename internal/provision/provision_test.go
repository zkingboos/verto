package provision

import (
	"strings"
	"testing"
)

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"Company-A":       "company_a",
		"my app!":         "my_app",
		"--leading/trail": "leading_trail",
		"$$$":             "x",
		"ok_name123":      "ok_name123",
	}
	for in, want := range cases {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResourceName(t *testing.T) {
	got := resourceName("Company A", "backend", "staging")
	if got != "company_a_backend_staging" {
		t.Errorf("resourceName = %q", got)
	}
	// long names are truncated to the 63-char identifier limit.
	long := resourceName(strings.Repeat("a", 40), strings.Repeat("b", 40), "staging")
	if len(long) > 63 {
		t.Errorf("resourceName too long: %d", len(long))
	}
}

func TestParsePGHost(t *testing.T) {
	host, port := parsePGHost("postgres://user:pass@db.internal:5433/verto?sslmode=disable")
	if host != "db.internal" || port != "5433" {
		t.Errorf("parsePGHost = %q:%q", host, port)
	}
	host, port = parsePGHost("not a url")
	if host != "" || port != "" {
		t.Errorf("parsePGHost invalid = %q:%q", host, port)
	}
}

func TestNormalizeRedisAddr(t *testing.T) {
	if got := normalizeRedisAddr("redis://cache.internal:6380"); got != "cache.internal:6380" {
		t.Errorf("normalizeRedisAddr = %q", got)
	}
	if got := normalizeRedisAddr("cache.internal:6379"); got != "cache.internal:6379" {
		t.Errorf("normalizeRedisAddr plain = %q", got)
	}
}

func TestManagerTargets(t *testing.T) {
	m := NewManager(nil, Config{
		PGAdminDSN:    "postgres://admin:pw@pg-admin:5432/postgres",
		RedisAdminURL: "redis://redis-admin:6380",
	})
	host, port := m.pgTarget()
	if host != "pg-admin" || port != "5432" {
		t.Errorf("pgTarget = %q:%q", host, port)
	}
	host, port = m.redisTarget()
	if host != "redis-admin" || port != "6380" {
		t.Errorf("redisTarget = %q:%q", host, port)
	}

	// public overrides win (apps reach the services through different hosts).
	m = NewManager(nil, Config{
		PGAdminDSN:      "postgres://admin:pw@pg-admin:5432/postgres",
		RedisAdminURL:   "redis://redis-admin:6380",
		PGPublicHost:    "pg-rw.example.svc",
		PGPublicPort:    "5432",
		RedisPublicHost: "cache.example.svc",
		RedisPublicPort: "6379",
	})
	if url := m.DatabaseURL("db", "pw"); !strings.Contains(url, "pg-rw.example.svc:5432/db") {
		t.Errorf("DatabaseURL = %q", url)
	}
	if url := m.RedisURL("user", "pw"); !strings.Contains(url, "cache.example.svc:6379") {
		t.Errorf("RedisURL = %q", url)
	}
}

func TestSecretManifest(t *testing.T) {
	out, err := SecretManifest("company-a-staging",
		"postgres://u:p@host:5432/db", "redis://u:p@host:6379/0")
	if err != nil {
		t.Fatalf("SecretManifest: %v", err)
	}
	for _, want := range []string{
		"kind: Secret",
		"name: verto-managed",
		"namespace: company-a-staging",
		"DATABASE_URL:",
		"REDIS_URL:",
		"managed-by: verto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("secret missing %q:\n%s", want, out)
		}
	}

	// no resources => no secret.
	out, err = SecretManifest("ns", "", "")
	if err != nil || out != "" {
		t.Errorf("empty secret = %q, %v", out, err)
	}
}

func TestResolvePlaceholders(t *testing.T) {
	content := "value: " + PlaceholderDatabase + "\nother: " + PlaceholderRedis + "\nplain: x"
	got := ResolvePlaceholders(content, "postgres://db", "redis://cache")
	if strings.Contains(got, PlaceholderDatabase) || strings.Contains(got, PlaceholderRedis) {
		t.Errorf("placeholders not resolved:\n%s", got)
	}
	if !strings.Contains(got, "postgres://db") || !strings.Contains(got, "redis://cache") {
		t.Errorf("values not injected:\n%s", got)
	}
	// empty URLs leave the tokens untouched.
	got = ResolvePlaceholders(content, "", "")
	if got != content {
		t.Errorf("content changed with empty URLs")
	}
}
