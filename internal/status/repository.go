package status

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/dues"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

// Members, membership changes, Deposits, Refunds, rate entries and reminder days are read from one snapshot.
func (r Repository) Snapshot(ctx context.Context) (Snapshot, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	var s Snapshot
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&s.At); err != nil {
		return Snapshot{}, err
	}
	index := map[string]int{}
	if err := each(ctx, tx, "SELECT id, name, status, to_char(joined_period, 'YYYY-MM') FROM users WHERE role = 'member' AND status <> 'pending' ORDER BY id", func(rows pgx.Rows) error {
		var m Member
		if err := rows.Scan(&m.ID, &m.Name, &m.Status, &m.JoinedPeriod); err != nil {
			return err
		}
		index[m.ID] = len(s.Members)
		s.Members = append(s.Members, m)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	if err := each(ctx, tx, `SELECT member_id, kind, confirmed_at, joined_after, kind = 'baseline' AND status_after = 'inactive'
		FROM member_changes ORDER BY member_id, seq`, func(rows pgx.Rows) error {
		var id, kind string
		var c dues.Change
		var joined *time.Time
		if err := rows.Scan(&id, &kind, &c.At, &joined, &c.Inactive); err != nil {
			return err
		}
		c.Kind = dues.ChangeKind(kind)
		if joined != nil {
			c.Joined = dues.Period{Year: joined.Year(), Month: joined.Month()}
		}
		i, ok := index[id]
		if !ok {
			return fmt.Errorf("membership change of unknown member %s", id)
		}
		s.Members[i].Changes = append(s.Members[i].Changes, c)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	if err := each(ctx, tx, "SELECT member_id, amount, status, reviewed_at FROM deposits ORDER BY submitted_at, id", func(rows pgx.Rows) error {
		var id, status string
		var d dues.Deposit
		var reviewed *time.Time
		if err := rows.Scan(&id, &d.Amount, &status, &reviewed); err != nil {
			return err
		}
		d.Status = dues.DepositStatus(status)
		if reviewed != nil {
			d.VerifiedAt = *reviewed
		}
		i, ok := index[id]
		if !ok {
			return fmt.Errorf("deposit of unknown member %s", id)
		}
		s.Members[i].Deposits = append(s.Members[i].Deposits, d)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	if err := each(ctx, tx, "SELECT member_id, amount, confirmed_at FROM refunds ORDER BY confirmed_at, id", func(rows pgx.Rows) error {
		var id string
		var refund dues.Refund
		if err := rows.Scan(&id, &refund.Amount, &refund.ConfirmedAt); err != nil {
			return err
		}
		i, ok := index[id]
		if !ok {
			return fmt.Errorf("refund of unknown member %s", id)
		}
		s.Members[i].Refunds = append(s.Members[i].Refunds, refund)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	if err := each(ctx, tx, "SELECT member_id, approved_amount, credit_amount, reviewed_at FROM withdrawals WHERE status = 'approved'", func(rows pgx.Rows) error {
		var id string
		var w dues.Withdrawal
		if err := rows.Scan(&id, &w.Amount, &w.CreditAmount, &w.ConfirmedAt); err != nil {
			return err
		}
		i, ok := index[id]
		if !ok {
			return fmt.Errorf("withdrawal of unknown member %s", id)
		}
		s.Members[i].Withdrawals = append(s.Members[i].Withdrawals, w)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	if err := each(ctx, tx, "SELECT from_period, amount, recorded_at FROM dues_rates ORDER BY seq", func(rows pgx.Rows) error {
		var rec RateRecord
		var month time.Time
		if err := rows.Scan(&month, &rec.Rate.Amount, &rec.RecordedAt); err != nil {
			return err
		}
		rec.Rate.From = dues.Period{Year: month.Year(), Month: month.Month()}
		s.Rates = append(s.Rates, rec)
		return nil
	}); err != nil {
		return Snapshot{}, err
	}
	err = each(ctx, tx, "SELECT reminder_day, confirmed_at FROM settings_changes ORDER BY seq", func(rows pgx.Rows) error {
		var rec ReminderRecord
		if err := rows.Scan(&rec.Day, &rec.At); err != nil {
			return err
		}
		s.Reminders = append(s.Reminders, rec)
		return nil
	})
	return s, err
}

func each(ctx context.Context, tx pgx.Tx, sql string, scan func(pgx.Rows) error) error {
	rows, err := tx.Query(ctx, sql)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
