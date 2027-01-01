package provision

import (
	"errors"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/store"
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

func TestBucketName(t *testing.T) {
	got := bucketName("Company A", "backend", "staging")
	if got != "company-a-backend-staging" {
		t.Errorf("bucketName = %q", got)
	}
	long := bucketName(strings.Repeat("a", 40), strings.Repeat("b", 40), "staging")
	if len(long) > 63 {
		t.Errorf("bucketName too long: %d", len(long))
	}
	for _, r := range long {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
			t.Errorf("bucketName has invalid character %q: %q", r, long)
		}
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

func TestS3Targets(t *testing.T) {
	// default endpoint/region derive from the Garage admin URL.
	m := NewManager(nil, Config{GarageAdminURL: "http://garage-admin.internal:3903"})
	if !m.Enabled() {
		t.Error("manager with Garage configured should be enabled")
	}
	if m.s3Endpoint != "http://garage-admin.internal:3900" {
		t.Errorf("default s3Endpoint = %q", m.s3Endpoint)
	}
	if m.s3Region != "garage" {
		t.Errorf("default s3Region = %q", m.s3Region)
	}

	// explicit overrides win and trailing slashes are trimmed.
	m = NewManager(nil, Config{
		GarageAdminURL: "garage-admin.internal:3903",
		S3Endpoint:     "https://s3.example.com/",
		S3Region:       "eu-west-1",
	})
	if m.s3Endpoint != "https://s3.example.com" {
		t.Errorf("s3Endpoint = %q", m.s3Endpoint)
	}
	if m.s3Region != "eu-west-1" {
		t.Errorf("s3Region = %q", m.s3Region)
	}
	if got := m.garage.baseURL; got != "http://garage-admin.internal:3903" {
		t.Errorf("garage baseURL = %q", got)
	}
}

func TestSecretManifest(t *testing.T) {
	out, err := SecretManifest("company-a-staging", Values{
		DatabaseURL:       "postgres://u:p@host:5432/db",
		RedisURL:          "redis://u:p@host:6379/0",
		S3Bucket:          "company-a-backend-staging",
		S3AccessKeyID:     "GKtest",
		S3SecretAccessKey: "secret",
		S3Endpoint:        "https://s3.example.com",
		S3Region:          "garage",
		SentryDSN:         "https://key@glitchtip.example.com/7",
	})
	if err != nil {
		t.Fatalf("SecretManifest: %v", err)
	}
	for _, want := range []string{
		"kind: Secret",
		"name: verto-managed",
		"namespace: company-a-staging",
		"DATABASE_URL:",
		"REDIS_URL:",
		"S3_BUCKET: company-a-backend-staging",
		"S3_ACCESS_KEY_ID: GKtest",
		"S3_SECRET_ACCESS_KEY: secret",
		"S3_ENDPOINT: https://s3.example.com",
		"S3_REGION: garage",
		"SENTRY_DSN: https://key@glitchtip.example.com/7",
		"managed-by: verto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("secret missing %q:\n%s", want, out)
		}
	}

	// no resources => no secret.
	out, err = SecretManifest("ns", Values{})
	if err != nil || out != "" {
		t.Errorf("empty secret = %q, %v", out, err)
	}
}

func TestResolvePlaceholders(t *testing.T) {
	v := Values{
		DatabaseURL:       "postgres://db",
		RedisURL:          "redis://cache",
		S3Bucket:          "acme-backend-staging",
		S3AccessKeyID:     "GKalice",
		S3SecretAccessKey: "s3secret",
		S3Endpoint:        "https://s3.example.com",
		S3Region:          "garage",
		SentryDSN:         "https://key@glitchtip.example.com/7",
	}
	content := strings.Join([]string{
		"a: " + PlaceholderDatabase,
		"b: " + PlaceholderRedis,
		"c: " + PlaceholderS3Bucket,
		"d: " + PlaceholderS3Endpoint,
		"e: " + PlaceholderS3Region,
		"f: " + PlaceholderS3AccessKeyID,
		"g: " + PlaceholderS3SecretAccessKey,
		"h: " + PlaceholderSentryDSN,
		"plain: x",
	}, "\n")
	got := ResolvePlaceholders(content, v)
	for _, token := range []string{
		PlaceholderDatabase, PlaceholderRedis, PlaceholderS3Bucket,
		PlaceholderS3Endpoint, PlaceholderS3Region,
		PlaceholderS3AccessKeyID, PlaceholderS3SecretAccessKey, PlaceholderSentryDSN,
	} {
		if strings.Contains(got, token) {
			t.Errorf("placeholder %s not resolved:\n%s", token, got)
		}
	}
	for _, want := range []string{
		"postgres://db", "redis://cache", "acme-backend-staging",
		"https://s3.example.com", "garage", "GKalice", "s3secret",
		"https://key@glitchtip.example.com/7", "plain: x",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("value %q not injected:\n%s", want, got)
		}
	}
	// empty values leave the tokens untouched.
	if got := ResolvePlaceholders(content, Values{}); got != content {
		t.Errorf("content changed with empty values")
	}
}

