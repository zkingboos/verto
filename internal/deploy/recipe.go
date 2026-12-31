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

// Manifest é um arquivo YAML de kubectl puro pronto pra apply.
type Manifest struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Recipe é o deploy.yaml resolvido: metadados + manifests do diretório.
type Recipe struct {
	App       string     `json:"app"`
	Image     string     `json:"image"`
	Manifests []Manifest `json:"manifests"`
}

// RecipeSource carrega a receita de um app. Em dev é o disco (file://);
// em produção seria a Contents API do GitHub (repo + path, sem clone).
type RecipeSource interface {
	Load(ctx context.Context, repo, path string) (*Recipe, error)
}

type recipeFile struct {
	App       string `yaml:"app"`
	Image     string `yaml:"image"`
	Manifests string `yaml:"manifests"`
}

// FileSource lê receitas do disco. Root é a base; o recipe_path é relativo a
// ela e o diretório de manifests é relativo ao arquivo da receita.
type FileSource struct{ Root string }

func (f FileSource) Load(_ context.Context, _, path string) (*Recipe, error) {
	recipePath := filepath.Join(f.Root, path)
	data, err := os.ReadFile(recipePath)
	if err != nil {
		return nil, fmt.Errorf("ler receita %s: %w", recipePath, err)
	}
	var rf recipeFile
	if err := yaml.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("parse receita %s: %w", recipePath, err)
	}

	manifestDir := filepath.Join(filepath.Dir(recipePath), rf.Manifests)
	entries, err := os.ReadDir(manifestDir)
	if err != nil {
		return nil, fmt.Errorf("ler diretório de manifests %s: %w", manifestDir, err)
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

	recipe := &Recipe{App: rf.App, Image: rf.Image, Manifests: []Manifest{}}
	for _, n := range names {
		content, err := os.ReadFile(filepath.Join(manifestDir, n))
		if err != nil {
			return nil, fmt.Errorf("ler manifest %s: %w", n, err)
		}
		recipe.Manifests = append(recipe.Manifests, Manifest{Name: n, Content: string(content)})
	}
	return recipe, nil
}
