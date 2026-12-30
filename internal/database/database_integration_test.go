//go:build integration

package database

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

func migrationDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func check(t *testing.T, ctx context.Context, pool *pgxpool.Pool, dir string) error {
	t.Helper()
	expected, err := Versions(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	return CheckMigrations(ctx, poolQuery{pool}, expected)
}

func appliedCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	applied, err := appliedVersions(ctx, poolQuery{pool})
	if err != nil {
		t.Fatal(err)
	}
	return len(applied)
}

const first = "-- +goose Up\nCREATE TABLE first_table (id int);\n-- +goose Down\nDROP TABLE first_table;\n"
const second = "-- +goose Up\nCREATE TABLE second_table (id int);\n-- +goose Down\nDROP TABLE second_table;\n"

func TestProductMigrationsMatchFreshDatabase(t *testing.T) {
	pool, _ := dbtest.Migrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := CheckPoolMigrations(ctx, pool); err != nil {
		t.Fatal(err)
	}
}

func TestGooseLifecycle(t *testing.T) {
	pool, db := dbtest.Create(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := migrationDir(t, map[string]string{"20261217000001_first.sql": first, "20261217000002_second.sql": second})
	goose := func(dir, action string) {
		t.Helper()
		if out, err := dbtest.Goose(t, dir, db, action); err != nil {
			t.Fatalf("goose %s: %s: %v", action, out, err)
		}
	}
	if err := check(t, ctx, pool, dir); err == nil || !strings.Contains(err.Error(), "Run make migrate-up") {
		t.Fatalf("fresh check = %v", err)
	}
	goose(dir, "up")
	if err := check(t, ctx, pool, dir); err != nil {
		t.Fatalf("after up = %v", err)
	}
	goose(dir, "up")
	if err := check(t, ctx, pool, dir); err != nil || appliedCount(t, ctx, pool) != 2 {
		t.Fatalf("after repeated up = %v", err)
	}
	older := migrationDir(t, map[string]string{"20261217000001_first.sql": first})
	if err := check(t, ctx, pool, older); err == nil || !strings.Contains(err.Error(), "matching binary") {
		t.Fatalf("older binary check = %v", err)
	}
	goose(dir, "down")
	if err := check(t, ctx, pool, dir); err == nil || !strings.Contains(err.Error(), "Run make migrate-up") {
		t.Fatalf("after down = %v", err)
	}
	if err := check(t, ctx, pool, older); err != nil {
		t.Fatalf("older binary after down = %v", err)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	pool, db := dbtest.Create(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := migrationDir(t, map[string]string{
		"20261217000001_first.sql":  first,
		"20261217000002_broken.sql": "-- +goose Up\nCREATE TABLE broken_table (id int);\nSELECT 1/0;\n-- +goose Down\nDROP TABLE broken_table;\n",
	})
	if out, err := dbtest.Goose(t, dir, db, "up"); err == nil {
		t.Fatalf("broken migration applied: %s", out)
	}
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('broken_table') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatalf("broken_table exists = %v, error = %v", exists, err)
	}
	if appliedCount(t, ctx, pool) != 1 {
		t.Fatal("broken migration was marked applied")
	}
	if err := check(t, ctx, pool, dir); err == nil || !strings.Contains(err.Error(), "Run make migrate-up") {
		t.Fatalf("check = %v", err)
	}
}

func TestAuthSchema(t *testing.T) {
	pool, _ := dbtest.Migrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	insertUser := "INSERT INTO users (username, password_hash, role, name, status, joined_period) VALUES ($1, 'hash', $2, $3, $4, $5::date) RETURNING id"
	var adminID, memberID string
	if err := pool.QueryRow(ctx, insertUser, "admin", "admin", "Admin", "active", nil).Scan(&adminID); err != nil {
		t.Fatalf("admin rejected: %v", err)
	}
	if err := pool.QueryRow(ctx, insertUser, "andi.p", "member", "Andi", "active", "2026-12-01").Scan(&memberID); err != nil {
		t.Fatalf("member rejected: %v", err)
	}
	if err := pool.QueryRow(ctx, insertUser, "pending", "member", "Pending", "pending", nil).Scan(new(string)); err != nil {
		t.Fatalf("pending member rejected: %v", err)
	}
	for _, tc := range []struct {
		name                                    string
		username, role, display, status, joined any
	}{
		{"second admin", "admin2", "admin", "Admin Two", "active", nil},
		{"duplicate username", "andi.p", "member", "Andi Two", "active", "2026-12-01"},
		{"uppercase username", "Budi", "member", "Budi", "active", "2026-12-01"},
		{"short username", "bu", "member", "Budi", "active", "2026-12-01"},
		{"long username", strings.Repeat("u", 31), "member", "Budi", "active", "2026-12-01"},
		{"username with space", "bu di", "member", "Budi", "active", "2026-12-01"},
		{"unknown role", "budi", "owner", "Budi", "active", "2026-12-01"},
		{"unknown status", "budi", "member", "Budi", "banned", "2026-12-01"},
		{"active member without joining month", "budi", "member", "Budi", "active", nil},
		{"inactive member without joining month", "budi", "member", "Budi", "inactive", nil},
		{"pending member with joining month", "budi", "member", "Budi", "pending", "2026-12-01"},
		{"pending admin", "boss", "admin", "Boss", "pending", nil},
		{"admin with joining month", "boss", "admin", "Boss", "active", "2026-12-01"},
		{"joining month not first day", "budi", "member", "Budi", "active", "2026-12-15"},
		{"empty name", "budi", "member", "", "active", "2026-12-01"},
		{"long name", "budi", "member", strings.Repeat("x", 61), "active", "2026-12-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := pool.QueryRow(ctx, insertUser, tc.username, tc.role, tc.display, tc.status, tc.joined).Scan(new(string))
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || (pgErr.Code != "23514" && pgErr.Code != "23505") {
				t.Fatalf("error = %v, want a check or unique violation", err)
			}
		})
	}
	insertSession := "INSERT INTO user_sessions (user_id, token_hash, expires_at) VALUES ($1, $2, now() + interval '7 days')"
	token := make([]byte, 32)
	if _, err := pool.Exec(ctx, insertSession, memberID, token); err != nil {
		t.Fatalf("session rejected: %v", err)
	}
	if _, err := pool.Exec(ctx, insertSession, adminID, token); err == nil {
		t.Fatal("duplicate session token was accepted")
	}
	if _, err := pool.Exec(ctx, insertSession, adminID, make([]byte, 16)); err == nil {
		t.Fatal("short session token hash was accepted")
	}
	if _, err := pool.Exec(ctx, insertSession, "00000000-0000-0000-0000-000000000000", make([]byte, 32)); err == nil {
		t.Fatal("session for unknown user was accepted")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM users WHERE id = $1", memberID); err == nil {
		t.Fatal("user with sessions was deleted")
	}
	if _, err := pool.Exec(ctx, "INSERT INTO user_login_attempts (username, ip_hash, success) VALUES ('andi.p', $1, false)", make([]byte, 32)); err != nil {
		t.Fatalf("login attempt rejected: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO user_login_attempts (username, ip_hash, success) VALUES ('andi.p', $1, false)", make([]byte, 8)); err == nil {
		t.Fatal("short IP hash was accepted")
	}
}

func TestWithdrawalMigrationRoundTrip(t *testing.T) {
	pool, db := dbtest.Migrated(t)
	dir := dbtest.MigrationsDir()
	for _, action := range []string{"down", "down", "up"} {
		if out, err := dbtest.Goose(t, dir, db, action); err != nil {
			t.Fatalf("%s: %s: %v", action, out, err)
		}
	}
	if err := check(t, context.Background(), pool, dir); err != nil {
		t.Fatal(err)
	}
}
