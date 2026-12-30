//go:build integration

package deposits

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/proof"
)

func TestApprovalRejectsFundRangeOverflow(t *testing.T) {
	f := newFixture(t)
	s := f.submission(t, fields(nil))
	d, _, err := f.submit(f.members[0], f.key(1), s)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.pool.Exec(f.ctx, `WITH d AS (
		INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, confirmed_payment_date, reviewer_id, reviewed_at)
		VALUES ($1, gen_random_uuid(), decode(repeat('00', 32), 'hex'), 1000, 'cash', current_date, 'verified', 'none', current_date, $2, clock_timestamp()) RETURNING id)
		INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) SELECT id, $1, $3, clock_timestamp() FROM d`, f.members[0], f.admin, int64(math.MaxInt64-500))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil)); !errors.Is(err, dues.ErrFinancialRange) {
		t.Fatalf("approval error = %v", err)
	}
	if f.count(t, "SELECT count(*) FROM inflows") != 1 {
		t.Fatal("overflow approval added an inflow")
	}
	if f.count(t, "SELECT count(*) FROM audit_events") != 0 || f.count(t, "SELECT count(*) FROM deposits WHERE status = 'pending'") != 1 {
		t.Fatal("overflow approval changed the review state")
	}
}

type fixture struct {
	repo    Repository
	pool    *pgxpool.Pool
	ctx     context.Context
	admin   string
	members [2]string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	f := fixture{repo: NewRepository(pool), pool: pool, ctx: context.Background()}
	insert := func(username, role, status string) string {
		var id string
		joined := "2026-11-01"
		if role == "admin" {
			joined = ""
		}
		if err := pool.QueryRow(f.ctx, `INSERT INTO users (username, password_hash, role, name, status, joined_period)
			VALUES ($1, 'x', $2, $1, $3, NULLIF($4, '')::date) RETURNING id`, username, role, status, joined).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.admin = insert("admin", "admin", "active")
	f.members = [2]string{insert("alice", "member", "active"), insert("bob", "member", "active")}
	return f
}

func (f fixture) submit(memberID, key string, s Submission) (Deposit, bool, error) {
	return f.repo.Submit(f.ctx, memberID, key, s, time.Now())
}

func (f fixture) key(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func (f fixture) submission(t *testing.T, fields map[string]string, files ...upload) Submission {
	t.Helper()
	s, err := parseSubmission(parsedForm(t, validFields(fields), files...))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func approval(t *testing.T, proofFile *proof.File) Approval {
	t.Helper()
	local := time.Now().In(jakarta)
	note := "Received and checked."
	return Approval{VerificationNote: &note, PaymentDate: time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC), Proof: proofFile}
}

func fields(overrides map[string]string) map[string]string {
	base := map[string]string{"payment_date": time.Now().In(jakarta).Format(time.DateOnly)}
	for k, v := range overrides {
		base[k] = v
	}
	return base
}

func TestSubmitStoresAPendingDepositAndItsProof(t *testing.T) {
	f := newFixture(t)
	s := f.submission(t, fields(map[string]string{"method": "bank_transfer"}), pngUpload(t))
	d, created, err := f.submit(f.members[0], f.key(1), s)
	if err != nil || !created || d.Status != StatusPending || d.ProofStatus != ProofAttached || d.MemberID != f.members[0] {
		t.Fatalf("%+v created=%v err=%v", d, created, err)
	}
	file, err := f.repo.Proof(f.ctx, d.ID, f.members[0])
	if err != nil || file.MIME != "image/png" || !bytes.Equal(file.Content, samplePNG(t)) {
		t.Fatalf("proof %q %v", file.MIME, err)
	}
}

func TestRetriesReturnTheOriginalAndConflictsAreRefused(t *testing.T) {
	f := newFixture(t)
	s := f.submission(t, fields(nil))
	first, _, err := f.submit(f.members[0], f.key(1), s)
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := f.submit(f.members[0], f.key(1), s)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry: %+v created=%v err=%v", again, created, err)
	}
	changed := f.submission(t, fields(map[string]string{"amount": "250001"}))
	if _, _, err := f.submit(f.members[0], f.key(1), changed); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("got %v, want ErrIdempotencyConflict", err)
	}
	if _, created, err := f.submit(f.members[1], f.key(1), changed); err != nil || !created {
		t.Fatalf("another member reusing the key: created=%v err=%v", created, err)
	}
	if _, err := f.repo.Approve(f.ctx, first.ID, f.admin, approval(t, nil)); err != nil {
		t.Fatal(err)
	}
	after, created, err := f.submit(f.members[0], f.key(1), s)
	if err != nil || created || after.Status != StatusVerified {
		t.Fatalf("retry after review: %+v created=%v err=%v", after, created, err)
	}
}

