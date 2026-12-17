package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/config"
	"github.com/yeremi777/fund-storage/internal/database"
)

const (
	adminUsername = "admin"
	adminPassword = "admin12345"
)

func main() {
	if err := run(os.LookupEnv); err != nil {
		slog.Error("seed failed", "reason", err)
		os.Exit(1)
	}
}

func run(lookup func(string) (string, bool)) error {
	db, err := config.LoadDatabase(lookup)
	if err != nil {
		return err
	}
	admin, err := auth.NewAdmin(adminUsername, adminPassword)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, db.DSN())
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := database.CheckPoolMigrations(ctx, pool); err != nil {
		return err
	}
	created, err := auth.NewRepository(pool).SeedAdmin(ctx, admin)
	if err != nil {
		return err
	}
	slog.Info("admin seeded", "username", admin.Username, "created", created)
	return nil
}
