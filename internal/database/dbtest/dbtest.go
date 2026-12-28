//go:build integration

package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/config"
)

const prefix = "test_fund_storage_"

// An empty, uniquely named database that is dropped after the test.
func Create(t *testing.T) (*pgxpool.Pool, config.Database) {
	t.Helper()
	// Integration tests create and drop databases, so never use DATABASE_URL.
	db, err := config.LoadDatabase(func(key string) (string, bool) {
		if key == "DATABASE_URL" {
			return "", false
		}
		return os.LookupEnv(key)
	})
	if err != nil {
		t.Fatal(err)
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	name := prefix + hex.EncodeToString(suffix[:])
	db.Name = "postgres"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, db.DSN())
	if err != nil {
		t.Fatal(err)
	}
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		admin.Close(context.Background())
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := admin.Exec(cleanupCtx, "DROP DATABASE "+identifier+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		admin.Close(cleanupCtx)
	})
	db.Name = name
	pool, err := pgxpool.New(ctx, db.DSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var connectedName string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&connectedName); err != nil {
		t.Fatal(err)
	}
	if connectedName != name || !strings.HasPrefix(connectedName, prefix) {
		t.Fatalf("connected to database %q, expected %q", connectedName, name)
	}
	return pool, db
}

// The absolute path of the product migrations.
func MigrationsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "migrations")
}

// One goose action run against db with the given migrations directory.
func Goose(t *testing.T, dir string, db config.Database, action ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "goose", append([]string{"-dir", dir, "postgres", db.DSN()}, action...)...).CombinedOutput()
}

// A new test database with every product migration applied.
func Migrated(t *testing.T) (*pgxpool.Pool, config.Database) {
	t.Helper()
	pool, db := Create(t)
	if out, err := Goose(t, MigrationsDir(), db, "up"); err != nil {
		t.Fatalf("goose up: %s: %v", out, err)
	}
	return pool, db
}
