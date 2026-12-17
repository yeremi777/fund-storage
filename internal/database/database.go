package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed all:migrations
var migrationFiles embed.FS

type Rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close()
}

type Querier interface {
	Query(context.Context, string, ...any) (Rows, error)
}

type poolQuery struct{ pool *pgxpool.Pool }

func (p poolQuery) Query(ctx context.Context, sql string, args ...any) (Rows, error) {
	return p.pool.Query(ctx, sql, args...)
}

func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("database connection failed")
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("database connection failed")
	}
	return pool, nil
}

// The product migration directory embedded in the binary.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

// The Goose versions of the .sql files at the root of fsys.
func Versions(fsys fs.FS) (map[int64]struct{}, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	versions := map[int64]struct{}{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		prefix, rest, found := strings.Cut(strings.TrimSuffix(name, ".sql"), "_")
		version, parseErr := strconv.ParseInt(prefix, 10, 64)
		if !found || rest == "" || strings.Trim(prefix, "0123456789") != "" || parseErr != nil || version < 1 {
			return nil, fmt.Errorf("migration %s must be named <version>_<name>.sql", name)
		}
		if _, dup := versions[version]; dup {
			return nil, fmt.Errorf("migration version %d is duplicated", version)
		}
		versions[version] = struct{}{}
	}
	return versions, nil
}

func CheckPoolMigrations(ctx context.Context, pool *pgxpool.Pool) error {
	expected, err := Versions(Migrations())
	if err != nil {
		return err
	}
	return CheckMigrations(ctx, poolQuery{pool}, expected)
}

// The applied Goose versions are compared with the expected set.
func CheckMigrations(ctx context.Context, q Querier, expected map[int64]struct{}) error {
	applied, err := appliedVersions(ctx, q)
	if err != nil {
		return err
	}
	for version := range applied {
		if _, ok := expected[version]; !ok {
			return errors.New("schema compatibility error: use the matching binary and migrations")
		}
	}
	for version := range expected {
		if _, ok := applied[version]; !ok {
			return errors.New("database migrations are pending. Run make migrate-up")
		}
	}
	return nil
}

func appliedVersions(ctx context.Context, q Querier) (map[int64]struct{}, error) {
	rows, err := q.Query(ctx, "SELECT version_id, is_applied FROM goose_db_version ORDER BY id")
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return map[int64]struct{}{}, nil
		}
		return nil, errors.New("schema compatibility check failed")
	}
	defer rows.Close()
	applied := map[int64]struct{}{}
	for rows.Next() {
		var version int64
		var isApplied bool
		if err := rows.Scan(&version, &isApplied); err != nil {
			return nil, errors.New("schema compatibility check failed")
		}
		if version == 0 {
			continue
		}
		if isApplied {
			applied[version] = struct{}{}
		} else {
			delete(applied, version)
		}
	}
	if rows.Err() != nil {
		return nil, errors.New("schema compatibility check failed")
	}
	return applied, nil
}
