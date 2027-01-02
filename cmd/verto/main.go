// Command verto is the single binary: `serve` (central), `agent` (per cluster)
// and `migrate` (schema). Example data does NOT live in the binary — seeding
// is a test fixture (see internal/api/deploy_flow_test.go).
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

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zkingboos/verto/internal/agent"
	"github.com/zkingboos/verto/internal/api"
	"github.com/zkingboos/verto/internal/backup"
	"github.com/zkingboos/verto/internal/config"
	"github.com/zkingboos/verto/internal/deploy"
	"github.com/zkingboos/verto/internal/instance"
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
			log.Println("migrations applied")
		}
	default:
		fmt.Fprintf(os.Stderr, "usage: verto [serve|agent|migrate]\n")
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
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	q := store.New(pool)
	if conflicts, err := q.ListNamespaceConflicts(ctx); err != nil {
		log.Printf("namespace ownership: listing conflicts: %v", err)
	} else {
		for _, c := range conflicts {
			log.Printf("namespace ownership conflict: environment %s/%s/%s uses namespace %q on cluster %q owned by workspace %q; deploys of this environment are refused until it moves to another namespace",
				c.WorkspaceName, c.AppName, c.EnvironmentName, c.Namespace, c.Cluster, c.OwnerWorkspaceName)
		}
	}
	svc := deploy.NewService(q)
	recipes, err := instance.NewRecipeSource(q, cfg)
	if err != nil {
		return fmt.Errorf("recipe source: %w", err)
	}
	backups := backup.NewService(ctx, pool, backup.Options{MaxUploadBytes: cfg.BackupMaxUploadMB << 20})
	srv := api.NewServer(cfg, svc, q, recipes).WithBackups(backups)

	httpServer := &http.Server{
		Addr:         cfg.Addr,
		Handler:      srv.Routes(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 90 * time.Second, // > PollHold, so long-poll has room to breathe
	}

	if err := srv.AnnounceSetup(ctx); err != nil {
		return fmt.Errorf("instance setup: %w", err)
	}
	go srv.RunMaintenance(ctx)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	backups.Start()

	log.Printf("verto central listening on %s (recipe_root=%s)", cfg.Addr, cfg.RecipeRoot)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	backups.Wait() // ctx is done: in-flight runs are recorded as failed
	return nil
}
