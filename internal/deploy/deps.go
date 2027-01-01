package deploy

import (
	"sort"
	"strings"

	"github.com/zkingboos/verto/internal/provision"
)

// ServiceKind normalizes a dependency name to a shared service kind
// ("postgres", "redis" or "s3"). Common aliases are accepted; ok is false for
// any other name (an app dependency).
func ServiceKind(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "postgres", "postgresql", "pg", "database", "db":
		return "postgres", true
	case "redis", "cache":
		return "redis", true
	case "s3", "garage", "bucket", "object-storage", "object_storage":
		return "s3", true
	}
	return "", false
}

// ServiceDisplayName returns the human label for a shared service kind.
func ServiceDisplayName(kind string) string {
	switch kind {
	case "postgres":
		return "PostgreSQL"
	case "redis":
		return "Redis"
	case "s3":
		return "S3"
	}
	return kind
}

// InferServiceDependencies scans manifest contents and variable values for
// %VERTO_*% placeholders and returns the referenced shared service kinds
// ("postgres", "redis", "s3"), sorted.
func InferServiceDependencies(manifests []Manifest, values []string) []string {
	seen := map[string]bool{}
	scan := func(s string) {
		if strings.Contains(s, provision.PlaceholderDatabase) {
			seen["postgres"] = true
		}
		if strings.Contains(s, provision.PlaceholderRedis) {
			seen["redis"] = true
		}
		for _, ph := range []string{
			provision.PlaceholderS3Bucket,
			provision.PlaceholderS3Endpoint,
			provision.PlaceholderS3Region,
			provision.PlaceholderS3AccessKeyID,
			provision.PlaceholderS3SecretAccessKey,
		} {
			if strings.Contains(s, ph) {
				seen["s3"] = true
			}
		}
	}
	for _, m := range manifests {
		scan(m.Content)
	}
	for _, v := range values {
		scan(v)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RecipeDependencies returns the app's dependency names: explicit depends_on
// entries normalized to service kinds where they match a service alias,
// merged with the service kinds inferred from placeholders.
func RecipeDependencies(recipe *Recipe, variableValues []string) []string {
	if recipe == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, dep := range recipe.DependsOn {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		if kind, ok := ServiceKind(dep); ok {
			seen[kind] = true
		} else {
			seen[dep] = true
		}
	}
	for _, kind := range InferServiceDependencies(recipe.Manifests, variableValues) {
		seen[kind] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
