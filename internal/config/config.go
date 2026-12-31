// Package config centraliza a configuração vinda do ambiente.
package config

import (
	"os"
	"strconv"
	"time"
)

type Config struct {
	// central (verto serve)
	Addr        string
	DatabaseURL string

	// agent (verto agent)
	CentralURL string
	Cluster    string
	AgentToken string
	DryRun     bool

	// fonte de receita em dev (file://). Em prod seria a Contents API do GitHub.
	RecipeRoot string

	// quanto tempo o agent segura uma requisição de poll sem job (long-poll).
	PollHold time.Duration
}

func Load() Config {
	return Config{
		Addr:        getenv("VERTO_ADDR", ":8080"),
		DatabaseURL: getenv("VERTO_DATABASE_URL", "postgres://verto:verto@localhost:5432/verto?sslmode=disable"),
		CentralURL:  getenv("VERTO_CENTRAL_URL", "http://localhost:8080"),
		Cluster:     getenv("VERTO_CLUSTER", "cluster01"),
		AgentToken:  getenv("VERTO_AGENT_TOKEN", ""),
		DryRun:      getenvBool("VERTO_AGENT_DRY_RUN", false),
		RecipeRoot:  getenv("VERTO_RECIPE_ROOT", "deploy/example"),
		PollHold:    25 * time.Second,
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return def
		}
		return b
	}
	return def
}
