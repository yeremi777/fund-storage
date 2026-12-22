//go:build integration

package outflows

import (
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
)

func TestExpenseRejectsFinancialRangeOverflow(t *testing.T) {
	f := newFixture(t)
	for _, amount := range []int64{math.MaxInt64, 1} {
		f.exec(`WITH d AS (
			INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, confirmed_payment_date, reviewer_id, reviewed_at)
			VALUES ($1, gen_random_uuid(), decode(repeat('00', 32), 'hex'), 1000, 'cash', current_date, 'verified', 'none', current_date, $2, clock_timestamp()) RETURNING id)
			INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) SELECT id, $1, $3, clock_timestamp() FROM d`, f.alice, f.admin, amount)
	}
	if _, _, err := f.expense(f.key(1), 1); !errors.Is(err, dues.ErrFinancialRange) {
		t.Fatalf("expense error = %v", err)
	}
	if f.count(t, "SELECT count(*) FROM outflows") != 0 {
		t.Fatal("overflow created an outflow")
	}
	if f.count(t, "SELECT count(*) FROM expenses") != 0 || f.count(t, "SELECT count(*) FROM audit_events") != 0 {
		t.Fatal("overflow consumed the key or recorded an audit event")
	}
}

type fixture struct {
	t       *testing.T
	repo    Repository
	pool    *pgxpool.Pool
	ctx     context.Context
	admin   string
	alice   string
	bob     string
	pending string
	joined  time.Time
}

// Alice joined this month at Rp20,000 Dues, so a Rp100,000 verified Deposit leaves her Rp80,000 Credit.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	f := &fixture{t: t, repo: NewRepository(pool), pool: pool, ctx: context.Background()}
	period := dues.PeriodOf(time.Now())
	f.joined = time.Date(period.Year, period.Month, 1, 0, 0, 0, 0, time.UTC)
	f.admin = f.insertUser("admin", "admin", "active", nil)
	f.alice = f.insertUser("alice", "member", "active", &f.joined)
	f.bob = f.insertUser("bob", "member", "active", &f.joined)
	f.pending = f.insertUser("carol", "member", "pending", nil)
	f.exec(`INSERT INTO dues_rates (from_period, amount, actor_id) VALUES ($1, 20000, $2)`, f.joined, f.admin)
	return f
}

func (f *fixture) exec(query string, args ...any) {
	if _, err := f.pool.Exec(f.ctx, query, args...); err != nil {
		panic(fmt.Sprintf("%s: %v", query, err))
	}
}

func (f *fixture) insertUser(username, role, status string, joined *time.Time) string {
	var id string
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO users (username, password_hash, role, name, status, joined_period)
		VALUES ($1, 'x', $2, $1, $3, $4) RETURNING id`, username, role, status, joined).Scan(&id); err != nil {
		panic(err)
	}
	if joined != nil {
		f.exec(`INSERT INTO member_changes (member_id, kind, actor_id, status_before, status_after, joined_after) VALUES ($1, 'approved', $2, 'pending', $3, $4)`,
			id, f.admin, status, joined)
	}
	return id
}

func (f *fixture) deposit(memberID string, amount int64) {
	f.exec(`WITH d AS (
			INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, confirmed_payment_date, reviewer_id, reviewed_at)
			VALUES ($1, gen_random_uuid(), decode(repeat('00', 32), 'hex'), $2, 'cash', current_date, 'verified', 'none', current_date, $3, clock_timestamp())
			RETURNING id)
		INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) SELECT id, $1, $2, clock_timestamp() FROM d`, memberID, amount, f.admin)
}

func (f *fixture) key(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func (f *fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) balance(t *testing.T) int64 {
	t.Helper()
	var balance int64
	if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT COALESCE(SUM(amount), 0) FROM inflows)::bigint - (SELECT COALESCE(SUM(amount), 0) FROM outflows)::bigint`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	return balance
}

func (f *fixture) expense(key string, amount int64, files ...upload) (Expense, bool, error) {
	e := f.expenseInput(amount, files...)
	return f.repo.CreateExpense(f.ctx, f.admin, key, e)
}

func (f *fixture) expenseInput(amount int64, files ...upload) ExpenseInput {
	fields := expenseFields(map[string]string{"amount": fmt.Sprint(amount), "expense_date": time.Now().In(time.FixedZone("WIB", 7*3600)).Format(time.DateOnly)})
	in, err := parseExpense(parsedForm(f.t, fields, files...))
	if err != nil {
		f.t.Fatal(err)
	}
	return in
}

