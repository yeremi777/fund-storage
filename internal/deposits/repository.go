package deposits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/proof"
)

const depositColumns = `d.id, d.member_id, d.amount, d.method, d.payment_date, d.note, d.status, d.proof_status, d.submitted_at,
	d.confirmed_payment_date, d.reviewer_id, d.reviewed_at, d.rejection_reason`

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) Repository { return Repository{pool: pool} }

func scanDeposit(row pgx.Row, extra ...any) (Deposit, error) {
	var d Deposit
	err := row.Scan(append([]any{&d.ID, &d.MemberID, &d.Amount, &d.Method, &d.PaymentDate, &d.Note, &d.Status, &d.ProofStatus, &d.SubmittedAt,
		&d.ConfirmedPaymentDate, &d.ReviewerID, &d.ReviewedAt, &d.RejectionReason}, extra...)...)
	return d, err
}

// A replay is answered before the date window is checked.
func (r Repository) Submit(ctx context.Context, memberID, key string, s Submission, now time.Time) (Deposit, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Deposit{}, false, err
	}
	defer tx.Rollback(ctx)
	digest := s.digest()
	if d, found, err := replay(ctx, tx, memberID, key, digest[:]); found || err != nil {
		return d, false, err
	}
	if err := s.checkWindow(now); err != nil {
		return Deposit{}, false, err
	}
	proofStatus := ProofNone
	switch {
	case s.Proof != nil:
		proofStatus = ProofAttached
	case s.ProofDirect:
		proofStatus = ProofAwaiting
	}
	d, err := scanDeposit(tx.QueryRow(ctx, `INSERT INTO deposits AS d (member_id, idempotency_key, request_digest, amount, method, payment_date, note, proof_status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (member_id, idempotency_key) DO NOTHING RETURNING `+depositColumns,
		memberID, key, digest[:], s.Amount, s.Method, s.PaymentDate, s.Note, proofStatus))
	if errors.Is(err, pgx.ErrNoRows) {
		d, _, err = replay(ctx, tx, memberID, key, digest[:])
		return d, false, err
	}
	if err != nil {
		return Deposit{}, false, err
	}
	if s.Proof != nil {
		if err := insertProof(ctx, tx, d.ID, *s.Proof); err != nil {
			return Deposit{}, false, err
		}
	}
	return d, true, tx.Commit(ctx)
}

// The stored Deposit under the key is returned when its digest matches.
func replay(ctx context.Context, tx pgx.Tx, memberID, key string, digest []byte) (Deposit, bool, error) {
	var stored []byte
	d, err := scanDeposit(tx.QueryRow(ctx, "SELECT "+depositColumns+", d.request_digest FROM deposits d WHERE d.member_id = $1 AND d.idempotency_key = $2", memberID, key), &stored)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Deposit{}, false, nil
	case err != nil:
		return Deposit{}, false, err
	case !bytes.Equal(stored, digest):
		return Deposit{}, true, ErrIdempotencyConflict
	}
	return d, true, nil
}

func (r Repository) List(ctx context.Context, memberID, status string) ([]Deposit, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+depositColumns+` FROM deposits d
		WHERE ($1::text = '' OR d.member_id = $1::uuid) AND ($2::text = '' OR d.status = $2)
		ORDER BY d.submitted_at DESC, d.id DESC`, memberID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deposits []Deposit
	for rows.Next() {
		d, err := scanDeposit(rows)
		if err != nil {
			return nil, err
		}
		deposits = append(deposits, d)
	}
	return deposits, rows.Err()
}

