package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func env(overrides map[string]*string) func(string) (string, bool) {
	base := map[string]string{"DB_HOST": "127.0.0.1", "DB_PORT": "5432", "DB_NAME": "fund_storage", "DB_USERNAME": "postgres", "DB_SSLMODE": "disable", "JWT_SECRET": strings.Repeat("s", 32)}
	return func(k string) (string, bool) {
		if v, ok := overrides[k]; ok {
			if v == nil {
				return "", false
			}
			return *v, true
		}
		v, ok := base[k]
		return v, ok
	}
}

func ptr(s string) *string { return &s }

func TestMakeMigrateStatusUsesQuotedDatabaseURL(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	makefile := filepath.Join(filepath.Dir(file), "..", "..", "Makefile")
	dir := t.TempDir()
	url := "postgresql://db_user:p$word@example.invalid/fund?sslmode=require"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DATABASE_URL=\""+url+"\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(dir, "connection-argument")
	stub := "#!/bin/sh\nprintf '%s' \"$4\" > \"$GOOSE_CAPTURE\"\n"
	if err := os.WriteFile(filepath.Join(dir, "goose"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", "-s", "-f", makefile, "migrate-status")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "GOOSE_CAPTURE=" + capture}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make migrate-status: %v: %s", err, out)
	}
	got, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != url {
		t.Fatalf("goose connection argument = %q, want %q", got, url)
	}
}

func TestLoadDefaults(t *testing.T) {
	got, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Database{Host: "127.0.0.1", Port: 5432, Name: "fund_storage", User: "postgres", SSLMode: "disable"}
	if got.Port != 8080 || got.BindHost != "127.0.0.1" || got.Database != want || string(got.JWTSecret) != strings.Repeat("s", 32) {
		t.Fatalf("got = %+v", got)
	}
}

func TestPlatformPort(t *testing.T) {
	got, err := Load(env(map[string]*string{"APP_PORT": ptr("9090"), "PORT": ptr("4321")}))
	if err != nil || got.Port != 4321 || got.BindHost != "0.0.0.0" {
		t.Fatalf("port = %d, bind host = %q, error = %v", got.Port, got.BindHost, err)
	}
}

func TestDatabaseURLWhenDBFieldsAreIncomplete(t *testing.T) {
	url := "postgresql://db_user:secret@example.com/fund?sslmode=require"
	got, err := LoadDatabase(env(map[string]*string{"DATABASE_URL": ptr(url), "DB_HOST": nil}))
	if err != nil || got.DSN() != url {
		t.Fatalf("database URL was not selected: %v", err)
	}
}

func TestDBFieldsTakePrecedenceOverDatabaseURL(t *testing.T) {
	url := "postgresql://db_user:secret@example.com/fund?sslmode=require"
	got, err := LoadDatabase(env(map[string]*string{"DATABASE_URL": ptr(url)}))
	if err != nil || got.Host != "127.0.0.1" || got.URL != "" {
		t.Fatalf("database fields were not selected: %v", err)
	}
}

func TestAppPort(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{{"9090", 9090}, {"1", 1}, {"65535", 65535}, {"", 0}, {"0", 0}, {"65536", 0}, {"abc", 0}, {" 80", 0}} {
		t.Run(tc.value, func(t *testing.T) {
			got, err := Load(env(map[string]*string{"APP_PORT": ptr(tc.value)}))
			if tc.want == 0 {
				if err == nil || !strings.Contains(err.Error(), "APP_PORT") {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil || got.Port != tc.want {
				t.Fatalf("port = %d, error = %v", got.Port, err)
			}
		})
	}
}

func TestRequiredDatabaseSettings(t *testing.T) {
	for _, key := range []string{"DB_HOST", "DB_PORT", "DB_NAME", "DB_USERNAME", "DB_SSLMODE"} {
		for name, value := range map[string]*string{"absent": nil, "empty": ptr("")} {
			t.Run(key+" "+name, func(t *testing.T) {
				_, err := Load(env(map[string]*string{key: value}))
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("error = %v", err)
				}
			})
		}
	}
}

func TestDatabasePortIsNotEchoed(t *testing.T) {
	for _, value := range []string{"s3cret", "0", "70000"} {
		_, err := Load(env(map[string]*string{"DB_PORT": ptr(value)}))
		if err == nil || !strings.Contains(err.Error(), "DB_PORT") || strings.Contains(err.Error(), value) {
			t.Fatalf("value %q: error = %v", value, err)
		}
	}
}

func TestPasswordIsOptional(t *testing.T) {
	for name, value := range map[string]*string{"absent": nil, "empty": ptr("")} {
		t.Run(name, func(t *testing.T) {
			got, err := Load(env(map[string]*string{"DB_PASSWORD": value}))
			if err != nil || got.Database.Password != "" {
				t.Fatalf("got = %+v, error = %v", got, err)
			}
		})
	}
}

func TestDSNPreservesSpecialCharacters(t *testing.T) {
	password := `p a'ss\word`
	got, err := Load(env(map[string]*string{"DB_PASSWORD": ptr(password), "DB_NAME": ptr("fund's db")}))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := pgconn.ParseConfig(got.Database.DSN())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Password != password || parsed.Database != "fund's db" || parsed.Host != "127.0.0.1" || parsed.Port != 5432 || parsed.User != "postgres" {
		t.Fatalf("parsed = %+v", parsed)
	}
}

func TestJWTSecret(t *testing.T) {
	secret := strings.Repeat("s", 32)
	for _, tc := range []struct {
		name  string
		value *string
		valid bool
	}{
		{"valid", ptr(secret), true},
		{"plain string", ptr("not-a-real-secret"), true},
		{"one character", ptr("x"), true},
		{"absent", nil, false},
		{"empty", ptr(""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Load(env(map[string]*string{"JWT_SECRET": tc.value}))
			if tc.valid {
				if err != nil || string(got.JWTSecret) != *tc.value {
					t.Fatalf("got = %q, error = %v", got.JWTSecret, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "JWT_SECRET") || (tc.value != nil && *tc.value != "" && strings.Contains(err.Error(), *tc.value)) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestLoadDatabaseNeedsNoSecret(t *testing.T) {
	got, err := LoadDatabase(env(map[string]*string{"JWT_SECRET": nil}))
	if err != nil || got.Name != "fund_storage" {
		t.Fatalf("got = %+v, error = %v", got, err)
	}
}
