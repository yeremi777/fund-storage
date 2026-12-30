package outflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/proof"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

// An Expense is written under the fund lock; a replay is answered before the funds are checked.
func (r Repository) CreateExpense(ctx context.Context, actorID, key string, in ExpenseInput) (Expense, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Expense{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, database.FundLock); err != nil {
		return Expense{}, false, err
	}
	digest := in.digest()
	if e, found, err := replayExpense(ctx, tx, actorID, key, digest[:]); found || err != nil {
		return e, false, err
	}
	if in.Proof == nil && in.VerificationNote == nil {
		return Expense{}, false, invalid("proof or verification_note is required.")
	}
	confirmedAt, balance, err := confirmation(ctx, tx)
	if err != nil {
		return Expense{}, false, err
	}
	if err := checkBalance(balance, in.Amount); err != nil {
		return Expense{}, false, err
	}
	e := Expense{Amount: in.Amount, Category: in.Category, Recipient: in.Recipient, Description: in.Description, ExpenseDate: in.Date, HasProof: in.Proof != nil, ConfirmedAt: confirmedAt}
	if err := tx.QueryRow(ctx, `INSERT INTO expenses (actor_id, idempotency_key, request_digest, amount, category, recipient, description, expense_date, confirmed_at, verification_note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,$10) RETURNING id`,
		actorID, key, digest[:], e.Amount, e.Category, e.Recipient, e.Description, e.ExpenseDate, confirmedAt, in.VerificationNote).Scan(&e.ID); err != nil {
		return Expense{}, false, err
	}
	if in.Proof != nil {
		if err := insertProof(ctx, tx, e.ID, *in.Proof); err != nil {
			return Expense{}, false, err
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO outflows (expense_id, amount, confirmed_at) VALUES ($1, $2, $3)", e.ID, e.Amount, confirmedAt); err != nil {
		return Expense{}, false, err
	}
	if err := recordEvent(ctx, tx, actorID, "expense.recorded", "expense", e.ID, map[string]any{
		"amount": e.Amount, "category": e.Category, "expense_date": e.ExpenseDate.Format(time.DateOnly), "has_proof": e.HasProof}); err != nil {
		return Expense{}, false, err
	}
	return e, true, tx.Commit(ctx)
}

// The Member row is locked after the fund lock, so Credit is read in one state with lifecycle commands.
func (r Repository) CreateRefund(ctx context.Context, actorID, key string, in RefundInput) (Refund, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Refund{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, database.FundLock); err != nil {
		return Refund{}, false, err
	}
	digest := in.digest()
	if refund, found, err := replayRefund(ctx, tx, actorID, key, digest[:]); found || err != nil {
		return refund, false, err
	}
	if in.Proof == nil && in.VerificationNote == nil {
		return Refund{}, false, invalid("proof or verification_note is required.")
	}
	if err := lockMember(ctx, tx, in.MemberID); err != nil {
		return Refund{}, false, err
	}
	confirmedAt, balance, err := confirmation(ctx, tx)
	if err != nil {
		return Refund{}, false, err
	}
	statement, err := creditStatement(ctx, tx, in.MemberID, confirmedAt)
	if err != nil {
		return Refund{}, false, err
	}
	if err := authorizeRefund(statement, balance, in.Amount); err != nil {
		return Refund{}, false, err
	}
	personal, err := personalBalance(ctx, tx, in.MemberID)
	if err != nil {
		return Refund{}, false, err
	}
	if in.Amount > personal {
		return Refund{}, false, ErrPersonalBalance
	}
	refund := Refund{MemberID: in.MemberID, Amount: in.Amount, RefundDate: in.Date, ConfirmedAt: confirmedAt}
	if err := tx.QueryRow(ctx, `INSERT INTO refunds (member_id, actor_id, idempotency_key, request_digest, amount, refund_date, confirmed_at, verification_note)
		VALUES ($1, $2, $3, $4, $5, $6, $7,$8) RETURNING id`,
		refund.MemberID, actorID, key, digest[:], refund.Amount, refund.RefundDate, confirmedAt, in.VerificationNote).Scan(&refund.ID); err != nil {
		return Refund{}, false, err
	}
	if in.Proof != nil {
		f := in.Proof
		if _, err := tx.Exec(ctx, "INSERT INTO refund_proofs(refund_id,mime,size,sha256,content) VALUES ($1,$2,$3,$4,$5)", refund.ID, f.MIME, len(f.Content), f.Digest[:], f.Content); err != nil {
			return Refund{}, false, err
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO outflows (refund_id, member_id, amount, confirmed_at) VALUES ($1, $2, $3, $4)", refund.ID, refund.MemberID, refund.Amount, confirmedAt); err != nil {
		return Refund{}, false, err
	}
	if err := recordEvent(ctx, tx, actorID, "refund.recorded", "refund", refund.ID, map[string]any{
		"member_id": refund.MemberID, "amount": refund.Amount, "refund_date": refund.RefundDate.Format(time.DateOnly)}); err != nil {
		return Refund{}, false, err
	}
	return refund, true, tx.Commit(ctx)
}

func (r Repository) ExpenseProof(ctx context.Context, id string) (proof.File, error) {
	var file proof.File
	err := r.pool.QueryRow(ctx, "SELECT mime, content FROM expense_proofs WHERE expense_id = $1", id).Scan(&file.MIME, &file.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		return proof.File{}, ErrNotFound
	}
	return file, err
}

// The stored Expense under the key is returned when its digest matches.
func replayExpense(ctx context.Context, tx pgx.Tx, actorID, key string, digest []byte) (Expense, bool, error) {
	var e Expense
	var stored []byte
	err := tx.QueryRow(ctx, `SELECT e.id, e.amount, e.category, e.recipient, e.description, e.expense_date, e.confirmed_at, e.request_digest,
		EXISTS (SELECT 1 FROM expense_proofs p WHERE p.expense_id = e.id)
		FROM expenses e WHERE e.actor_id = $1 AND e.idempotency_key = $2`, actorID, key).
		Scan(&e.ID, &e.Amount, &e.Category, &e.Recipient, &e.Description, &e.ExpenseDate, &e.ConfirmedAt, &stored, &e.HasProof)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Expense{}, false, nil
	case err != nil:
		return Expense{}, false, err
	case !bytes.Equal(stored, digest):
		return Expense{}, true, ErrIdempotencyConflict
	}
	return e, true, nil
}

func replayRefund(ctx context.Context, tx pgx.Tx, actorID, key string, digest []byte) (Refund, bool, error) {
	var refund Refund
	var stored []byte
	err := tx.QueryRow(ctx, `SELECT id, member_id, amount, refund_date, confirmed_at, request_digest FROM refunds WHERE actor_id = $1 AND idempotency_key = $2`, actorID, key).
		Scan(&refund.ID, &refund.MemberID, &refund.Amount, &refund.RefundDate, &refund.ConfirmedAt, &stored)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Refund{}, false, nil
	case err != nil:
		return Refund{}, false, err
	case !bytes.Equal(stored, digest):
		return Refund{}, true, ErrIdempotencyConflict
	}
	return refund, true, nil
}

