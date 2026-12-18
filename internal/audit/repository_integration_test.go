//go:build integration

package audit

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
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

func (f fixture) insertEvents(t *testing.T, n int, at time.Time) {
	t.Helper()
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO audit_events (actor_id, action, target_type, target_id, details, confirmed_at)
		SELECT $1, 'test.event', 'user', $1, '{}', $2 FROM generate_series(1, $3)`, f.admin, at, n); err != nil {
		t.Fatal(err)
	}
}

func TestPagesWithEqualTimestampsHaveDisjointIDsAndCoverEveryEvent(t *testing.T) {
	f := newFixture(t)
	f.insertEvents(t, 7, time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	seen := map[int64]bool{}
	var after *Cursor
	pages := 0
	for {
		report, err := f.repo.List(f.ctx, 3, after)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range report.Events {
			if seen[e.ID] {
				t.Fatalf("event %d appeared on two pages", e.ID)
			}
			seen[e.ID] = true
		}
		pages++
		if !report.More {
			break
		}
		last := report.Events[len(report.Events)-1]
		after = &Cursor{At: last.ConfirmedAt, ID: last.ID}
	}
	if len(seen) != 7 || pages != 3 {
		t.Fatalf("events %d, pages %d", len(seen), pages)
	}
}

func TestEventsComeNewestFirst(t *testing.T) {
	f := newFixture(t)
	f.insertEvents(t, 1, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	f.insertEvents(t, 1, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	report, err := f.repo.List(f.ctx, 10, nil)
	if err != nil || len(report.Events) != 2 || !report.Events[0].ConfirmedAt.After(report.Events[1].ConfirmedAt) || report.More {
		t.Fatalf("report = %+v, error = %v", report, err)
	}
}

func TestFailedSignInsCountOnlyTheLast24HoursAndSurviveALaterSuccess(t *testing.T) {
	f := newFixture(t)
	hash := make([]byte, 32)
	for _, row := range []struct {
		success bool
		age     string
	}{{false, "1 hour"}, {false, "23 hours"}, {false, "25 hours"}, {true, "30 minutes"}} {
		if _, err := f.pool.Exec(f.ctx, "INSERT INTO user_login_attempts (username, ip_hash, success, created_at) VALUES ('andi', $1, $2, now() - $3::interval)", hash, row.success, row.age); err != nil {
			t.Fatal(err)
		}
	}
	report, err := f.repo.List(f.ctx, 10, nil)
	if err != nil || report.FailedSignIns != 2 {
		t.Fatalf("failed sign-ins = %d, error = %v", report.FailedSignIns, err)
	}
}

func TestAuditEventsAreAppendOnly(t *testing.T) {
	f := newFixture(t)
	f.insertEvents(t, 1, time.Now())
	if _, err := f.pool.Exec(f.ctx, "UPDATE audit_events SET action = 'x'"); err == nil {
		t.Fatal("an event was updated")
	}
	if _, err := f.pool.Exec(f.ctx, "DELETE FROM audit_events"); err == nil {
		t.Fatal("an event was deleted")
	}
}

func TestAnEventWithoutATargetIsStoredAndListed(t *testing.T) {
	f := newFixture(t)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Record(f.ctx, tx, Entry{ActorID: f.admin, Action: "dues_rate.set", TargetType: "dues_rate", Details: map[string]any{"amount": 100}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	report, err := f.repo.List(f.ctx, 10, nil)
	if err != nil || len(report.Events) != 1 || report.Events[0].TargetID != nil {
		t.Fatalf("report = %+v, error = %v", report, err)
	}
}
