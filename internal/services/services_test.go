package services

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/store"
)

func TestMatchesCluster(t *testing.T) {
	cases := []struct {
		name     string
		provider Provider
		cluster  string
		want     bool
	}{
		{
			name:     "external all matches cluster-a",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetAll},
			cluster:  "cluster-a",
			want:     true,
		},
		{
			name:     "external all rejects empty cluster",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetAll},
			cluster:  "",
			want:     false,
		},
		{
			name:     "external all_excluding excludes listed cluster",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetAllExcluding, TargetClusters: []string{"cluster-b", "cluster-c"}},
			cluster:  "cluster-b",
			want:     false,
		},
		{
			name:     "external all_excluding matches unlisted cluster",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetAllExcluding, TargetClusters: []string{"cluster-b", "cluster-c"}},
			cluster:  "cluster-a",
			want:     true,
		},
		{
			name:     "external only matches listed cluster",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetOnly, TargetClusters: []string{"cluster-a", "cluster-b"}},
			cluster:  "cluster-a",
			want:     true,
		},
		{
			name:     "external only rejects unlisted cluster",
			provider: Provider{Scope: ScopeExternal, TargetMode: TargetOnly, TargetClusters: []string{"cluster-a", "cluster-b"}},
			cluster:  "cluster-c",
			want:     false,
		},
		{
			name:     "in_cluster matches bound cluster",
			provider: Provider{Scope: ScopeInCluster, ClusterName: "cluster-a"},
			cluster:  "cluster-a",
			want:     true,
		},
		{
			name:     "in_cluster rejects other cluster",
			provider: Provider{Scope: ScopeInCluster, ClusterName: "cluster-a"},
			cluster:  "cluster-b",
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.provider.MatchesCluster(tc.cluster); got != tc.want {
				t.Fatalf("MatchesCluster(%q) = %v, want %v", tc.cluster, got, tc.want)
			}
		})
	}
}

func TestResolveForClusterPrecedence(t *testing.T) {
	rows := []store.ServiceProvider{
		{
			Name:       "ext-pg-all",
			Kind:       KindPostgres,
			Scope:      ScopeExternal,
			TargetMode: TargetAll,
			Endpoint:   "db.acme.example.com:5432",
			Enabled:    true,
		},
		{
			Name:           "ext-pg-only-b",
			Kind:           KindPostgres,
			Scope:          ScopeExternal,
			TargetMode:     TargetOnly,
			TargetClusters: []string{"cluster-b"},
			Endpoint:       "db-b.acme.example.com:5432",
			Enabled:        true,
		},
		{
			Name:        "incluster-pg-a",
			Kind:        KindPostgres,
			Scope:       ScopeInCluster,
			ClusterName: "cluster-a",
			Endpoint:    "postgres.verto-services.svc.cluster.local:5432",
			SecretRef:   "verto-services/verto-postgres-admin",
			Enabled:     true,
		},
		{
			Name:        "disabled-incluster-pg-b",
			Kind:        KindPostgres,
			Scope:       ScopeInCluster,
			ClusterName: "cluster-b",
			Endpoint:    "postgres.verto-services.svc.cluster.local:5432",
			Enabled:     false,
		},
	}

	// cluster-a: in-cluster overrides external all
	got, ok := ResolveForCluster(rows, "cluster-a", KindPostgres)
	if !ok || got.Name != "incluster-pg-a" {
		t.Fatalf("cluster-a resolved to (%q, %v), want incluster-pg-a", got.Name, ok)
	}

	// cluster-b: disabled in-cluster ignored; specific external 'only' beats 'all'
	got, ok = ResolveForCluster(rows, "cluster-b", KindPostgres)
	if !ok || got.Name != "ext-pg-only-b" {
		t.Fatalf("cluster-b resolved to (%q, %v), want ext-pg-only-b", got.Name, ok)
	}

	// cluster-c: falls back to external 'all'
	got, ok = ResolveForCluster(rows, "cluster-c", KindPostgres)
	if !ok || got.Name != "ext-pg-all" {
		t.Fatalf("cluster-c resolved to (%q, %v), want ext-pg-all", got.Name, ok)
	}

	// redis has no provider
	if _, ok := ResolveForCluster(rows, "cluster-a", KindRedis); ok {
		t.Fatalf("expected no redis provider")
	}
}

