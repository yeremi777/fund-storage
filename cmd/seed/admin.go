package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/auth"
)

func prepareAdmin(lookup func(string) (string, bool)) (runner, error) {
	username, _ := lookup("ADMIN_USERNAME")
	password, _ := lookup("ADMIN_PASSWORD")
	if username == "" {
		return nil, errors.New("ADMIN_USERNAME is not set")
	}
	if password == "" {
		return nil, errors.New("ADMIN_PASSWORD is not set")
	}
	admin, err := auth.NewAdmin(username, password)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, pool *pgxpool.Pool) (string, error) {
		created, err := auth.NewRepository(pool).SeedAdmin(ctx, admin)
		if err != nil {
			return "", err
		}
		if created {
			return "admin created", nil
		}
		return "admin already exists", nil
	}, nil
}
