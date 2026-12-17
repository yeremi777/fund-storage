package database

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"
)

type row struct {
	version int64
	applied bool
}

type rows struct {
	values []row
	index  int
}

func (r *rows) Next() bool { r.index++; return r.index <= len(r.values) }
func (r *rows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.values[r.index-1].version
	*dest[1].(*bool) = r.values[r.index-1].applied
	return nil
}
func (r *rows) Err() error { return nil }
func (r *rows) Close()     {}

type fakeQuery struct {
	r   *rows
	err error
}

func (f fakeQuery) Query(context.Context, string, ...any) (Rows, error) { return f.r, f.err }

func TestVersions(t *testing.T) {
	got, err := Versions(fstest.MapFS{
		"20261217000000_create_members.sql":  {},
		"20261218000000_create_deposits.sql": {},
		".gitkeep":                           {},
		"notes.txt":                          {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []int64{20261217000000, 20261218000000}) {
		t.Fatalf("versions = %v", keys)
	}
	for name, files := range map[string]fstest.MapFS{
		"no prefix":  {"create.sql": {}},
		"no name":    {"20261217000000.sql": {}},
		"zero":       {"0_init.sql": {}},
		"negative":   {"-1_init.sql": {}},
		"duplicated": {"20261217000000_a.sql": {}, "20261217000000_b.sql": {}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Versions(files); err == nil {
				t.Fatal("invalid migration file name was accepted")
			}
		})
	}
}

func TestEmbeddedVersionsParse(t *testing.T) {
	if _, err := Versions(Migrations()); err != nil {
		t.Fatal(err)
	}
}

func TestCheckMigrations(t *testing.T) {
	const first, second, unknown = 20261217000000, 20261218000000, 20261219000000
	both := map[int64]struct{}{first: {}, second: {}}
	none := map[int64]struct{}{}
	for _, tc := range []struct {
		name     string
		expected map[int64]struct{}
		r        *rows
		err      error
		want     string
	}{
		{"fresh without migrations", none, nil, &pgconn.PgError{Code: "42P01"}, ""},
		{"fresh with migrations", both, nil, &pgconn.PgError{Code: "42P01"}, "Run make migrate-up"},
		{"query failure", both, nil, errors.New("password=secret"), "schema compatibility check failed"},
		{"version table only", none, &rows{values: []row{{0, true}}}, nil, ""},
		{"pending", both, &rows{values: []row{{0, true}, {first, true}}}, nil, "Run make migrate-up"},
		{"applied", both, &rows{values: []row{{0, true}, {first, true}, {second, true}}}, nil, ""},
		{"reverted", both, &rows{values: []row{{first, true}, {second, true}, {second, false}}}, nil, "Run make migrate-up"},
		{"reapplied", both, &rows{values: []row{{first, true}, {second, true}, {second, false}, {second, true}}}, nil, ""},
		{"ahead", both, &rows{values: []row{{first, true}, {second, true}, {unknown, true}}}, nil, "matching binary"},
		{"ahead and pending", both, &rows{values: []row{{first, true}, {unknown, true}}}, nil, "matching binary"},
		{"unknown reverted", both, &rows{values: []row{{first, true}, {second, true}, {unknown, true}, {unknown, false}}}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckMigrations(context.Background(), fakeQuery{tc.r, tc.err}, tc.expected)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
