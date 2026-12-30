package outflows

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/proof"
)

var (
	ErrPendingWithdrawal  = errors.New("a withdrawal is already pending")
	ErrReviewedWithdrawal = errors.New("withdrawal is already reviewed")
	ErrPersonalBalance    = errors.New("amount exceeds personal balance")
)

type Withdrawal struct {
	ID               string     `json:"id"`
	MemberID         string     `json:"member_id"`
	RequestedAmount  int64      `json:"requested_amount"`
	Status           string     `json:"status"`
	SubmittedAt      time.Time  `json:"submitted_at"`
	ReviewedAt       *time.Time `json:"reviewed_at"`
	ReviewerID       *string    `json:"reviewer_id"`
	ApprovedAmount   *int64     `json:"approved_amount"`
	PayoutDate       *string    `json:"payout_date"`
	VerificationNote *string    `json:"verification_note"`
	RejectionReason  *string    `json:"rejection_reason"`
	PersonalBalance  *int64     `json:"personal_balance,omitempty"`
	FundBalance      *int64     `json:"fund_balance,omitempty"`
	CreditKnown      *bool      `json:"credit_known,omitempty"`
	MaximumPayable   *int64     `json:"maximum_payable,omitempty"`
}

const withdrawalColumns = "id, member_id, requested_amount, status, submitted_at, reviewed_at, reviewer_id, approved_amount, to_char(payout_date, 'YYYY-MM-DD'), verification_note, rejection_reason"

func scanWithdrawal(row pgx.Row) (Withdrawal, error) {
	var w Withdrawal
	err := row.Scan(&w.ID, &w.MemberID, &w.RequestedAmount, &w.Status, &w.SubmittedAt, &w.ReviewedAt, &w.ReviewerID, &w.ApprovedAmount, &w.PayoutDate, &w.VerificationNote, &w.RejectionReason)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return w, err
}

func personalBalance(ctx context.Context, tx pgx.Tx, member string) (int64, error) {
	var balance int64
	var valid bool
	err := tx.QueryRow(ctx, `WITH totals AS (
        SELECT (SELECT COALESCE(SUM(amount),0) FROM inflows WHERE member_id=$1) AS incoming,
        (SELECT COALESCE(SUM(amount),0) FROM outflows WHERE member_id=$1) AS outgoing
    ) SELECT incoming >= outgoing AND incoming <= 9223372036854775807,
        LEAST(9223372036854775807::numeric,GREATEST(0,incoming-outgoing))::bigint FROM totals`, member).Scan(&valid, &balance)
	if err == nil && !valid {
		return 0, dues.ErrFinancialRange
	}
	return balance, err
}

func (r Repository) SubmitWithdrawal(ctx context.Context, member, key string, amount int64) (Withdrawal, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Withdrawal{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, database.FundLock); err != nil {
		return Withdrawal{}, false, err
	}
	if err = lockMember(ctx, tx, member); err != nil {
		return Withdrawal{}, false, err
	}
	w, err := scanWithdrawal(tx.QueryRow(ctx, "SELECT "+withdrawalColumns+" FROM withdrawals WHERE member_id=$1 AND idempotency_key=$2", member, key))
	if err == nil {
		if w.RequestedAmount != amount {
			return Withdrawal{}, false, ErrIdempotencyConflict
		}
		return w, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Withdrawal{}, false, err
	}
	var active, pending bool
	err = tx.QueryRow(ctx, "SELECT status='active', EXISTS(SELECT 1 FROM withdrawals WHERE member_id=$1 AND status='pending') FROM users WHERE id=$1", member).Scan(&active, &pending)
	if err != nil {
		return Withdrawal{}, false, err
	}
	if !active {
		return Withdrawal{}, false, ErrNotApproved
	}
	if pending {
		return Withdrawal{}, false, ErrPendingWithdrawal
	}
	balance, err := personalBalance(ctx, tx, member)
	if err != nil {
		return Withdrawal{}, false, err
	}
	if amount > balance {
		return Withdrawal{}, false, ErrPersonalBalance
	}
	w, err = scanWithdrawal(tx.QueryRow(ctx, "INSERT INTO withdrawals(member_id,idempotency_key,requested_amount) VALUES ($1,$2,$3) RETURNING "+withdrawalColumns, member, key, amount))
	if err != nil {
		return Withdrawal{}, false, err
	}
	return w, true, tx.Commit(ctx)
}