func TestRetryIsAnsweredAfterTheDateWindowMovedOn(t *testing.T) {
	f := newFixture(t)
	s := f.submission(t, fields(nil))
	first, _, err := f.submit(f.members[0], f.key(1), s)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().AddDate(0, 0, 3)
	again, created, err := f.repo.Submit(f.ctx, f.members[0], f.key(1), s, later)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry: %+v created=%v err=%v", again, created, err)
	}
	if _, _, err := f.repo.Submit(f.ctx, f.members[0], f.key(2), s, later.AddDate(0, 0, 400)); err == nil {
		t.Fatal("a new submission outside the date window was stored")
	}
	if f.count(t, "SELECT count(*) FROM deposits") != 1 {
		t.Fatal("a refused submission left a row")
	}
}

func TestTwentyMatchingSubmissionsStoreOneDeposit(t *testing.T) {
	f := newFixture(t)
	s := f.submission(t, fields(map[string]string{"method": "bank_transfer"}), pngUpload(t))
	var wg sync.WaitGroup
	ids, created := make([]string, 20), make([]bool, 20)
	errs := make([]error, 20)
	for i := range 20 {
		wg.Go(func() {
			var d Deposit
			d, created[i], errs[i] = f.submit(f.members[0], f.key(1), s)
			ids[i] = d.ID
		})
	}
	wg.Wait()
	creations := 0
	for i := range 20 {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("request %d: id=%s err=%v", i, ids[i], errs[i])
		}
		if created[i] {
			creations++
		}
	}
	if creations != 1 || f.count(t, "SELECT count(*) FROM deposits") != 1 || f.count(t, "SELECT count(*) FROM deposit_proofs") != 1 {
		t.Fatalf("creations=%d", creations)
	}
}

func TestApprovalRecordsOneInflowAndOneAuditEvent(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	got, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil))
	if err != nil || got.Status != StatusVerified || got.ReviewerID == nil || *got.ReviewerID != f.admin || got.ReviewedAt == nil || got.ConfirmedPaymentDate == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if n := f.count(t, "SELECT count(*) FROM inflows WHERE deposit_id = $1 AND member_id = $2 AND amount = 250000 AND confirmed_at = $3", d.ID, f.members[0], got.ReviewedAt); n != 1 {
		t.Fatalf("inflows matching the approval: %d", n)
	}
	if n := f.count(t, "SELECT count(*) FROM audit_events WHERE target_id = $1 AND action = 'deposit.approved' AND actor_id = $2", d.ID, f.admin); n != 1 {
		t.Fatalf("audit events: %d", n)
	}
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil)); !errors.Is(err, ErrAlreadyReviewed) {
		t.Fatalf("got %v, want ErrAlreadyReviewed", err)
	}
	if _, err := f.repo.Approve(f.ctx, "00000000-0000-4000-8000-0000000000ff", f.admin, approval(t, nil)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestRejectionWritesAnAuditEventAndNoInflow(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	got, err := f.repo.Reject(f.ctx, d.ID, f.admin, "amount does not match")
	if err != nil || got.Status != StatusRejected || got.RejectionReason == nil || *got.RejectionReason != "amount does not match" {
		t.Fatalf("%+v %v", got, err)
	}
	if f.count(t, "SELECT count(*) FROM inflows") != 0 || f.count(t, "SELECT count(*) FROM audit_events WHERE action = 'deposit.rejected'") != 1 {
		t.Fatal("a rejection must write one audit event and no inflow")
	}
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil)); !errors.Is(err, ErrAlreadyReviewed) {
		t.Fatalf("approving a rejected deposit: %v", err)
	}
	if _, _, err := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil))); err != nil {
		t.Fatalf("a retry of the rejected key: %v", err)
	}
	if again, created, _ := f.submit(f.members[0], f.key(2), f.submission(t, fields(nil))); !created || again.Status != StatusPending {
		t.Fatal("resubmission with a new key must create a pending deposit")
	}
}

