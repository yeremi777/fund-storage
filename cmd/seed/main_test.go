package main

import (
	"os/exec"
	"path/filepath"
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

func TestRunRequiresDatabaseSettings(t *testing.T) {
	if err := run(lookupFrom(nil), nil); err == nil || !strings.Contains(err.Error(), "DB_HOST") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunFailsWhenTheDatabaseIsUnreachable(t *testing.T) {
	err := run(lookupFrom(map[string]string{"DB_HOST": "127.0.0.1", "DB_PORT": "1", "DB_NAME": "fund_storage", "DB_USERNAME": "postgres", "DB_PASSWORD": "hunter2-secret", "DB_SSLMODE": "disable"}), nil)
	if err == nil || !strings.Contains(err.Error(), "database connection failed") || strings.Contains(err.Error(), "hunter2-secret") || strings.Contains(err.Error(), adminPassword) {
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
