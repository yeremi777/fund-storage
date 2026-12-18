package rates

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/audit"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/dues"
)

const currentSchedule = `SELECT DISTINCT ON (from_period) seq, from_period, amount, recorded_at
	FROM dues_rates ORDER BY from_period, seq DESC`

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (r Repository) Schedule(ctx context.Context) ([]Entry, error) {
	return schedule(ctx, r.pool)
}

func schedule(ctx context.Context, q querier) ([]Entry, error) {
	rows, err := q.Query(ctx, currentSchedule)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		var e Entry
		var month time.Time
		if err := rows.Scan(&e.Seq, &month, &e.Amount, &e.RecordedAt); err != nil {
			return nil, err
		}
		e.From = dues.Period{Year: month.Year(), Month: month.Month()}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// The write holds the fund lock, and its audit event commits with it.
func (r Repository) Set(ctx context.Context, actorID string, from dues.Period, amount int64, current dues.Period) (Entry, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, database.FundLock); err != nil {
		return Entry{}, err
	}
	stored, err := schedule(ctx, tx)
	if err != nil {
		return Entry{}, err
	}
	d, err := decide(stored, from, amount, current)
	if err != nil {
		return Entry{}, err
	}
	if !d.write {
		return *d.existing, nil
	}
	entry := Entry{From: from, Amount: amount}
	if err := tx.QueryRow(ctx, "INSERT INTO dues_rates (from_period, amount, actor_id) VALUES ($1, $2, $3) RETURNING seq, recorded_at",
		from.Date(), amount, actorID).Scan(&entry.Seq, &entry.RecordedAt); err != nil {
		return Entry{}, err
	}
	details := map[string]any{"effective_month": from.String(), "amount": amount, "seq": entry.Seq, "previous_amount": nil}
	if d.existing != nil {
		details["previous_amount"] = d.existing.Amount
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorID: actorID, Action: "dues_rate.set", TargetType: "dues_rate", Details: details}); err != nil {
		return Entry{}, err
	}
	return entry, tx.Commit(ctx)
}