func TestValidateInClusterRejectsCredentials(t *testing.T) {
	p := Provider{
		Name:        "local-pg",
		Kind:        KindPostgres,
		Scope:       ScopeInCluster,
		ClusterName: "cluster-a",
		Endpoint:    "postgres.verto-services.svc.cluster.local:5432",
		SecretRef:   "verto-services/verto-postgres-admin",
		Credentials: Credentials{AdminDSN: "postgres://admin:secret@host/db"},
	}
	if err := Validate(&p); err == nil {
		t.Fatal("expected error when in_cluster provider includes credentials")
	}

	p.Credentials = Credentials{}
	if err := Validate(&p); err != nil {
		t.Fatalf("unexpected error for valid in_cluster provider: %v", err)
	}
}

func TestMaskCredentialsAndEndpoint(t *testing.T) {
	c := Credentials{
		AdminDSN:   "postgres://admin:supersecret@db.acme.example.com:5432/postgres",
		AdminToken: "tok_very_secret",
		Username:   "robot-deployer",
		Password:   "pass_very_secret",
	}
	m := MaskCredentials(c)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "supersecret") || strings.Contains(s, "tok_very_secret") || strings.Contains(s, "pass_very_secret") {
		t.Fatalf("masked credentials leaked secret material: %s", s)
	}
	if !m.HasCredentials || !m.HasAdminDSN || !m.HasAdminToken || !m.HasPassword || m.Username != "robot-deployer" {
		t.Fatalf("unexpected masked summary: %+v", m)
	}

	maskedURL := MaskEndpoint("postgres://admin:supersecret@db.acme.example.com:5432/postgres")
	if strings.Contains(maskedURL, "supersecret") || !strings.Contains(maskedURL, "REDACTED") {
		t.Fatalf("MaskEndpoint did not redact password: %q", maskedURL)
	}

	// Colon-less userinfo token must also be redacted.
	maskedTokenURL := MaskEndpoint("https://secret-bearer-token@metrics.acme.example.com")
	if strings.Contains(maskedTokenURL, "secret-bearer-token") || !strings.Contains(maskedTokenURL, "REDACTED") {
		t.Fatalf("MaskEndpoint did not redact colon-less token: %q", maskedTokenURL)
	}

	// Unparseable URL must fail closed to [redacted].
	if got := MaskEndpoint("http://[::1:bad-url"); got != "[redacted]" {
		t.Fatalf("MaskEndpoint on invalid URL = %q, want [redacted]", got)
	}
	if got := MaskEndpoint("https://user:pass@host\nnewline"); got != "[redacted]" {
		t.Fatalf("MaskEndpoint on control char URL = %q, want [redacted]", got)
	}
}

func TestMatchesClusterCaseAndWhitespace(t *testing.T) {
	excl := Provider{
		Scope:          ScopeExternal,
		TargetMode:     TargetAllExcluding,
		TargetClusters: []string{"Cluster-B", "  cluster-c "},
	}
	if excl.MatchesCluster("cluster-b") {
		t.Fatal("all_excluding should exclude cluster-b case-insensitively")
	}
	if excl.MatchesCluster("  CLUSTER-C  ") {
		t.Fatal("all_excluding should exclude CLUSTER-C with whitespace")
	}
	if !excl.MatchesCluster("cluster-a") {
		t.Fatal("all_excluding should match cluster-a")
	}

	only := Provider{
		Scope:          ScopeExternal,
		TargetMode:     TargetOnly,
		TargetClusters: []string{"Cluster-A"},
	}
	if !only.MatchesCluster(" cluster-a ") {
		t.Fatal("only should match cluster-a case-insensitively")
	}

	inCluster := Provider{Scope: ScopeInCluster, ClusterName: "Cluster-A"}
	if !inCluster.MatchesCluster("cluster-a") {
		t.Fatal("in_cluster should match cluster-a case-insensitively")
	}
}