func (f *fixture) refund(key, memberID string, amount int64) (Refund, bool, error) {
	in := RefundInput{MemberID: memberID, Amount: amount, Date: time.Now().UTC().Truncate(24 * time.Hour)}
	return f.repo.CreateRefund(f.ctx, f.admin, key, in)
}

type outcome struct {
	err     error
	created bool
}

func race(calls ...func() outcome) []outcome {
	results := make([]outcome, len(calls))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, call := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i] = call()
		}()
	}
	close(start)
	wg.Wait()
	return results
}

func successes(results []outcome) int {
	n := 0
	for _, r := range results {
		if r.err == nil {
			n++
		}
	}
	return n
}

func TestExpenseAndRefundRaceForTheSameFunds(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	results := race(
		func() outcome { _, created, err := f.expense(f.key(1), 70_000); return outcome{err, created} },
		func() outcome { _, created, err := f.refund(f.key(2), f.alice, 60_000); return outcome{err, created} },
	)
	if successes(results) != 1 {
		t.Fatalf("results %+v, want exactly one success", results)
	}
	for _, r := range results {
		if r.err != nil && !errors.Is(r.err, ErrInsufficientBalance) {
			t.Fatalf("the loser failed with %v", r.err)
		}
	}
	if got := f.balance(t); got != 30_000 && got != 40_000 {
		t.Fatalf("balance %d, want 30000 or 40000", got)
	}
	if f.count(t, "SELECT count(*) FROM outflows") != 1 || f.count(t, "SELECT count(*) FROM audit_events WHERE action IN ('expense.recorded', 'refund.recorded')") != 1 {
		t.Fatal("the winner must leave one outflow and one audit event")
	}
}

func TestTwoRefundsRaceAgainstOneCredit(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	f.deposit(f.bob, 1_000_000)
	results := race(
		func() outcome { _, created, err := f.refund(f.key(1), f.alice, 60_000); return outcome{err, created} },
		func() outcome { _, created, err := f.refund(f.key(2), f.alice, 60_000); return outcome{err, created} },
	)
	if successes(results) != 1 {
		t.Fatalf("results %+v, want exactly one success", results)
	}
	for _, r := range results {
		if r.err != nil && !errors.Is(r.err, ErrInsufficientCredit) {
			t.Fatalf("the loser failed with %v", r.err)
		}
	}
	if got := f.count(t, "SELECT count(*) FROM refunds WHERE member_id = $1", f.alice); got != 1 {
		t.Fatalf("%d refunds stored", got)
	}
}

func TestWinnersReplayWithTheirOriginalKeys(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	expense, created, err := f.expense(f.key(1), 30_000)
	if err != nil || !created {
		t.Fatalf("expense: %v %v", created, err)
	}
	refund, created, err := f.refund(f.key(2), f.alice, 40_000)
	if err != nil || !created {
		t.Fatalf("refund: %v %v", created, err)
	}
	if f.balance(t) != 30_000 {
		t.Fatalf("balance %d", f.balance(t))
	}
	f.deposit(f.bob, 1_000)
	replayedExpense, created, err := f.expense(f.key(1), 30_000)
	if err != nil || created || replayedExpense.ID != expense.ID || !replayedExpense.ConfirmedAt.Equal(expense.ConfirmedAt) {
		t.Fatalf("expense replay: %+v %v %v", replayedExpense, created, err)
	}
	replayedRefund, created, err := f.refund(f.key(2), f.alice, 40_000)
	if err != nil || created || replayedRefund.ID != refund.ID {
		t.Fatalf("refund replay: %+v %v %v", replayedRefund, created, err)
	}
	if f.balance(t) != 31_000 || f.count(t, "SELECT count(*) FROM outflows") != 2 {
		t.Fatal("a replay moved the totals")
	}
}

func TestReplayIsAnsweredEvenWhenFundsNoLongerCoverIt(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	first, _, err := f.expense(f.key(1), 100_000)
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := f.expense(f.key(1), 100_000)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay with an empty fund: %+v %v %v", again, created, err)
	}
}

func TestRefundReplayIsAnsweredEvenWhenCreditIsSpent(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	first, _, err := f.refund(f.key(1), f.alice, 80_000)
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := f.refund(f.key(1), f.alice, 80_000)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay with spent Credit: %+v %v %v", again, created, err)
	}
	if got := f.count(t, "SELECT count(*) FROM refunds"); got != 1 {
		t.Fatalf("%d refunds stored", got)
	}
}

