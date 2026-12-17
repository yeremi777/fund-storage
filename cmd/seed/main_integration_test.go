//go:build integration

package main

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

func TestRunSeedsTheAdminOnce(t *testing.T) {
	pool, db := dbtest.Migrated(t)
	lookup := lookupFrom(map[string]string{"DB_HOST": db.Host, "DB_PORT": strconv.Itoa(db.Port), "DB_NAME": db.Name, "DB_USERNAME": db.User, "DB_PASSWORD": db.Password, "DB_SSLMODE": db.SSLMode})
	for i := range 2 {
		if err := run(lookup); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var admins int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin' AND username = $1 AND status = 'active'", adminUsername).Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("admins = %d, error = %v", admins, err)
	}
	credential, err := auth.NewRepository(pool).Credentials(ctx, adminUsername)
	if err != nil || credential.User.Role != auth.RoleAdmin {
		t.Fatalf("credential = %+v, error = %v", credential, err)
	}
}

func TestRunRefusesAPendingMigration(t *testing.T) {
	_, db := dbtest.Create(t)
	lookup := lookupFrom(map[string]string{"DB_HOST": db.Host, "DB_PORT": strconv.Itoa(db.Port), "DB_NAME": db.Name, "DB_USERNAME": db.User, "DB_PASSWORD": db.Password, "DB_SSLMODE": db.SSLMode})
	if err := run(lookup); err == nil {
		t.Fatal("seed ran against a database without migrations")
	}
}
