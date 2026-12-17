package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/config"
	"github.com/yeremi777/fund-storage/internal/database"
)

type runner func(ctx context.Context, pool *pgxpool.Pool) (string, error)

type seed struct {
	name    string
	prepare func(lookup func(string) (string, bool)) (runner, error)
}

var seeds = []seed{
	{"admin", prepareAdmin},
}

func main() {
	names, err := parseNames(os.Args[1:])
	if err == nil {
		err = run(os.LookupEnv, names)
	}
	if err != nil {
		slog.Error("seed failed", "reason", err)
		os.Exit(1)
	}
}

type nameList []string

func (n *nameList) String() string { return strings.Join(*n, ",") }

func (n *nameList) Set(value string) error {
	if value == "" {
		return errors.New("--name needs a seed name")
	}
	*n = append(*n, value)
	return nil
}

func parseNames(args []string) ([]string, error) {
	var names nameList
	flags := flag.NewFlagSet("seed", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Var(&names, "name", "seed to run, repeatable, all seeds when absent")
	if err := flags.Parse(args); err != nil {
		return nil, fmt.Errorf("%w, use --name <seed>", err)
	}
	if flags.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q, use --name <seed>", flags.Arg(0))
	}
	return names, nil
}

func run(lookup func(string) (string, bool), names []string) error {
	selected, err := selectSeeds(names)
	if err != nil {
		return err
	}
	db, err := config.LoadDatabase(lookup)
	if err != nil {
		return err
	}
	runners, err := prepareAll(selected, lookup)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, db.DSN())
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := database.CheckPoolMigrations(ctx, pool); err != nil {
		return err
	}
	for i, s := range selected {
		result, err := runners[i](ctx, pool)
		if err != nil {
			return fmt.Errorf("seed %s: %w", s.name, err)
		}
		slog.Info("seeded", "seed", s.name, "result", result)
	}
	return nil
}

func prepareAll(selected []seed, lookup func(string) (string, bool)) ([]runner, error) {
	runners := make([]runner, len(selected))
	for i, s := range selected {
		var err error
		if runners[i], err = s.prepare(lookup); err != nil {
			return nil, fmt.Errorf("seed %s: %w", s.name, err)
		}
	}
	return runners, nil
}

func selectSeeds(names []string) ([]seed, error) {
	if len(names) == 0 {
		return seeds, nil
	}
	var selected []seed
	requested := map[string]bool{}
	for _, name := range names {
		i := indexOf(name)
		if i < 0 {
			return nil, fmt.Errorf("unknown seed %q, available: %s", name, strings.Join(seedNames(), ", "))
		}
		if !requested[name] {
			requested[name] = true
			selected = append(selected, seeds[i])
		}
	}
	return selected, nil
}

func indexOf(name string) int {
	for i, s := range seeds {
		if s.name == name {
			return i
		}
	}
	return -1
}

func seedNames() []string {
	names := make([]string, len(seeds))
	for i, s := range seeds {
		names[i] = s.name
	}
	return names
}