func TestTwentyMixedReviewsLeaveOneFinalOutcome(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	var wg sync.WaitGroup
	results := make([]error, 20)
	for i := range 20 {
		wg.Go(func() {
			if i%2 == 0 {
				_, results[i] = f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil))
			} else {
				_, results[i] = f.repo.Reject(f.ctx, d.ID, f.admin, "not received")
			}
		})
	}
	wg.Wait()
	winners := 0
	for _, err := range results {
		switch {
		case err == nil:
			winners++
		case !errors.Is(err, ErrAlreadyReviewed):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	var status string
	if err := f.pool.QueryRow(f.ctx, "SELECT status FROM deposits WHERE id = $1", d.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	inflows, events := f.count(t, "SELECT count(*) FROM inflows"), f.count(t, "SELECT count(*) FROM audit_events")
	wantInflows := map[string]int{StatusVerified: 1, StatusRejected: 0}[status]
	if winners != 1 || inflows != wantInflows || events != 1 {
		t.Fatalf("winners=%d status=%s inflows=%d events=%d", winners, status, inflows, events)
	}
}

func TestMissingProofIsAttachedAtApprovalAndRollsBackWithIt(t *testing.T) {
	f := newFixture(t)
	awaiting := f.submission(t, fields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}))
	d, _, _ := f.submit(f.members[0], f.key(1), awaiting)
	missing := approval(t, nil)
	missing.VerificationNote = nil
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, missing); err == nil {
		t.Fatal("an electronic deposit without evidence was verified")
	}
	file, err := proof.Read(bytes.NewReader(samplePNG(t)), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) VALUES ($1, $2, 250000, now())", d.ID, f.members[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, &file)); err == nil {
		t.Fatal("a failing inflow write did not fail the approval")
	}
	var status, proofStatus string
	if err := f.pool.QueryRow(f.ctx, "SELECT status, proof_status FROM deposits WHERE id = $1", d.ID).Scan(&status, &proofStatus); err != nil {
		t.Fatal(err)
	}
	if status != StatusPending || proofStatus != ProofAwaiting || f.count(t, "SELECT count(*) FROM deposit_proofs") != 0 || f.count(t, "SELECT count(*) FROM audit_events") != 0 {
		t.Fatalf("approval left a partial change: status=%s proof=%s", status, proofStatus)
	}
}

func TestApprovalAttachesTheMissingProof(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(map[string]string{"method": "bank_transfer", "proof_sent_directly": "true"})))
	file, err := proof.Read(bytes.NewReader(samplePDF()), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, &file))
	if err != nil || got.ProofStatus != ProofAttached {
		t.Fatalf("%+v %v", got, err)
	}
	stored, err := f.repo.Proof(f.ctx, d.ID, f.members[0])
	if err != nil || stored.MIME != "application/pdf" {
		t.Fatalf("%v %v", stored.MIME, err)
	}
}

func TestApprovalWorksAfterDeactivation(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	if _, err := f.pool.Exec(f.ctx, "UPDATE users SET status = 'inactive' WHERE id = $1", f.members[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil)); err != nil {
		t.Fatalf("approval of an inactive member's deposit: %v", err)
	}
}

func TestProofSizeBoundary(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	pdf := func(size int) []byte {
		body := []byte("%PDF-1.4\n")
		body = append(body, bytes.Repeat([]byte(" "), size-len(body)-len("%%EOF\n"))...)
		return append(body, "%%EOF\n"...)
	}
	store := func(content []byte) error {
		_, err := f.pool.Exec(f.ctx, "INSERT INTO deposit_proofs (deposit_id, mime, size, sha256, content) VALUES ($1, 'application/pdf', $2, decode(repeat('00', 32), 'hex'), $3)", d.ID, len(content), content)
		return err
	}
	if err := store(pdf(4194305)); err == nil {
		t.Fatal("a file one byte above the limit was stored")
	}
	if err := store(pdf(4194304)); err != nil {
		t.Fatalf("a file of exactly the limit: %v", err)
	}
}

