package deploy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSourceLoad(t *testing.T) {
	root := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "deploy.yaml"),
		[]byte("app: x\nimage: reg/x\nmanifests: deploy/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mdir := filepath.Join(root, "deploy")
	if err := os.MkdirAll(mdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "b.yaml"), []byte("kind: B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "a.yaml"), []byte("kind: A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "skip.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := (FileSource{Root: root}).Load(context.Background(), "ignored/repo", "deploy.yaml", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.App != "x" || r.Image != "reg/x" {
		t.Errorf("wrong metadata: %+v", r)
	}
	if len(r.Manifests) != 2 {
		t.Fatalf("expected 2 manifests (.yaml only), got %d", len(r.Manifests))
	}
	if r.Manifests[0].Name != "a.yaml" || r.Manifests[1].Name != "b.yaml" {
		t.Errorf("wrong order/filter: %s, %s", r.Manifests[0].Name, r.Manifests[1].Name)
	}
	if r.Manifests[0].Content != "kind: A\n" {
		t.Errorf("wrong content: %q", r.Manifests[0].Content)
	}
}

func TestFileSourceManifestsDirectory(t *testing.T) {
	root := t.TempDir()

	// no deploy.yaml anywhere: the recipe path IS the manifests directory.
	mdir := filepath.Join(root, "k8s")
	if err := os.MkdirAll(mdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "deployment.yaml"), []byte("kind: Deployment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "service.yaml"), []byte("kind: Service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, "notes.txt"), []byte("skip"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"k8s", "k8s/"} {
		r, err := (FileSource{Root: root}).Load(context.Background(), "ignored/repo", path, "")
		if err != nil {
			t.Fatalf("Load(%q): %v", path, err)
		}
		if r.App != "" || r.Image != "" {
			t.Errorf("directory recipe should carry no metadata: %+v", r)
		}
		if len(r.Manifests) != 2 || r.Manifests[0].Name != "deployment.yaml" || r.Manifests[1].Name != "service.yaml" {
			t.Fatalf("wrong manifests: %+v", r.Manifests)
		}
		if r.Manifests[0].Content != "kind: Deployment\n" {
			t.Errorf("wrong content: %q", r.Manifests[0].Content)
		}
	}
}

func TestFileSourceMissingRecipe(t *testing.T) {
	_, err := (FileSource{Root: t.TempDir()}).Load(context.Background(), "r", "deploy.yaml", "")
	if err == nil {
		t.Error("expected an error for a missing recipe")
	}
}
