package main

import (
	"strings"
	"testing"

	"github.com/yeremi777/fund-storage/internal/auth"
)

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := values[k]; return v, ok }
}

func TestSeededAdminIsValid(t *testing.T) {
	admin, err := auth.NewAdmin(adminUsername, adminPassword)
	if err != nil || admin.Username != adminUsername {
		t.Fatalf("admin = %+v, error = %v", admin, err)
	}
}

func TestRunRequiresDatabaseSettings(t *testing.T) {
	if err := run(lookupFrom(nil)); err == nil || !strings.Contains(err.Error(), "DB_HOST") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunFailsWhenTheDatabaseIsUnreachable(t *testing.T) {
	err := run(lookupFrom(map[string]string{"DB_HOST": "127.0.0.1", "DB_PORT": "1", "DB_NAME": "fund_storage", "DB_USERNAME": "postgres", "DB_PASSWORD": "hunter2-secret", "DB_SSLMODE": "disable"}))
	if err == nil || !strings.Contains(err.Error(), "database connection failed") || strings.Contains(err.Error(), "hunter2-secret") || strings.Contains(err.Error(), adminPassword) {
		t.Fatalf("error = %v", err)
	}
}
