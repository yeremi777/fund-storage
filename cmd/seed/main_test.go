package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := values[k]; return v, ok }
}

const testPassword = "correct horse"

func adminEnv(overrides map[string]string) map[string]string {
	env := map[string]string{"ADMIN_USERNAME": "admin", "ADMIN_PASSWORD": testPassword}
	for k, v := range overrides {
		env[k] = v
	}
	return env
}

func TestPrepareAdmin(t *testing.T) {
	prepared, err := prepareAdmin(lookupFrom(adminEnv(nil)))
	if err != nil || prepared == nil {
		t.Fatalf("valid settings: prepared = %v, error = %v", prepared != nil, err)
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"username absent":  {map[string]string{"ADMIN_PASSWORD": testPassword}, "ADMIN_USERNAME is not set"},
		"username empty":   {adminEnv(map[string]string{"ADMIN_USERNAME": ""}), "ADMIN_USERNAME is not set"},
		"username invalid": {adminEnv(map[string]string{"ADMIN_USERNAME": "ad min"}), "ADMIN_USERNAME must be"},
		"password absent":  {map[string]string{"ADMIN_USERNAME": "admin"}, "ADMIN_PASSWORD is not set"},
		"password empty":   {adminEnv(map[string]string{"ADMIN_PASSWORD": ""}), "ADMIN_PASSWORD is not set"},
		"password short":   {adminEnv(map[string]string{"ADMIN_PASSWORD": "short"}), "ADMIN_PASSWORD must be"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := prepareAdmin(lookupFrom(tc.env))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v", err)
			}
			if password := tc.env["ADMIN_PASSWORD"]; password != "" && strings.Contains(err.Error(), password) {
				t.Fatalf("error contains the password: %v", err)
			}
		})
	}
}

func withSeeds(t *testing.T, names ...string) {
	t.Helper()
	previous := seeds
	t.Cleanup(func() { seeds = previous })
	seeds = nil
	for _, name := range names {
		seeds = append(seeds, seed{name: name})
	}
}

func selectedNames(t *testing.T, names []string) string {
	t.Helper()
	selected, err := selectSeeds(names)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range selected {
		got = append(got, s.name)
	}
	return strings.Join(got, ",")
}

func TestSelectSeeds(t *testing.T) {
	withSeeds(t, "admin", "members", "settings")
	for name, tc := range map[string]struct {
		names []string
		want  string
	}{
		"all when none are named": {nil, "admin,members,settings"},
		"one":                     {[]string{"members"}, "members"},
		"in the order requested":  {[]string{"settings", "admin"}, "settings,admin"},
		"duplicates run once":     {[]string{"admin", "admin", "members"}, "admin,members"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := selectedNames(t, tc.names); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
	if _, err := selectSeeds([]string{"admin", "nope"}); err == nil || !strings.Contains(err.Error(), `unknown seed "nope"`) || !strings.Contains(err.Error(), "admin, members, settings") {
		t.Fatalf("error = %v", err)
	}
}

func TestBinaryPassesNamesToTheRun(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "seed")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %s", out)
	}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"unknown seed":     {[]string{"--name", "nope"}, "unknown seed"},
		"positional":       {[]string{"admin"}, "use --name <seed>"},
		"unknown flag":     {[]string{"--only", "admin"}, "use --name <seed>"},
		"missing value":    {[]string{"--name"}, "use --name <seed>"},
		"help":             {[]string{"--help"}, "use --name <seed>"},
		"known without db": {[]string{"--name", "admin"}, "DB_HOST"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(binary, tc.args...)
			cmd.Env = []string{}
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("err = %v, output = %s", err, out)
			}
		})
	}
}

