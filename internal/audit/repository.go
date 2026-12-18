package audit

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

// The events and the failed sign-in count are read from one snapshot.
func (r Repository) List(ctx context.Context, limit int, after *Cursor) (Report, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx)
	var at *time.Time
	var id int64
	if after != nil {
		at, id = &after.At, after.ID
	}
	rows, err := tx.Query(ctx, `SELECT id, actor_id, action, target_type, target_id, details, confirmed_at FROM audit_events
		WHERE $1::timestamptz IS NULL OR (confirmed_at, id) < ($1::timestamptz, $2::bigint)
		ORDER BY confirmed_at DESC, id DESC LIMIT $3`, at, id, limit+1)
	if err != nil {
		return Report{}, err
	}
	defer rows.Close()
	var report Report
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.ActorID, &e.Action, &e.TargetType, &e.TargetID, &e.Details, &e.ConfirmedAt); err != nil {
			return Report{}, err
		}
		report.Events = append(report.Events, e)
	}
	if err := rows.Err(); err != nil {
		return Report{}, err
	}
	rows.Close()
	if len(report.Events) > limit {
		report.Events, report.More = report.Events[:limit], true
	}
	err = tx.QueryRow(ctx, "SELECT count(*) FROM user_login_attempts WHERE NOT success AND created_at > now() - interval '24 hours'").Scan(&report.FailedSignIns)
	return report, err
}
