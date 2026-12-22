//go:build integration

package status

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

func TestSnapshotFeedsTheAprilExample(t *testing.T) {
	pool, _ := dbtest.Migrated(t)
	ctx := context.Background()
	var admin, alice string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, name, status) VALUES ('admin', 'x', 'admin', 'Admin', 'active') RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, name, status, joined_period) VALUES ('alice', 'x', 'member', 'Alice', 'active', '2026-04-01') RETURNING id`).Scan(&alice); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (username, password_hash, role, name, status) VALUES ('pending', 'x', 'member', 'Pending', 'pending')`); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO member_changes (member_id, kind, actor_id, confirmed_at, status_before, status_after, joined_after)
		VALUES ($1, 'approved', $2, '2026-04-01 00:01:00+07', 'pending', 'active', '2026-04-01')`, alice, admin)
	exec(`INSERT INTO dues_rates (from_period, amount, actor_id, recorded_at) VALUES ('2026-04-01', 200000, $1, '2026-03-01 09:00:00+07')`, admin)
	exec(`INSERT INTO settings_changes (actor_id, confirmed_at, app_name, reminder_day) VALUES ($1, '2026-03-02 09:00:00+07', 'Fund Storage', 25)`, admin)
	exec(`INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, submitted_at, confirmed_payment_date, reviewer_id, reviewed_at)
		VALUES ($1, gen_random_uuid(), decode(repeat('00', 32), 'hex'), 50000, 'cash', '2026-04-20', 'verified', 'none', '2026-04-20 09:00:00+07', '2026-04-20', $2, '2026-04-20 10:00:00+07')`, alice, admin)
	exec(`INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, submitted_at)
		VALUES ($1, gen_random_uuid(), decode(repeat('01', 32), 'hex'), 150000, 'cash', '2026-04-24', 'pending', 'none', '2026-04-24 09:00:00+07')`, alice)

	snapshot, err := NewRepository(pool).Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Members) != 1 || snapshot.Members[0].ID != alice || snapshot.Members[0].Status != "active" || snapshot.Members[0].JoinedPeriod != "2026-04" || snapshot.At.IsZero() {
		t.Fatalf("member snapshot = %+v", snapshot.Members)
	}
	cutoff := time.Date(2026, time.April, 25, 12, 0, 0, 0, time.FixedZone("WIB", 7*60*60))
	rows, err := Compute(snapshot, apr, cutoff, cutoff)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v, error = %v", rows, err)
	}
	row := rows[0]
	if row.MemberID != alice || row.Status != Partial || *row.Outstanding != 150000 || !*row.Reminder {
		t.Fatalf("row = %+v", row)
	}
	w := get(NewRepository(pool), "/api/v1/members", "admin")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"`+alice+`"`) || strings.Contains(w.Body.String(), `"name":"Pending"`) {
		t.Fatalf("directory = %d %s", w.Code, w.Body)
	}
	w = get(NewRepository(pool), "/api/v1/members/"+alice+"/statement?as_of=2026-04-25", "admin")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"outstanding_total":150000`) || !strings.Contains(w.Body.String(), `"credit":0`) {
		t.Fatalf("statement = %d %s", w.Code, w.Body)
	}
}
