package api

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	migrations "github.com/zkingboos/verto/db/migrations"
)

// Migrate roda as migrations goose (embutidas no binário) contra o banco.
// Nota HA: o advisory lock entre réplicas da central fica pra fase de produção;
// aqui um único processo sobe o schema no boot.
func Migrate(_ context.Context, databaseURL string) error {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("abrir banco: %w", err)
	}
	defer db.Close()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("dialect postgres: %w", err)
	}
	if err := goose.Up(db, "."); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	return nil
}