func TestRunRejectsAnUnknownSeedBeforeConnecting(t *testing.T) {
	err := run(lookupFrom(nil), []string{"nope"})
	if err == nil || !strings.Contains(err.Error(), `unknown seed "nope"`) || !strings.Contains(err.Error(), "admin") || strings.Contains(err.Error(), "DB_HOST") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunRejectsInvalidAdminSettingsBeforeConnecting(t *testing.T) {
	database := map[string]string{"DB_HOST": "127.0.0.1", "DB_PORT": "1", "DB_NAME": "fund_storage", "DB_USERNAME": "postgres", "DB_SSLMODE": "disable"}
	err := run(lookupFrom(database), nil)
	if err == nil || !strings.Contains(err.Error(), "ADMIN_USERNAME is not set") {
		t.Fatalf("error = %v", err)
	}
	database["ADMIN_USERNAME"] = "admin"
	if err := run(lookupFrom(database), []string{"admin"}); err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD is not set") {
		t.Fatalf("error = %v", err)
	}
	database["ADMIN_PASSWORD"] = "short"
	if err := run(lookupFrom(database), nil); err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD must be") || strings.Contains(err.Error(), "database connection failed") {
		t.Fatalf("error = %v", err)
	}
}

func TestPrepareAllPreparesEverySeedInOrder(t *testing.T) {
	var calls []string
	fake := func(name string, err error) seed {
		return seed{name: name, prepare: func(func(string) (string, bool)) (runner, error) {
			calls = append(calls, name)
			if err != nil {
				return nil, err
			}
			return func(context.Context, *pgxpool.Pool) (string, error) { return name, nil }, nil
		}}
	}
	runners, err := prepareAll([]seed{fake("a", nil), fake("b", nil), fake("c", nil)}, lookupFrom(nil))
	if err != nil || len(runners) != 3 || strings.Join(calls, ",") != "a,b,c" {
		t.Fatalf("runners = %d, calls = %v, error = %v", len(runners), calls, err)
	}
	for i, want := range []string{"a", "b", "c"} {
		if got, _ := runners[i](context.Background(), nil); got != want {
			t.Fatalf("runner %d = %s, want %s", i, got, want)
		}
	}
	calls = nil
	_, err = prepareAll([]seed{fake("a", nil), fake("b", errors.New("b is not configured")), fake("c", nil)}, lookupFrom(nil))
	if err == nil || !strings.Contains(err.Error(), "seed b: b is not configured") || strings.Join(calls, ",") != "a,b" {
		t.Fatalf("calls = %v, error = %v", calls, err)
	}
}

func TestRunRequiresDatabaseSettings(t *testing.T) {
	if err := run(lookupFrom(nil), nil); err == nil || !strings.Contains(err.Error(), "DB_HOST") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunFailsWhenTheDatabaseIsUnreachable(t *testing.T) {
	err := run(lookupFrom(map[string]string{"DB_HOST": "127.0.0.1", "DB_PORT": "1", "DB_NAME": "fund_storage", "DB_USERNAME": "postgres", "DB_PASSWORD": "hunter2-secret", "DB_SSLMODE": "disable", "ADMIN_USERNAME": "admin", "ADMIN_PASSWORD": testPassword}), nil)
	if err == nil || !strings.Contains(err.Error(), "database connection failed") || strings.Contains(err.Error(), "hunter2-secret") || strings.Contains(err.Error(), testPassword) {
		t.Fatalf("error = %v", err)
	}
}

func TestParseNames(t *testing.T) {
	for name, tc := range map[string]struct {
		args    []string
		want    []string
		wantErr bool
	}{
		"none":               {nil, nil, false},
		"one":                {[]string{"--name", "admin"}, []string{"admin"}, false},
		"equals form":        {[]string{"--name=admin"}, []string{"admin"}, false},
		"single dash":        {[]string{"-name", "admin"}, []string{"admin"}, false},
		"repeated":           {[]string{"--name", "admin", "--name", "other"}, []string{"admin", "other"}, false},
		"positional":         {[]string{"admin"}, nil, true},
		"unknown flag":       {[]string{"--only", "admin"}, nil, true},
		"missing value":      {[]string{"--name"}, nil, true},
		"empty value":        {[]string{"--name", ""}, nil, true},
		"positional trailer": {[]string{"--name", "admin", "extra"}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseNames(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parsed %v", got)
				}
				return
			}
			if err != nil || strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got = %v, error = %v", got, err)
			}
		})
	}
}