func TestConcurrentRetriesUnderOneKeyCreateOnce(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	calls := make([]func() outcome, 10)
	for i := range calls {
		calls[i] = func() outcome { _, created, err := f.expense(f.key(1), 1_000); return outcome{err, created} }
	}
	results := race(calls...)
	created := 0
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("a retry failed: %v", r.err)
		}
		if r.created {
			created++
		}
	}
	if created != 1 || f.count(t, "SELECT count(*) FROM expenses") != 1 || f.balance(t) != 99_000 {
		t.Fatalf("created=%d expenses=%d balance=%d", created, f.count(t, "SELECT count(*) FROM expenses"), f.balance(t))
	}
}

func TestChangedInputUnderOneKeyConflicts(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	if _, _, err := f.expense(f.key(1), 1_000, pngUpload(t)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.expense(f.key(1), 1_001, pngUpload(t)); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed amount: %v", err)
	}
	if _, _, err := f.expense(f.key(1), 1_000, upload{"proof", "application/pdf", samplePDF()}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different proof bytes: %v", err)
	}
	if _, _, err := f.refund(f.key(1), f.alice, 5_000); err != nil {
		t.Fatalf("a refund may reuse an expense key: %v", err)
	}
	if _, _, err := f.refund(f.key(1), f.alice, 5_001); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed refund amount: %v", err)
	}
}

func TestEqualLimitsPass(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	if _, _, err := f.refund(f.key(1), f.alice, 80_000); err != nil {
		t.Fatalf("refund equal to the Credit: %v", err)
	}
	if _, _, err := f.expense(f.key(2), 20_000); err != nil {
		t.Fatalf("expense equal to the Balance: %v", err)
	}
	if f.balance(t) != 0 {
		t.Fatalf("balance %d", f.balance(t))
	}
	if _, _, err := f.expense(f.key(3), 1); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expense past an empty fund: %v", err)
	}
}

func TestRefundChecksCreditThenBalance(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	if _, _, err := f.refund(f.key(1), f.alice, 80_001); !errors.Is(err, ErrInsufficientCredit) {
		t.Fatalf("over the Credit: %v", err)
	}
	if _, _, err := f.expense(f.key(2), 90_000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.refund(f.key(3), f.alice, 10_001); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("over the Balance: %v", err)
	}
}

func TestMissingRateWithholdsCreditAndKeepsTheKey(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	f.exec("TRUNCATE dues_rates")
	if _, _, err := f.refund(f.key(1), f.alice, 1); !errors.Is(err, ErrCreditUnavailable) {
		t.Fatalf("without a rate: %v", err)
	}
	if f.count(t, "SELECT count(*) FROM refunds") != 0 {
		t.Fatal("a refused refund consumed its key")
	}
	f.exec(`INSERT INTO dues_rates (from_period, amount, actor_id) VALUES ($1, 20000, $2)`, f.joined, f.admin)
	if _, created, err := f.refund(f.key(1), f.alice, 1); err != nil || !created {
		t.Fatalf("same key after the rate is filled: %v %v", created, err)
	}
}

func TestAFailedExpenseConsumesNoKey(t *testing.T) {
	f := newFixture(t)
	if _, _, err := f.expense(f.key(1), 5_000); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("empty fund: %v", err)
	}
	f.deposit(f.alice, 100_000)
	if _, created, err := f.expense(f.key(1), 5_000); err != nil || !created {
		t.Fatalf("same key once funds exist: %v %v", created, err)
	}
}