func TestProofAccessAndImmutability(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(map[string]string{"method": "bank_transfer"}), pngUpload(t)))
	without, _, _ := f.submit(f.members[0], f.key(2), f.submission(t, fields(nil)))
	if _, err := f.repo.Approve(f.ctx, d.ID, f.admin, approval(t, nil)); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		id, member string
		found      bool
	}{
		"owner":                 {d.ID, f.members[0], true},
		"admin":                 {d.ID, "", true},
		"another member":        {d.ID, f.members[1], false},
		"a deposit without one": {without.ID, f.members[0], false},
		"an unknown id":         {"00000000-0000-4000-8000-0000000000ff", "", false},
	} {
		_, err := f.repo.Proof(f.ctx, tc.id, tc.member)
		if tc.found != (err == nil) || (!tc.found && !errors.Is(err, ErrNotFound)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	pending := "WHERE id = '" + without.ID + "'"
	for name, statement := range map[string]string{
		"replace the proof":                  "UPDATE deposit_proofs SET content = content",
		"delete the proof":                   "DELETE FROM deposit_proofs",
		"change the amount of a pending one": "UPDATE deposits SET amount = amount + 1000 " + pending,
		"change the method of a pending one": "UPDATE deposits SET method = 'bank_transfer', proof_status = 'awaiting_attachment' " + pending,
		"change the submitter":               "UPDATE deposits SET member_id = '" + f.members[1] + "' " + pending,
		"change the submitted time":          "UPDATE deposits SET submitted_at = submitted_at + interval '1 day' " + pending,
		"change the note":                    "UPDATE deposits SET note = 'edited' " + pending,
		"change a verified deposit":          "UPDATE deposits SET amount = amount + 1000 WHERE id = '" + d.ID + "'",
		"delete a pending deposit":           "DELETE FROM deposits " + pending,
		"rewrite the audit trail":            "UPDATE audit_events SET action = action",
		"delete an inflow":                   "DELETE FROM inflows",
	} {
		if _, err := f.pool.Exec(f.ctx, statement); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

func TestReviewedDepositsAreFinal(t *testing.T) {
	f := newFixture(t)
	d, _, _ := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	if _, err := f.repo.Reject(f.ctx, d.ID, f.admin, "wrong account"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE deposits SET status = 'pending', reviewer_id = NULL, reviewed_at = NULL, rejection_reason = NULL WHERE id = $1", d.ID); err == nil {
		t.Fatal("a reviewed deposit was reopened")
	}
}

func TestListOrdersNewestFirstWithIDAsTieBreaker(t *testing.T) {
	f := newFixture(t)
	var ids []string
	for _, id := range []string{"00000000-0000-4000-8000-000000000a01", "00000000-0000-4000-8000-000000000a02", "00000000-0000-4000-8000-000000000a03"} {
		if _, err := f.pool.Exec(f.ctx, `INSERT INTO deposits (id, member_id, idempotency_key, request_digest, amount, method, payment_date, proof_status, submitted_at)
			VALUES ($1, $2, gen_random_uuid(), decode(repeat('00', 32), 'hex'), 5000, 'cash', current_date, 'none', '2020-01-01T00:00:00Z')`, id, f.members[0]); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	newer, _, err := f.submit(f.members[0], f.key(1), f.submission(t, fields(nil)))
	if err != nil {
		t.Fatal(err)
	}
	own, err := f.repo.List(f.ctx, f.members[0], "")
	if err != nil || len(own) != 4 || own[0].ID != newer.ID || own[1].ID != ids[2] || own[2].ID != ids[1] || own[3].ID != ids[0] {
		t.Fatalf("own list: %+v %v", own, err)
	}
	if _, err := f.repo.Reject(f.ctx, ids[0], f.admin, "duplicate"); err != nil {
		t.Fatal(err)
	}
	rejected, err := f.repo.List(f.ctx, "", StatusRejected)
	if err != nil || len(rejected) != 1 || rejected[0].ID != ids[0] {
		t.Fatalf("rejected list: %v %v", rejected, err)
	}
	other, _, err := f.submit(f.members[1], f.key(1), f.submission(t, fields(nil)))
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.repo.List(f.ctx, "", "")
	if err != nil || len(all) != 5 || all[0].ID != other.ID {
		t.Fatalf("all list: %d %v", len(all), err)
	}
	if mine, _ := f.repo.List(f.ctx, f.members[1], ""); len(mine) != 1 {
		t.Fatalf("another member's list: %d", len(mine))
	}
}
