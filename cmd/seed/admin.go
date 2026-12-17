package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/auth"
)

const (
	adminUsername = "admin"
	adminPassword = "admin12345"
)

func seedAdmin(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	admin, err := auth.NewAdmin(adminUsername, adminPassword)
	if err != nil {
		return "", err
	}
	created, err := auth.NewRepository(pool).SeedAdmin(ctx, admin)
	if err != nil {
		return "", err
	}
	if created {
		return "admin created", nil
	}
	return "admin already exists", nil
}
