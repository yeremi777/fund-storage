package settings

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/audit"
)

const settingsLock = "SELECT pg_advisory_xact_lock(hashtextextended('settings', 0))"

const latest = `SELECT app_name, reminder_day, bank_name, account_holder, account_number FROM settings_changes ORDER BY seq DESC LIMIT 1`

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

func current(ctx context.Context, q pgx.Tx) (Settings, error) {
	var s Settings
	err := q.QueryRow(ctx, latest).Scan(&s.AppName, &s.ReminderDay, &s.BankName, &s.AccountHolder, &s.AccountNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return Defaults, nil
	}
	return s, err
}

func (r Repository) Current(ctx context.Context) (Settings, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return Settings{}, err
	}
	defer tx.Rollback(ctx)
	return current(ctx, tx)
}

// The merge, history row and audit event commit together; unchanged values write nothing.
func (r Repository) Update(ctx context.Context, actorID string, p Patch) (Settings, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Settings{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, settingsLock); err != nil {
		return Settings{}, err
	}
	before, err := current(ctx, tx)
	if err != nil {
		return Settings{}, err
	}
	after, changed, err := Apply(before, p)
	if err != nil {
		return Settings{}, err
	}
	if !changed {
		return before, nil
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO settings_changes (actor_id, app_name, reminder_day, bank_name, account_holder, account_number)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, actorID, after.AppName, after.ReminderDay, after.BankName, after.AccountHolder, after.AccountNumber).Scan(&id); err != nil {
		return Settings{}, err
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "settings.updated", TargetType: "settings", TargetID: id, Details: map[string]any{"changes": changes(before, after)}}); err != nil {
		return Settings{}, err
	}
	return after, tx.Commit(ctx)
}