// Approval records the inflow and audit event in the review transaction.
func (r Repository) Approve(ctx context.Context, id, reviewerID string, a Approval) (Deposit, error) {
	return r.review(ctx, id, true, func(tx pgx.Tx, d Deposit) (Deposit, error) {
		if err := d.checkApproval(a); err != nil {
			return Deposit{}, err
		}
		var exceeded bool
		if err := tx.QueryRow(ctx, "SELECT COALESCE(SUM(amount), 0) > 9223372036854775807::numeric - $1::numeric FROM inflows", d.Amount).Scan(&exceeded); err != nil {
			return Deposit{}, err
		}
		if exceeded {
			return Deposit{}, dues.ErrFinancialRange
		}
		if a.Proof != nil {
			if err := insertProof(ctx, tx, id, *a.Proof); err != nil {
				return Deposit{}, err
			}
		}
		d, err := scanDeposit(tx.QueryRow(ctx, `UPDATE deposits d SET status = 'verified', confirmed_payment_date = $2, reviewer_id = $3, reviewed_at = clock_timestamp(),
			verification_note = $5, proof_status = CASE WHEN $4 OR d.proof_status = 'attached' THEN 'attached' ELSE 'manual' END WHERE d.id = $1 RETURNING `+depositColumns, id, a.PaymentDate, reviewerID, a.Proof != nil, a.VerificationNote))
		if err != nil {
			return Deposit{}, err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) VALUES ($1, $2, $3, $4)", id, d.MemberID, d.Amount, d.ReviewedAt); err != nil {
			return Deposit{}, err
		}
		return d, recordEvent(ctx, tx, reviewerID, "deposit.approved", id, map[string]any{
			"member_id": d.MemberID, "amount": d.Amount, "confirmed_payment_date": a.PaymentDate.Format(time.DateOnly)})
	})
}

func (r Repository) Reject(ctx context.Context, id, reviewerID, reason string) (Deposit, error) {
	return r.review(ctx, id, false, func(tx pgx.Tx, _ Deposit) (Deposit, error) {
		d, err := scanDeposit(tx.QueryRow(ctx, `UPDATE deposits d SET status = 'rejected', rejection_reason = $2, reviewer_id = $3, reviewed_at = clock_timestamp()
			WHERE d.id = $1 RETURNING `+depositColumns, id, reason, reviewerID))
		if err != nil {
			return Deposit{}, err
		}
		return d, recordEvent(ctx, tx, reviewerID, "deposit.rejected", id, map[string]any{"member_id": d.MemberID, "amount": d.Amount})
	})
}

func (r Repository) review(ctx context.Context, id string, lockFund bool, apply func(pgx.Tx, Deposit) (Deposit, error)) (Deposit, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Deposit{}, err
	}
	defer tx.Rollback(ctx)
	if lockFund {
		if _, err := tx.Exec(ctx, database.FundLock); err != nil {
			return Deposit{}, err
		}
	}
	d, err := scanDeposit(tx.QueryRow(ctx, "SELECT "+depositColumns+" FROM deposits d WHERE d.id = $1 FOR UPDATE", id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Deposit{}, ErrNotFound
	case err != nil:
		return Deposit{}, err
	case d.Status != StatusPending:
		return Deposit{}, ErrAlreadyReviewed
	}
	if d, err = apply(tx, d); err != nil {
		return Deposit{}, err
	}
	return d, tx.Commit(ctx)
}

// An empty memberID matches any Deposit.
func (r Repository) Proof(ctx context.Context, id, memberID string) (proof.File, error) {
	var file proof.File
	err := r.pool.QueryRow(ctx, `SELECT p.mime, p.content FROM deposit_proofs p JOIN deposits d ON d.id = p.deposit_id
		WHERE p.deposit_id = $1 AND ($2::text = '' OR d.member_id = $2::uuid)`, id, memberID).Scan(&file.MIME, &file.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		return proof.File{}, ErrNotFound
	}
	return file, err
}

func insertProof(ctx context.Context, tx pgx.Tx, depositID string, file proof.File) error {
	_, err := tx.Exec(ctx, "INSERT INTO deposit_proofs (deposit_id, mime, size, sha256, content) VALUES ($1, $2, $3, $4, $5)",
		depositID, file.MIME, len(file.Content), file.Digest[:], file.Content)
	return err
}

func recordEvent(ctx context.Context, tx pgx.Tx, actorID, action, targetID string, details map[string]any) error {
	encoded, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO audit_events (actor_id, action, target_type, target_id, details) VALUES ($1, $2, 'deposit', $3, $4)", actorID, action, targetID, encoded)
	return err
}