func TestValuesFor(t *testing.T) {
	m := NewManager(nil, Config{
		PGAdminDSN:     "postgres://admin:pw@pg-admin:5432/postgres",
		RedisAdminURL:  "redis-admin:6380",
		GarageAdminURL: "http://garage-admin:3903",
		S3Region:       "garage",
	})
	resources := []store.ManagedResource{
		{Kind: "postgres", Name: "app_db", Secret: "pgpw"},
		{Kind: "redis", Name: "app_user", Secret: "redispw"},
		{Kind: "s3", Name: "app-bucket", AccessKeyID: "GKkey", Secret: "s3secret"},
	}
	v := m.ValuesFor(resources)
	if v.DatabaseURL != "postgres://app_db:pgpw@pg-admin:5432/app_db?sslmode=disable" {
		t.Errorf("DatabaseURL = %q", v.DatabaseURL)
	}
	if v.RedisURL != "redis://app_user:redispw@redis-admin:6380/0" {
		t.Errorf("RedisURL = %q", v.RedisURL)
	}
	if v.S3Bucket != "app-bucket" || v.S3AccessKeyID != "GKkey" ||
		v.S3SecretAccessKey != "s3secret" || v.S3Endpoint != "http://garage-admin:3900" ||
		v.S3Region != "garage" {
		t.Errorf("s3 values = %+v", v)
	}
}

func TestSecretManifestWithVariables(t *testing.T) {
	out, err := SecretManifest("acme-staging", Values{
		DatabaseURL: "postgres://u:p@host:5432/db",
		Variables: map[string]string{
			"LOG_LEVEL": "info",
			"FEATURE_X": "true",
			"EMPTY_VAL": "",
		},
	})
	if err != nil {
		t.Fatalf("SecretManifest: %v", err)
	}
	for _, want := range []string{
		"DATABASE_URL:", "LOG_LEVEL: info", "FEATURE_X: \"true\"", "EMPTY_VAL: \"\"",
		"managed-by: verto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("secret missing %q:\n%s", want, out)
		}
	}
	// variables alone still produce a secret.
	out, err = SecretManifest("ns", Values{Variables: map[string]string{"LOG_LEVEL": "debug"}})
	if err != nil || !strings.Contains(out, "LOG_LEVEL: debug") {
		t.Errorf("variables-only secret = %q, %v", out, err)
	}
	if (Values{Variables: map[string]string{"A": "b"}}).IsEmpty() {
		t.Error("values with variables should not be empty")
	}
	if !(Values{}).IsEmpty() {
		t.Error("zero values should be empty")
	}
}

