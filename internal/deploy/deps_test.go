package deploy

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRecipeDependsOnLoadedAndInferred(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy.yaml"),
		[]byte("app: pwa\nimage: registry.example.com/acme/pwa\nmanifests: deploy/\ndepends_on:\n  - api\n  - PostgreSQL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy", "deployment.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  REDIS_URL: `%VERTO_REDIS%`\n  S3_BUCKET: `%VERTO_S3_BUCKET%`\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recipe, err := (FileSource{Root: root}).Load(t.Context(), "example/pwa", "deploy.yaml", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(recipe.DependsOn, []string{"api", "PostgreSQL"}) {
		t.Fatalf("depends_on = %v", recipe.DependsOn)
	}
	// Manifest placeholders infer redis+s3; explicit depends_on adds api and
	// postgres; variable values can add more (e.g. DATABASE_URL placeholder).
	got := RecipeDependencies(recipe, []string{"%VERTO_DATABASE%"})
	want := []string{"api", "postgres", "redis", "s3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dependencies = %v, want %v", got, want)
	}
	if kind, ok := ServiceKind("PG"); !ok || kind != "postgres" {
		t.Errorf("ServiceKind(PG) = %q, %v", kind, ok)
	}
	if _, ok := ServiceKind("api"); ok {
		t.Error("ServiceKind(api) should not be a service")
	}
	if infer := InferServiceDependencies(nil, nil); len(infer) != 0 {
		t.Errorf("empty inference = %v", infer)
	}
	if ServiceDisplayName("postgres") != "PostgreSQL" || ServiceDisplayName("redis") != "Redis" || ServiceDisplayName("s3") != "S3" {
		t.Error("unexpected service display names")
	}
}
