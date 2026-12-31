// Command verto é o binário único: `serve` (central), `agent` (por cluster),
// `migrate` (schema) e `seed` (dados de dev).
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zkingboos/verto/internal/agent"
	"github.com/zkingboos/verto/internal/api"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg := config.Load()

	var err error
	switch cmd {
	case "serve":
		err = serve(ctx, cfg)
	case "agent":
		err = agent.New(cfg).Run(ctx)
	case "migrate":
		err = api.Migrate(ctx, cfg.DatabaseURL)
		if err == nil {
			log.Println("migrations aplicadas")
		}
	case "seed":
		err = seed(ctx, cfg)
	default:
		fmt.Fprintf(os.Stderr, "uso: verto [serve|agent|migrate|seed]\n")
		os.Exit(2)
	}

	if err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, cfg config.Config) error {
	if err := api.Migrate(ctx, cfg.DatabaseURL); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("conectar banco: %w", err)
	}
	defer pool.Close()

	q := store.New(pool)
	svc := deploy.NewService(q)
	recipes := deploy.FileSource{Root: cfg.RecipeRoot}
	srv := api.NewServer(cfg, svc, q, recipes)

	httpServer := &http.Server{
		Addr:         cfg.Addr,
		Handler:      srv.Routes(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 90 * time.Second, // > PollHold, pro long-poll respirar
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("verto central em %s (recipe_root=%s)", cfg.Addr, cfg.RecipeRoot)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// seed cria um workspace/app/ambientes/tokens de exemplo pra dev local.
func seed(ctx context.Context, cfg config.Config) error {
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	q := store.New(pool)

	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		Name:       "empresa-a",
		Cluster:    "cluster01",
		BaseDomain: "*.empresa-a.acme.example.com",
	})
	if err != nil {
		return fmt.Errorf("criar workspace (já existe?): %w", err)
	}

	app, err := q.CreateApp(ctx, store.CreateAppParams{
		WorkspaceID: ws.ID,
		Name:        "backend",
		Repo:        "example/backend",
		RecipePath:  "deploy.yaml",
		Image:       "registry.example.com/acme/backend",
	})
	if err != nil {
		return fmt.Errorf("criar app: %w", err)
	}

	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "staging", Namespace: "empresa-a-staging", Mode: "auto",
	}); err != nil {
		return fmt.Errorf("criar staging: %w", err)
	}
	if _, err := q.CreateEnvironment(ctx, store.CreateEnvironmentParams{
		AppID: app.ID, Name: "producao", Namespace: "empresa-a-producao", Mode: "manual",
	}); err != nil {
		return fmt.Errorf("criar producao: %w", err)
	}

	deployPlain, deployHash, err := deploy.NewToken()
	if err != nil {
		return err
	}
	// environment_id zero => token vale pra todos os ambientes do app.
	if _, err := q.CreateDeployToken(ctx, store.CreateDeployTokenParams{
		AppID: app.ID, TokenHash: deployHash, EnvironmentID: pgtype.UUID{},
	}); err != nil {
		return fmt.Errorf("criar deploy token: %w", err)
	}

	agentPlain, agentHash, err := deploy.NewToken()
	if err != nil {
		return err
	}
	version := "v0.0.0"
	if _, err := q.UpsertAgent(ctx, store.UpsertAgentParams{
		Cluster: "cluster01", AgentTokenHash: agentHash, Version: &version,
	}); err != nil {
		return fmt.Errorf("criar agent: %w", err)
	}

	fmt.Println("=== seed criado (dev) ===")
	fmt.Println("workspace : empresa-a  (cluster01)")
	fmt.Println("app       : backend")
	fmt.Println("ambientes : staging (auto), producao (manual)")
	fmt.Println()
	fmt.Println("VERTO_DEPLOY_TOKEN=" + deployPlain)
	fmt.Println("VERTO_AGENT_TOKEN=" + agentPlain)
	fmt.Println()
	fmt.Println("deploy token -> POST /api/deploy | agent token -> verto agent")
	return nil
}