func (r Repository) ListWithdrawals(ctx context.Context, member, status string) ([]Withdrawal, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, database.FundLock); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, "SELECT "+withdrawalColumns+" FROM withdrawals WHERE ($1='' OR member_id::text=$1) AND ($2='' OR status=$2) ORDER BY submitted_at DESC,id DESC", member, status)
	if err != nil {
		return nil, err
	}
	result := []Withdrawal{}
	for rows.Next() {
		w, err := scanWithdrawal(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		result = append(result, w)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if member == "" {
		for i := range result {
			w := &result[i]
			if w.Status != "pending" {
				continue
			}
			if err = lockMember(ctx, tx, w.MemberID); err != nil {
				return nil, err
			}
			at, fund, err := confirmation(ctx, tx)
			if err != nil {
				return nil, err
			}
			personal, err := personalBalance(ctx, tx, w.MemberID)
			if err != nil {
				return nil, err
			}
			st, err := creditStatement(ctx, tx, w.MemberID, at)
			if err != nil {
				return nil, err
			}
			known := st.Credit != nil
			w.PersonalBalance, w.FundBalance, w.CreditKnown = &personal, &fund, &known
			if known {
				maximum := min(w.RequestedAmount, personal, fund)
				w.MaximumPayable = &maximum
			}
		}
	}
	return result, nil
}

type WithdrawalApproval struct {
	Amount int64
	Date   time.Time
	Note   *string
	Proof  *proof.File
}

func (r Repository) ReviewWithdrawal(ctx context.Context, id, admin string, approval *WithdrawalApproval, reason string) (Withdrawal, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Withdrawal{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, database.FundLock); err != nil {
		return Withdrawal{}, err
	}
	w, err := scanWithdrawal(tx.QueryRow(ctx, "SELECT "+withdrawalColumns+" FROM withdrawals WHERE id=$1 FOR UPDATE", id))
	if err != nil {
		return Withdrawal{}, err
	}
	if w.Status != "pending" {
		return Withdrawal{}, ErrReviewedWithdrawal
	}
	if err = lockMember(ctx, tx, w.MemberID); err != nil {
		return Withdrawal{}, err
	}
	at, fund, err := confirmation(ctx, tx)
	if err != nil {
		return Withdrawal{}, err
	}
	if approval == nil {
		w, err = scanWithdrawal(tx.QueryRow(ctx, "UPDATE withdrawals SET status='rejected', reviewer_id=$2, reviewed_at=$3,rejection_reason=$4 WHERE id=$1 RETURNING "+withdrawalColumns, id, admin, at, reason))
		if err != nil {
			return Withdrawal{}, err
		}
		if err = recordEvent(ctx, tx, admin, "withdrawal.rejected", "withdrawal", id, map[string]any{"member_id": w.MemberID}); err != nil {
			return Withdrawal{}, err
		}
		return w, tx.Commit(ctx)
	}
	if approval.Amount <= 0 || (approval.Proof == nil && approval.Note == nil) {
		return Withdrawal{}, invalid("positive approved_amount and proof or verification_note are required.")
	}
	personal, err := personalBalance(ctx, tx, w.MemberID)
	if err != nil {
		return Withdrawal{}, err
	}
	if approval.Amount > min(personal, w.RequestedAmount) {
		return Withdrawal{}, ErrPersonalBalance
	}
	if err = checkBalance(fund, approval.Amount); err != nil {
		return Withdrawal{}, err
	}
	st, err := creditStatement(ctx, tx, w.MemberID, at)
	if err != nil {
		return Withdrawal{}, err
	}
	if st.Credit == nil {
		return Withdrawal{}, ErrCreditUnavailable
	}
	credit := min(*st.Credit, approval.Amount)
	w, err = scanWithdrawal(tx.QueryRow(ctx, "UPDATE withdrawals SET status='approved',reviewer_id=$2,reviewed_at=$3,approved_amount=$4,credit_amount=$5,payout_date=$6,verification_note=$7 WHERE id=$1 RETURNING "+withdrawalColumns, id, admin, at, approval.Amount, credit, approval.Date, approval.Note))
	if err != nil {
		return Withdrawal{}, err
	}
	if approval.Proof != nil {
		f := approval.Proof
		if _, err = tx.Exec(ctx, "INSERT INTO withdrawal_proofs(withdrawal_id,mime,size,sha256,content) VALUES ($1,$2,$3,$4,$5)", id, f.MIME, len(f.Content), f.Digest[:], f.Content); err != nil {
			return Withdrawal{}, err
		}
	}
	if _, err = tx.Exec(ctx, "INSERT INTO outflows(withdrawal_id,member_id,amount,confirmed_at) VALUES ($1,$2,$3,$4)", id, w.MemberID, approval.Amount, at); err != nil {
		return Withdrawal{}, err
	}
	if err = recordEvent(ctx, tx, admin, "withdrawal.approved", "withdrawal", id, map[string]any{"member_id": w.MemberID, "amount": approval.Amount, "credit_amount": credit}); err != nil {
		return Withdrawal{}, err
	}
	return w, tx.Commit(ctx)
}