func lockMember(ctx context.Context, tx pgx.Tx, memberID string) error {
	var role, status string
	err := tx.QueryRow(ctx, "SELECT role, status FROM users WHERE id = $1 FOR NO KEY UPDATE", memberID).Scan(&role, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && role != auth.RoleMember):
		return ErrNotFound
	case err != nil:
		return err
	case status == auth.StatusPending:
		return ErrNotApproved
	}
	return nil
}

// The confirmation instant and the Balance, read after the fund lock is held.
func confirmation(ctx context.Context, tx pgx.Tx) (time.Time, int64, error) {
	var at time.Time
	var balance int64
	var exceeded bool
	err := tx.QueryRow(ctx, `WITH totals AS (
		SELECT (SELECT COALESCE(SUM(amount), 0) FROM inflows) AS incoming,
		       (SELECT COALESCE(SUM(amount), 0) FROM outflows) AS outgoing)
		SELECT clock_timestamp(), incoming > 9223372036854775807::numeric OR outgoing > 9223372036854775807::numeric
		       OR incoming - outgoing > 9223372036854775807::numeric OR incoming < outgoing,
		       LEAST(9223372036854775807::numeric, GREATEST(0, incoming - outgoing))::bigint
		FROM totals`).Scan(&at, &exceeded, &balance)
	if err == nil && exceeded {
		return time.Time{}, 0, dues.ErrFinancialRange
	}
	return at, balance, err
}

