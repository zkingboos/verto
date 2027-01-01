package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest is a plain-kubectl YAML file ready to apply.
type Manifest struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Recipe is the resolved deploy.yaml: metadata + manifests from the directory.
// DependsOn lists other apps or shared services the app depends on (the
// dependency map also infers service dependencies from placeholders).
type Recipe struct {
	App       string     `json:"app"`
	Image     string     `json:"image"`
	DependsOn []string   `json:"depends_on,omitempty"`
	Manifests []Manifest `json:"manifests"`
}

// RecipeSource loads an app's recipe and manifests. Implementations: disk
// (FileSource, dev) and GitHub Contents API (GitHubSource, production).
// ref is the commit SHA or branch to read from (ignored by FileSource).
type RecipeSource interface {
	Load(ctx context.Context, repo, path, ref string) (*Recipe, error)
}

type recipeFile struct {
	App       string   `yaml:"app"`
	Image     string   `yaml:"image"`
	Manifests string   `yaml:"manifests"`
	DependsOn []string `yaml:"depends_on"`
}

// FileSource reads recipes from disk. Root is the base; recipe_path is
// relative to it and the manifests directory is relative to the recipe file.
type FileSource struct{ Root string }

func (f FileSource) Load(_ context.Context, _, path, _ string) (*Recipe, error) {
	recipePath := filepath.Join(f.Root, path)
	data, err := os.ReadFile(recipePath)
	if err != nil {
		return nil, fmt.Errorf("read recipe %s: %w", recipePath, err)
	}
	var rf recipeFile
	if err := yaml.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("parse recipe %s: %w", recipePath, err)
	}

	manifestDir := filepath.Join(filepath.Dir(recipePath), rf.Manifests)
	entries, err := os.ReadDir(manifestDir)
	if err != nil {
		return nil, fmt.Errorf("read manifests directory %s: %w", manifestDir, err)
	}

	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".yml") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	recipe := &Recipe{App: rf.App, Image: rf.Image, DependsOn: rf.DependsOn, Manifests: []Manifest{}}
	for _, n := range names {
		content, err := os.ReadFile(filepath.Join(manifestDir, n))
		if err != nil {
			return nil, fmt.Errorf("read manifest %s: %w", n, err)
		}
		recipe.Manifests = append(recipe.Manifests, Manifest{Name: n, Content: string(content)})
	}
	return recipe, nil
}
