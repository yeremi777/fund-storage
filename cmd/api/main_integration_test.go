//go:build integration

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/config"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

func apiEnv(db config.Database, port int) []string {
	return []string{"DB_HOST=" + db.Host, "DB_PORT=" + strconv.Itoa(db.Port), "DB_NAME=" + db.Name, "DB_USERNAME=" + db.User, "DB_PASSWORD=" + db.Password, "DB_SSLMODE=" + db.SSLMode, "APP_PORT=" + strconv.Itoa(port), "JWT_SECRET=" + strings.Repeat("j", 32)}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestServeHealthAndShutDownOnSIGTERM(t *testing.T) {
	_, db := dbtest.Migrated(t)
	port := freePort(t)
	var out bytes.Buffer
	cmd := exec.Command(binary)
	cmd.Env = apiEnv(db, port)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || string(body) != "{\"status\":\"ok\"}\n" {
				t.Fatalf("health = %d %s", resp.StatusCode, body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("api never became healthy: %s", out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	for _, probe := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"GET", "/", "", 200, "Hello World"},
		{"GET", "/docs/openapi.yaml", "", 200, "openapi: 3.1.0"},
		{"GET", "/api/v1/me", "", 401, "UNAUTHENTICATED"},
		{"POST", "/api/v1/auth/login", "{", 400, "MALFORMED_JSON"},
	} {
		req, err := http.NewRequest(probe.method, base+probe.path, strings.NewReader(probe.body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != probe.status || !strings.Contains(string(body), probe.contains) {
			t.Fatalf("%s %s = %d %s", probe.method, probe.path, resp.StatusCode, body)
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil || !strings.Contains(out.String(), "api stopped") {
			t.Fatalf("exit = %v, output = %s", err, out.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("api did not stop within the drain deadline")
	}
}

func startAPI(t *testing.T, db config.Database) (*bytes.Buffer, func()) {
	t.Helper()
	port := freePort(t)
	var out bytes.Buffer
	cmd := exec.Command(binary)
	cmd.Env = apiEnv(db, port)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"); err == nil {
			resp.Body.Close()
			return &out, stop
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("api never became healthy: %s", out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestStartupWarnsWhenNoAdminExists(t *testing.T) {
	_, db := dbtest.Migrated(t)
	out, stop := startAPI(t, db)
	stop()
	if !strings.Contains(out.String(), "no admin exists") || !strings.Contains(out.String(), "make seed name=admin") {
		t.Fatalf("output = %s", out.String())
	}
}

func TestStartupIsQuietWhenTheAdminExists(t *testing.T) {
	pool, db := dbtest.Migrated(t)
	admin, err := auth.NewAdmin("admin", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.NewRepository(pool).SeedAdmin(context.Background(), admin); err != nil {
		t.Fatal(err)
	}
	out, stop := startAPI(t, db)
	stop()
	if strings.Contains(out.String(), "no admin exists") {
		t.Fatalf("output = %s", out.String())
	}
}

func TestStartupFailsWhenPortIsOccupied(t *testing.T) {
	_, db := dbtest.Migrated(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = apiEnv(db, l.Addr().(*net.TCPAddr).Port)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "bind API") || strings.Contains(string(out), "api listening") {
		t.Fatalf("err = %v, output = %s", err, out)
	}
}

func TestStartupRefusesPendingMigrations(t *testing.T) {
	_, db := dbtest.Create(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = apiEnv(db, freePort(t))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Run make migrate-up") || strings.Contains(string(out), "api listening") {
		t.Fatalf("err = %v, output = %s", err, out)
	}
}