// Credit as of the confirmation instant, from the Member's history, rates, verified Deposits and Refunds.
func creditStatement(ctx context.Context, tx pgx.Tx, memberID string, at time.Time) (dues.Statement, error) {
	changes, err := auth.LoadChanges(ctx, tx, memberID)
	if err != nil {
		return dues.Statement{}, err
	}
	membership, err := dues.Known(changes, at)
	if errors.Is(err, dues.ErrHistoryUnavailable) {
		return dues.Statement{}, nil
	}
	if err != nil {
		return dues.Statement{}, fmt.Errorf("member %s lifecycle: %w", memberID, err)
	}
	in := dues.Input{Joined: &membership.Joined, Away: membership.Away}
	if in.Rates, err = loadRates(ctx, tx); err != nil {
		return dues.Statement{}, err
	}
	if in.Deposits, err = loadVerifiedDeposits(ctx, tx, memberID); err != nil {
		return dues.Statement{}, err
	}
	if in.Refunds, err = loadRefunds(ctx, tx, memberID); err != nil {
		return dues.Statement{}, err
	}
	rows, err := tx.Query(ctx, "SELECT approved_amount, credit_amount, reviewed_at FROM withdrawals WHERE member_id = $1 AND status = 'approved'", memberID)
	if err != nil {
		return dues.Statement{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var w dues.Withdrawal
		if err := rows.Scan(&w.Amount, &w.CreditAmount, &w.ConfirmedAt); err != nil {
			return dues.Statement{}, err
		}
		in.Withdrawals = append(in.Withdrawals, w)
	}
	if err := rows.Err(); err != nil {
		return dues.Statement{}, err
	}
	return dues.Calculate(in, dues.PeriodOf(at), at)
}

// The latest recorded amount of each month a rate starts from.
func loadRates(ctx context.Context, tx pgx.Tx) (dues.Rates, error) {
	rows, err := tx.Query(ctx, "SELECT DISTINCT ON (from_period) from_period, amount FROM dues_rates ORDER BY from_period, seq DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rates dues.Rates
	for rows.Next() {
		var from time.Time
		var amount int64
		if err := rows.Scan(&from, &amount); err != nil {
			return nil, err
		}
		rates = append(rates, dues.Rate{From: dues.Period{Year: from.Year(), Month: from.Month()}, Amount: amount})
	}
	return rates, rows.Err()
}

func loadVerifiedDeposits(ctx context.Context, tx pgx.Tx, memberID string) ([]dues.Deposit, error) {
	rows, err := tx.Query(ctx, "SELECT amount, confirmed_at FROM inflows WHERE member_id = $1", memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deposits []dues.Deposit
	for rows.Next() {
		d := dues.Deposit{Status: dues.DepositVerified}
		if err := rows.Scan(&d.Amount, &d.VerifiedAt); err != nil {
			return nil, err
		}
		deposits = append(deposits, d)
	}
	return deposits, rows.Err()
}

func loadRefunds(ctx context.Context, tx pgx.Tx, memberID string) ([]dues.Refund, error) {
	rows, err := tx.Query(ctx, "SELECT amount, confirmed_at FROM refunds WHERE member_id = $1", memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refunds []dues.Refund
	for rows.Next() {
		var refund dues.Refund
		if err := rows.Scan(&refund.Amount, &refund.ConfirmedAt); err != nil {
			return nil, err
		}
		refunds = append(refunds, refund)
	}
	return refunds, rows.Err()
}

func insertProof(ctx context.Context, tx pgx.Tx, expenseID string, file proof.File) error {
	_, err := tx.Exec(ctx, "INSERT INTO expense_proofs (expense_id, mime, size, sha256, content) VALUES ($1, $2, $3, $4, $5)",
		expenseID, file.MIME, len(file.Content), file.Digest[:], file.Content)
	return err
}

func recordEvent(ctx context.Context, tx pgx.Tx, actorID, action, targetType, targetID string, details map[string]any) error {
	encoded, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO audit_events (actor_id, action, target_type, target_id, details) VALUES ($1, $2, $3, $4, $5)", actorID, action, targetType, targetID, encoded)
	return err
}