func TestRefundMemberStates(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	for name, tc := range map[string]struct {
		member string
		want   error
	}{
		"unknown member":       {"00000000-0000-4000-8000-0000000000ff", ErrNotFound},
		"the admin":            {f.admin, ErrNotFound},
		"pending registration": {f.pending, ErrNotApproved},
	} {
		if _, _, err := f.refund(f.key(1), tc.member, 1); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	f.exec("UPDATE users SET status = 'inactive' WHERE id = $1", f.alice)
	f.exec(`INSERT INTO member_changes (member_id, kind, actor_id, status_before, status_after) VALUES ($1, 'deactivated', $2, 'active', 'inactive')`, f.alice, f.admin)
	if _, created, err := f.refund(f.key(2), f.alice, 50_000); err != nil || !created {
		t.Fatalf("inactive member: %v %v", created, err)
	}
}

func TestInactiveMemberWithARatelessMonthBeforeDepartureHasNoCredit(t *testing.T) {
	f := newFixture(t)
	joined := f.joined.AddDate(0, -3, 0)
	departed := f.joined.AddDate(0, -2, 14)
	dave := f.insertUser("dave", "member", "active", &joined)
	f.deposit(dave, 100_000)
	f.exec("UPDATE users SET status = 'inactive' WHERE id = $1", dave)
	f.exec(`INSERT INTO member_changes (member_id, kind, actor_id, confirmed_at, status_before, status_after) VALUES ($1, 'deactivated', $2, $3, 'active', 'inactive')`, dave, f.admin, departed)
	if _, _, err := f.refund(f.key(1), dave, 1); !errors.Is(err, ErrCreditUnavailable) {
		t.Fatalf("a chargeable month before departure has no rate: %v", err)
	}
	if f.count(t, "SELECT count(*) FROM refunds") != 0 {
		t.Fatal("a refused refund was recorded")
	}
}

func TestEarlierRefundsLowerTheCredit(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	if _, _, err := f.refund(f.key(1), f.alice, 50_000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.refund(f.key(2), f.alice, 30_001); !errors.Is(err, ErrInsufficientCredit) {
		t.Fatalf("past the remaining Credit: %v", err)
	}
	if _, _, err := f.refund(f.key(3), f.alice, 30_000); err != nil {
		t.Fatalf("the remaining Credit: %v", err)
	}
}

func TestRefundWaitsForALifecycleCommandOnTheMember(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "SELECT 1 FROM users WHERE id = $1 FOR UPDATE", f.alice); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := f.refund(f.key(1), f.alice, 1_000); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("the refund finished while the member row was locked: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("after the lock was released: %v", err)
	}
}

func TestAFailedAuditWriteRollsBackTheExpenseAndItsProof(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	f.exec(`CREATE FUNCTION refuse_event() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit refused'; END $$`)
	f.exec(`CREATE TRIGGER refuse_event BEFORE INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'expense.recorded') EXECUTE FUNCTION refuse_event()`)
	if _, _, err := f.expense(f.key(1), 5_000, pngUpload(t)); err == nil {
		t.Fatal("the audit failure was swallowed")
	}
	for _, table := range []string{"expenses", "expense_proofs", "outflows"} {
		if n := f.count(t, "SELECT count(*) FROM "+table); n != 0 {
			t.Errorf("%s holds %d rows after the rollback", table, n)
		}
	}
	f.exec("DROP TRIGGER refuse_event ON audit_events")
	if _, created, err := f.expense(f.key(1), 5_000, pngUpload(t)); err != nil || !created {
		t.Fatalf("same key after the rollback: %v %v", created, err)
	}
}

func TestExpenseProofRoundTrip(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	with, _, err := f.expense(f.key(1), 1_000, pngUpload(t))
	if err != nil || !with.HasProof {
		t.Fatalf("%+v %v", with, err)
	}
	without, _, err := f.expense(f.key(2), 1_000)
	if err != nil || without.HasProof {
		t.Fatalf("%+v %v", without, err)
	}
	file, err := f.repo.ExpenseProof(f.ctx, with.ID)
	if err != nil || file.MIME != "image/png" || len(file.Content) == 0 {
		t.Fatalf("%+v %v", file, err)
	}
	if _, err := f.repo.ExpenseProof(f.ctx, without.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expense without proof: %v", err)
	}
	if _, err := f.repo.ExpenseProof(f.ctx, "00000000-0000-4000-8000-0000000000ff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown expense: %v", err)
	}
}

func TestFinalRecordsRefuseChange(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	expense, _, err := f.expense(f.key(1), 1_000, pngUpload(t))
	if err != nil {
		t.Fatal(err)
	}
	refund, _, err := f.refund(f.key(2), f.alice, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"UPDATE expenses SET amount = 2 WHERE id = '" + expense.ID + "'",
		"DELETE FROM expenses WHERE id = '" + expense.ID + "'",
		"DELETE FROM expense_proofs WHERE expense_id = '" + expense.ID + "'",
		"UPDATE refunds SET amount = 2 WHERE id = '" + refund.ID + "'",
		"DELETE FROM refunds WHERE id = '" + refund.ID + "'",
		"UPDATE outflows SET amount = 2",
		"DELETE FROM outflows",
	} {
		if _, err := f.pool.Exec(f.ctx, statement); err == nil {
			t.Errorf("%s was allowed", statement)
		}
	}
}

func TestOutflowShapeConstraints(t *testing.T) {
	f := newFixture(t)
	f.deposit(f.alice, 100_000)
	expense, _, err := f.expense(f.key(1), 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "INSERT INTO outflows (expense_id, member_id, amount, confirmed_at) VALUES ($1, $2, 5, now())", expense.ID, f.alice); err == nil {
		t.Error("an outflow of an expense named a member")
	}
	if _, err := f.pool.Exec(f.ctx, "INSERT INTO outflows (expense_id, amount, confirmed_at) VALUES ($1, 5, now())", expense.ID); err == nil {
		t.Error("an expense got a second outflow")
	}
}
