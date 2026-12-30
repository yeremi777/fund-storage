package ledger

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const sharedFundLock = "SELECT pg_advisory_xact_lock_shared(hashtextextended('fund', 0))"

// Inflows are read from deposits and outflows from expenses, refunds and withdrawals.
const entriesQuery = `
SELECT 'deposit', i.seq, i.confirmed_at, d.id::text, d.confirmed_payment_date, i.member_id::text, u.name, i.amount, d.method, NULL::text, NULL::text, NULL::text
FROM inflows i
JOIN deposits d ON d.id = i.deposit_id
JOIN users u ON u.id = i.member_id
UNION ALL
SELECT CASE WHEN o.withdrawal_id IS NOT NULL THEN 'withdrawal' WHEN o.refund_id IS NOT NULL THEN 'refund' ELSE 'expense' END, o.seq, o.confirmed_at, COALESCE(o.expense_id, o.refund_id, o.withdrawal_id)::text,
	COALESCE(e.expense_date, r.refund_date, w.payout_date), o.member_id::text, u.name, o.amount, NULL::text, e.category, e.recipient, e.description
FROM outflows o
LEFT JOIN expenses e ON e.id = o.expense_id
LEFT JOIN refunds r ON r.id = o.refund_id
LEFT JOIN withdrawals w ON w.id = o.withdrawal_id
LEFT JOIN users u ON u.id = o.member_id`

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

// The entries and the database instant they were read at.
type Snapshot struct {
	Entries []Entry
	At      time.Time
}

type row struct {
	kind        string
	seq         int64
	confirmedAt time.Time
	sourceID    string
	date        time.Time
	memberID    *string
	memberName  *string
	amount      int64
	method      *string
	category    *string
	recipient   *string
	description *string
}

var methodLabels = map[string]string{"bank_transfer": "Deposit by bank transfer", "cash": "Deposit in cash", "e_wallet": "Deposit by e-wallet"}

var categoryLabels = map[string]string{
	"transportation": "Transportation", "accommodation": "Accommodation", "food": "Food",
	"attraction_tickets": "Attraction tickets", "administration": "Administration", "other": "Other",
}

func (r row) entry() Entry {
	e := Entry{Seq: r.seq, SourceID: r.sourceID, ConfirmedAt: r.confirmedAt, Date: r.date, Kind: r.kind, MemberID: r.memberID, MemberName: r.memberName}
	switch r.kind {
	case KindDeposit:
		e.Inflow, e.Description = r.amount, methodLabels[*r.method]
	case KindExpense:
		e.Outflow, e.Description = r.amount, *r.description+" ("+categoryLabels[*r.category]+", "+*r.recipient+")"
	case KindWithdrawal:
		e.Outflow, e.Description = r.amount, "Withdrawal"
	default:
		e.Outflow, e.Description = r.amount, "Refund"
	}
	return e
}

// Every confirmed entry is read after any posting in flight has committed, in one statement.
func (r Repository) Snapshot(ctx context.Context) (Snapshot, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, sharedFundLock); err != nil {
		return Snapshot{}, err
	}
	var snap Snapshot
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&snap.At); err != nil {
		return Snapshot{}, err
	}
	rows, err := tx.Query(ctx, entriesQuery)
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var v row
		if err := rows.Scan(&v.kind, &v.seq, &v.confirmedAt, &v.sourceID, &v.date, &v.memberID, &v.memberName, &v.amount, &v.method, &v.category, &v.recipient, &v.description); err != nil {
			return Snapshot{}, err
		}
		snap.Entries = append(snap.Entries, v.entry())
	}
	return snap, rows.Err()
}
