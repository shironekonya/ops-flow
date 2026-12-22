// Command migrate applies OpsFlow's SQL migrations.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"opsflow/internal/config"
	"opsflow/internal/database"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "opsflow-migrate:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", config.Path(), "path to YAML configuration file")
	migrationsDir := flag.String("dir", "migrations", "path to migrations directory")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if cfg.Database.DSN == "" {
		return errors.New("database.dsn is empty; set config file or OPSFLOW_DATABASE_DSN")
	}

	db, err := database.Open(database.Config{
		DSN:             cfg.Database.DSN,
		MaxOpenConns:    cfg.Database.MaxOpenConns,
		MaxIdleConns:    cfg.Database.MaxIdleConns,
		ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetimeSeconds) * time.Second,
		PingTimeout:     5 * time.Second,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := database.Close(db); closeErr != nil {
			fmt.Fprintln(os.Stderr, "opsflow-migrate: close database:", closeErr)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := database.ApplyMigrations(ctx, db, *migrationsDir); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}
