//go:build integration

package main

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

func TestRunSeedsTheAdminOnce(t *testing.T) {
	pool, db := dbtest.Migrated(t)
	lookup := lookupFrom(adminEnv(map[string]string{"DB_HOST": db.Host, "DB_PORT": strconv.Itoa(db.Port), "DB_NAME": db.Name, "DB_USERNAME": db.User, "DB_PASSWORD": db.Password, "DB_SSLMODE": db.SSLMode, "ADMIN_USERNAME": "owner"}))
	for i, names := range [][]string{nil, {"admin"}} {
		if err := run(lookup, names); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var admins int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin' AND username = $1 AND status = 'active'", "owner").Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("admins = %d, error = %v", admins, err)
	}
	credential, err := auth.NewRepository(pool).Credentials(ctx, "owner")
	if err != nil || credential.User.Role != auth.RoleAdmin {
		t.Fatalf("credential = %+v, error = %v", credential, err)
	}
	handler := httpx.Handler(nil, nil, auth.NewHandler(auth.NewRepository(pool), []byte("test-secret")).Register)
	for password, want := range map[string]int{testPassword: 200, "wrong horse": 401} {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"owner","password":"`+password+`"}`))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("sign-in with %q = %d %s, want %d", password, w.Code, w.Body.String(), want)
		}
	}
}

func TestAdminSeedReportsWhatItDid(t *testing.T) {
	pool, _ := dbtest.Migrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prepared, err := prepareAdmin(lookupFrom(adminEnv(nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"admin created", "admin already exists"} {
		if got, err := prepared(ctx, pool); err != nil || got != want {
			t.Fatalf("prepared admin seed = %q, error = %v, want %q", got, err, want)
		}
	}
}

func TestRunRefusesAPendingMigration(t *testing.T) {
	_, db := dbtest.Create(t)
	lookup := lookupFrom(adminEnv(map[string]string{"DB_HOST": db.Host, "DB_PORT": strconv.Itoa(db.Port), "DB_NAME": db.Name, "DB_USERNAME": db.User, "DB_PASSWORD": db.Password, "DB_SSLMODE": db.SSLMode, "ADMIN_USERNAME": "owner"}))
	if err := run(lookup, nil); err == nil || !strings.Contains(err.Error(), "Run make migrate-up") {
		t.Fatalf("error = %v", err)
	}
}