func TestValidateURLAndK8sNames(t *testing.T) {
	badURLs := []string{
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379",
		"https://metrics.acme.example.com?foo=bar",
		"https://metrics.acme.example.com#frag",
		"https:///no-host",
	}
	for _, u := range badURLs {
		p := Provider{
			Name:       "bad-metrics",
			Kind:       KindMonitoringMetrics,
			Scope:      ScopeExternal,
			TargetMode: TargetAll,
			Endpoint:   u,
		}
		if err := Validate(&p); err == nil {
			t.Errorf("Validate accepted disallowed URL %q", u)
		}
	}

	if _, err := RegistryPullSecretManifest("--all-namespaces", "valid-sec", "registry.acme.example.com", "u", "p"); err == nil {
		t.Fatal("expected RegistryPullSecretManifest to reject flag-like namespace")
	}
	if _, err := RegistryPullSecretManifest("valid-ns", "-bad-sec", "registry.acme.example.com", "u", "p"); err == nil {
		t.Fatal("expected RegistryPullSecretManifest to reject flag-like secret name")
	}
}

func TestRegistryPullSecretManifest(t *testing.T) {
	manifest, err := RegistryPullSecretManifest(
		"acme-staging",
		RegistrySecretName("acme-ghcr", ""),
		"registry.acme.example.com",
		"robot-pull",
		"s3cr3t-token",
	)
	if err != nil {
		t.Fatalf("RegistryPullSecretManifest: %v", err)
	}
	if !strings.Contains(manifest, "type: kubernetes.io/dockerconfigjson") {
		t.Fatalf("missing dockerconfigjson type:\n%s", manifest)
	}
	if !strings.Contains(manifest, "name: verto-registry-acme-ghcr") {
		t.Fatalf("missing derived secret name:\n%s", manifest)
	}
	if strings.Contains(manifest, "s3cr3t-token") {
		t.Fatalf("raw password should be base64-encoded inside .dockerconfigjson, not plaintext:\n%s", manifest)
	}

	cfg, err := BuildDockerConfigJSON("registry.acme.example.com", "robot-pull", "s3cr3t-token")
	if err != nil {
		t.Fatalf("BuildDockerConfigJSON: %v", err)
	}
	var parsed struct {
		Auths map[string]struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Auth     string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(cfg, &parsed); err != nil {
		t.Fatalf("unmarshal dockerconfigjson: %v", err)
	}
	entry, ok := parsed.Auths["registry.acme.example.com"]
	if !ok {
		t.Fatalf("missing registry host in auths: %+v", parsed.Auths)
	}
	wantAuth := base64.StdEncoding.EncodeToString([]byte("robot-pull:s3cr3t-token"))
	if entry.Auth != wantAuth {
		t.Fatalf("auth = %q, want %q", entry.Auth, wantAuth)
	}
}

func TestValidateRedisIsolation(t *testing.T) {
	base := func(kind, iso string) Provider {
		return Provider{
			Name: "shared-cache", Kind: kind, Scope: ScopeExternal, TargetMode: TargetAll,
			Endpoint: "cache.acme.example.com:6379", Enabled: true,
			Config: Config{RedisIsolation: iso},
		}
	}
	for _, iso := range []string{"", "prefix", "database"} {
		p := base(KindRedis, iso)
		if err := Validate(&p); err != nil {
			t.Errorf("redis isolation %q rejected: %v", iso, err)
		}
	}
	for name, p := range map[string]Provider{
		"unknown mode":   base(KindRedis, "schema"),
		"non-redis kind": base(KindPostgres, "database"),
	} {
		if err := Validate(&p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
