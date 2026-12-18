//go:build integration

package rates

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/dues"
)

type fixture struct {
	repo  Repository
	pool  *pgxpool.Pool
	ctx   context.Context
	admin string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	f := fixture{repo: NewRepository(pool), pool: pool, ctx: context.Background()}
	if err := pool.QueryRow(f.ctx, `INSERT INTO users (username, password_hash, role, name, status) VALUES ('admin', 'x', 'admin', 'Admin', 'active') RETURNING id`).Scan(&f.admin); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSetStoresTheRateWithItsAuditEventAtomically(t *testing.T) {
	f := newFixture(t)
	entry, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar)
	if err != nil || entry.Seq == 0 || entry.RecordedAt.IsZero() {
		t.Fatalf("entry = %+v, error = %v", entry, err)
	}
	schedule, err := f.repo.Schedule(f.ctx)
	if err != nil || len(schedule) != 1 || schedule[0].From != jan || schedule[0].Amount != 100 {
		t.Fatalf("schedule = %+v, error = %v", schedule, err)
	}
	if n := f.count(t, "SELECT count(*) FROM audit_events WHERE action = 'dues_rate.set' AND actor_id = $1 AND details->>'effective_month' = '2026-01'", f.admin); n != 1 {
		t.Fatalf("audit events = %d", n)
	}
}

func TestReplayWritesNoRowAndNoAuditEvent(t *testing.T) {
	f := newFixture(t)
	first, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar)
	if err != nil || again.Seq != first.Seq || !again.RecordedAt.Equal(first.RecordedAt) {
		t.Fatalf("replay = %+v, error = %v", again, err)
	}
	if rows, events := f.count(t, "SELECT count(*) FROM dues_rates"), f.count(t, "SELECT count(*) FROM audit_events WHERE action = 'dues_rate.set'"); rows != 1 || events != 1 {
		t.Fatalf("rows %d, events %d", rows, events)
	}
}

func TestChangingACoveredMonthFailsAndLeavesTheScheduleUntouched(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Set(f.ctx, f.admin, jan, 120, mar); !errors.Is(err, dues.ErrRateLocked) {
		t.Fatalf("overwrite error = %v", err)
	}
	if _, err := f.repo.Set(f.ctx, f.admin, mar, 120, mar); !errors.Is(err, dues.ErrRateLocked) {
		t.Fatalf("current month error = %v", err)
	}
	if rows, events := f.count(t, "SELECT count(*) FROM dues_rates"), f.count(t, "SELECT count(*) FROM audit_events"); rows != 1 || events != 1 {
		t.Fatalf("rows %d, events %d", rows, events)
	}
}

func TestAFutureRateIsReplacedAndTheHistoryKeepsBothEntries(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Set(f.ctx, f.admin, jun, 150, mar); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Set(f.ctx, f.admin, jun, 160, mar); err != nil {
		t.Fatal(err)
	}
	schedule, err := f.repo.Schedule(f.ctx)
	if err != nil || len(schedule) != 1 || schedule[0].Amount != 160 {
		t.Fatalf("schedule = %+v, error = %v", schedule, err)
	}
	if n := f.count(t, "SELECT count(*) FROM dues_rates"); n != 2 {
		t.Fatalf("history rows = %d", n)
	}
	if n := f.count(t, "SELECT count(*) FROM audit_events WHERE details->>'previous_amount' = '150'"); n != 1 {
		t.Fatalf("replace event count = %d", n)
	}
}

func TestMissingMonthsCanBeFilledAfterALaterRate(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Set(f.ctx, f.admin, mar, 120, mar); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar); err != nil {
		t.Fatalf("fill error = %v", err)
	}
}

func TestRateHistoryRowsAreFinal(t *testing.T) {
	f := newFixture(t)
	if _, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE dues_rates SET amount = 1"); err == nil {
		t.Fatal("a rate row was updated")
	}
	if _, err := f.pool.Exec(f.ctx, "DELETE FROM dues_rates"); err == nil {
		t.Fatal("a rate row was deleted")
	}
}

func TestConcurrentIdenticalWritesStoreOneRate(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar); err != nil {
				t.Errorf("set: %v", err)
			}
		}()
	}
	wg.Wait()
	if rows, events := f.count(t, "SELECT count(*) FROM dues_rates"), f.count(t, "SELECT count(*) FROM audit_events"); rows != 1 || events != 1 {
		t.Fatalf("rows %d, events %d", rows, events)
	}
}

func TestRateWriteWaitsForTheFundLock(t *testing.T) {
	f := newFixture(t)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, database.FundLock); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar)
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("the rate write did not wait for the fund lock")
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAFailedAuditWriteRollsBackTheRate(t *testing.T) {
	f := newFixture(t)
	for _, statement := range []string{
		`CREATE FUNCTION refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit is unavailable'; END $$`,
		"CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_audit()",
	} {
		if _, err := f.pool.Exec(f.ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.repo.Set(f.ctx, f.admin, jan, 100, mar); err == nil {
		t.Fatal("rate was saved without an audit event")
	}
	if rows := f.count(t, "SELECT count(*) FROM dues_rates"); rows != 0 {
		t.Fatalf("rate rows = %d", rows)
	}
}
