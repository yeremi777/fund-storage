package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fund-storage-api")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "api")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func runAPI(t *testing.T, env ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = append([]string{}, env...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("api did not exit: %s", out)
	}
	return string(out), err
}

func TestStartupFailsWithoutConfiguration(t *testing.T) {
	out, err := runAPI(t)
	if err == nil || !strings.Contains(out, "DB_HOST") || strings.Contains(out, "api listening") {
		t.Fatalf("err = %v, output = %s", err, out)
	}
}

func TestStartupFailsWithoutJWTSecret(t *testing.T) {
	for name, secret := range map[string][]string{"absent": nil, "empty": {"JWT_SECRET="}} {
		t.Run(name, func(t *testing.T) {
			out, err := runAPI(t, append([]string{"DB_HOST=127.0.0.1", "DB_PORT=1", "DB_NAME=fund_storage", "DB_USERNAME=postgres", "DB_SSLMODE=disable"}, secret...)...)
			if err == nil || !strings.Contains(out, "JWT_SECRET") || strings.Contains(out, "api listening") {
				t.Fatalf("err = %v, output = %s", err, out)
			}
		})
	}
}

func TestStartupFailsWhenDatabaseIsUnreachable(t *testing.T) {
	out, err := runAPI(t, "DB_HOST=127.0.0.1", "DB_PORT=1", "DB_NAME=fund_storage", "DB_USERNAME=postgres", "DB_PASSWORD=hunter2-secret", "DB_SSLMODE=disable", "JWT_SECRET="+strings.Repeat("j", 32))
	if err == nil || !strings.Contains(out, "database connection failed") || strings.Contains(out, "hunter2-secret") || strings.Contains(out, "api listening") {
		t.Fatalf("err = %v, output = %s", err, out)
	}
}