func TestRuntimeEnvVariables(t *testing.T) {
	vars := map[string]string{
		"NEXT_PUBLIC_API_URL": "https://api.acme.example.com",
		"LOG_LEVEL":           "info",
		"PUBLIC_DEBUG":        "1",
	}
	got := RuntimeEnvVariables(vars)
	if len(got) != 1 || got["NEXT_PUBLIC_API_URL"] != "https://api.acme.example.com" {
		t.Errorf("RuntimeEnvVariables = %v, want only NEXT_PUBLIC_API_URL", got)
	}
	if got := RuntimeEnvVariables(nil); len(got) != 0 {
		t.Errorf("RuntimeEnvVariables(nil) = %v, want empty", got)
	}
}

func TestRuntimeEnvJS(t *testing.T) {
	out, err := RuntimeEnvJS(map[string]string{
		"NEXT_PUBLIC_API_URL": "https://api.acme.example.com",
		"NEXT_PUBLIC_TAGLINE": "say \"hi\"\nbye",
	})
	if err != nil {
		t.Fatalf("RuntimeEnvJS: %v", err)
	}
	for _, want := range []string{
		"// Generated by Verto",
		"window.__ENV = Object.freeze(",
		`"NEXT_PUBLIC_API_URL":"https://api.acme.example.com"`,
		`"NEXT_PUBLIC_TAGLINE":"say \"hi\"\nbye"`,
		");",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("env.js missing %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, ");\n") {
		t.Errorf("env.js should end with ');':\n%s", out)
	}
	// empty map => no file.
	out, err = RuntimeEnvJS(nil)
	if err != nil || out != "" {
		t.Errorf("RuntimeEnvJS(nil) = %q, %v", out, err)
	}
}

func TestRuntimeEnvManifest(t *testing.T) {
	out, err := RuntimeEnvManifest("acme-staging", map[string]string{
		"NEXT_PUBLIC_API_URL": "https://api.acme.example.com",
		"LOG_LEVEL":           "info",
	})
	if err != nil {
		t.Fatalf("RuntimeEnvManifest: %v", err)
	}
	for _, want := range []string{
		"kind: ConfigMap",
		"name: verto-runtime-env",
		"namespace: acme-staging",
		"env.js: |",
		`"NEXT_PUBLIC_API_URL":"https://api.acme.example.com"`,
		"managed-by: verto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("runtime env manifest missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "LOG_LEVEL") {
		t.Errorf("non-public variable leaked into runtime env:\n%s", out)
	}

	// no NEXT_PUBLIC_* variables => no manifest.
	out, err = RuntimeEnvManifest("acme-staging", map[string]string{"LOG_LEVEL": "info"})
	if err != nil || out != "" {
		t.Errorf("non-runtime manifest = %q, %v", out, err)
	}
	out, err = RuntimeEnvManifest("acme-staging", nil)
	if err != nil || out != "" {
		t.Errorf("nil manifest = %q, %v", out, err)
	}
}

func TestValidateVariableKey(t *testing.T) {
	valid := []string{"LOG_LEVEL", "_PRIVATE", "a1", "NEXT_PUBLIC_API_URL", "FEATURE_CHECKOUT_V2"}
	for _, k := range valid {
		if err := ValidateVariableKey(k); err != nil {
			t.Errorf("ValidateVariableKey(%q) = %v, want nil", k, err)
		}
	}
	invalid := []string{"", "1ABC", "lower-case", "WITH SPACE", "A.B", "KEY=1"}
	for _, k := range invalid {
		if err := ValidateVariableKey(k); !errors.Is(err, ErrInvalidVariableKey) {
			t.Errorf("ValidateVariableKey(%q) = %v, want ErrInvalidVariableKey", k, err)
		}
	}
	reserved := []string{"DATABASE_URL", "REDIS_URL", "S3_BUCKET", "S3_SECRET_ACCESS_KEY", "SENTRY_DSN", "VERTO_SECRET"}
	for _, k := range reserved {
		if err := ValidateVariableKey(k); !errors.Is(err, ErrReservedVariableKey) {
			t.Errorf("ValidateVariableKey(%q) = %v, want ErrReservedVariableKey", k, err)
		}
	}
}
