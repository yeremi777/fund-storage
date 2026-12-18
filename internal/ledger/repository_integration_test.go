//go:build integration

package ledger

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
)

type fixture struct {
	pool    *pgxpool.Pool
	ctx     context.Context
	admin   string
	members [2]string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	f := fixture{pool: pool, ctx: context.Background()}
	insert := func(username, role, status string) string {
		var id string
		joined := "2026-01-01"
		if role == "admin" {
			joined = ""
		}
		if err := pool.QueryRow(f.ctx, `INSERT INTO users (username, password_hash, role, name, status, joined_period)
			VALUES ($1, 'x', $2, initcap($1), $3, NULLIF($4, '')::date) RETURNING id::text`, username, role, status, joined).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.admin = insert("admin", "admin", "active")
	f.members = [2]string{insert("alice", "member", "active"), insert("bob", "member", "active")}
	return f
}

type rower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (f fixture) insert(t *testing.T, q rower, sql string, args ...any) string {
	t.Helper()
	var id string
	if err := q.QueryRow(f.ctx, sql, args...).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f fixture) deposit(t *testing.T, q rower, member string, amount int64, paid, confirmed string) string {
	t.Helper()
	id := f.insert(t, q, `INSERT INTO deposits (member_id, idempotency_key, request_digest, amount, method, payment_date, status, proof_status, reviewer_id, reviewed_at, confirmed_payment_date)
		VALUES ($1, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), $2, 'cash', $3, 'verified', 'none', $4, $5, $3) RETURNING id::text`, member, amount, day(paid), f.admin, at(confirmed))
	f.insert(t, q, "INSERT INTO inflows (deposit_id, member_id, amount, confirmed_at) VALUES ($1, $2, $3, $4) RETURNING seq::text", id, member, amount, at(confirmed))
	return id
}

func (f fixture) expense(t *testing.T, q rower, amount int64, spent, confirmed string) string {
	t.Helper()
	id := f.insert(t, q, `INSERT INTO expenses (actor_id, idempotency_key, request_digest, amount, category, recipient, description, expense_date, confirmed_at)
		VALUES ($1, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), $2, 'food', 'Warung Sari', 'Team lunch', $3, $4) RETURNING id::text`, f.admin, amount, day(spent), at(confirmed))
	f.insert(t, q, "INSERT INTO outflows (expense_id, amount, confirmed_at) VALUES ($1, $2, $3) RETURNING seq::text", id, amount, at(confirmed))
	return id
}

func (f fixture) refund(t *testing.T, q rower, member string, amount int64, paid, confirmed string) string {
	t.Helper()
	id := f.insert(t, q, `INSERT INTO refunds (member_id, actor_id, idempotency_key, request_digest, amount, refund_date, confirmed_at)
		VALUES ($1, $2, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), $3, $4, $5) RETURNING id::text`, member, f.admin, amount, day(paid), at(confirmed))
	f.insert(t, q, "INSERT INTO outflows (refund_id, member_id, amount, confirmed_at) VALUES ($1, $2, $3, $4) RETURNING seq::text", id, member, amount, at(confirmed))
	return id
}

func (f fixture) seedApril(t *testing.T) {
	t.Helper()
	f.deposit(t, f.pool, f.members[0], 300000, "2026-03-31", "2026-04-01T10:00:00+07:00")
	f.expense(t, f.pool, 80000, "2026-04-02", "2026-04-02T10:00:00+07:00")
	f.deposit(t, f.pool, f.members[1], 120000, "2026-04-03", "2026-04-03T10:00:00+07:00")
	f.refund(t, f.pool, f.members[0], 50000, "2026-04-04", "2026-04-04T10:00:00+07:00")
}

func (f fixture) statement(t *testing.T, cutoff string, filter Filter) Statement {
	t.Helper()
	snap, err := NewRepository(f.pool).Snapshot(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return Build(snap.Entries, at(cutoff), filter)
}

func TestStoredEntriesReproduceTheAprilExample(t *testing.T) {
	f := newFixture(t)
	f.seedApril(t)
	st := f.statement(t, "2026-04-05T00:00:00+07:00", Filter{})
	if got := balances(st.Entries); !slices.Equal(got, []int64{300000, 220000, 340000, 290000}) || st.Closing != 290000 {
		t.Fatalf("balances %v closing %d", got, st.Closing)
	}
	first, last := st.Entries[0], st.Entries[3]
	if first.Description != "Deposit in cash" || first.Date.Format(time.DateOnly) != "2026-03-31" || deref(first.MemberName) != "Alice" || first.LedgerID() == last.LedgerID() {
		t.Fatalf("%+v", first)
	}
	if exp := st.Entries[1]; exp.Description != "Team lunch (Food, Warung Sari)" || exp.MemberID != nil || exp.Outflow != 80000 {
		t.Fatalf("%+v", exp)
	}
	if last.Kind != KindRefund || deref(last.MemberID) != f.members[0] || last.Description != "Refund" {
		t.Fatalf("%+v", last)
	}
	filtered := f.statement(t, "2026-04-05T00:00:00+07:00", Filter{Year: 2026, Month: 4, MemberID: f.members[0]})
	if len(filtered.Entries) != 2 || filtered.Inflow != 300000 || filtered.Outflow != 50000 || filtered.Closing != 290000 || filtered.Entries[1].Balance != 290000 {
		t.Fatalf("%+v", filtered)
	}
	if upTo := f.statement(t, "2026-04-04T00:00:00+07:00", Filter{}); upTo.Closing != 340000 {
		t.Fatalf("closing %d", upTo.Closing)
	}
}

func TestEqualInstantsHaveUniqueOrderedLedgerIDs(t *testing.T) {
	f := newFixture(t)
	const instant = "2026-04-01T10:00:00+07:00"
	f.expense(t, f.pool, 50, "2026-04-01", instant)
	f.deposit(t, f.pool, f.members[0], 40000, "2026-04-01", instant)
	f.deposit(t, f.pool, f.members[1], 60000, "2026-04-01", instant)
	st := f.statement(t, "2026-04-02T00:00:00+07:00", Filter{})
	var ids []string
	for _, e := range st.Entries {
		ids = append(ids, e.LedgerID())
	}
	if len(st.Entries) != 3 || st.Entries[2].Kind != KindExpense || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 3 {
		t.Fatalf("order %v", ids)
	}
}

func TestSnapshotWaitsForAPostingInFlight(t *testing.T) {
	f := newFixture(t)
	f.deposit(t, f.pool, f.members[0], 1000, "2026-04-01", "2026-04-01T10:00:00+07:00")
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "SELECT pg_advisory_xact_lock(hashtextextended('fund', 0))"); err != nil {
		t.Fatal(err)
	}
	f.deposit(t, tx, f.members[1], 2000, "2026-04-02", "2026-04-02T10:00:00+07:00")
	done := make(chan Snapshot, 1)
	go func() {
		snap, err := NewRepository(f.pool).Snapshot(f.ctx)
		if err != nil {
			t.Error(err)
		}
		done <- snap
	}()
	select {
	case <-done:
		t.Fatal("snapshot returned while a posting was uncommitted")
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	snap := <-done
	if len(snap.Entries) != 2 {
		t.Fatalf("%d entries after the posting committed", len(snap.Entries))
	}
}

func TestReportsReadTheStoredLedger(t *testing.T) {
	f := newFixture(t)
	f.seedApril(t)
	h := NewHandler(NewRepository(f.pool), fakeRequire)
	h.now = func() time.Time { return at("2026-04-10T12:00:00+07:00") }
	mux := http.NewServeMux()
	h.Register(mux)
	for _, format := range []string{"pdf", "xlsx"} {
		w := get(mux, "/api/v1/reports?format="+format+"&as_of=2026-04-04&member_id="+f.members[0], "alice")
		if w.Code != http.StatusOK || w.Body.Len() == 0 {
			t.Fatalf("%s: %d %s", format, w.Code, w.Body.String())
		}
	}
	api := decode(t, get(mux, "/api/v1/ledger?as_of=2026-04-04&member_id="+f.members[0], "alice"))
	if api["closing_balance"] != 290000.0 || len(api["entries"].([]any)) != 2 {
		t.Fatalf("%v", api)
	}
}

func TestInactiveUserSessionIsRejected(t *testing.T) {
	f := newFixture(t)
	authHandler := auth.NewHandler(auth.NewRepository(f.pool), bytes.Repeat([]byte("s"), 32))
	mux := http.NewServeMux()
	authHandler.Register(mux)
	NewHandler(NewRepository(f.pool), authHandler.Require).Register(mux)
	send := func(method, target, body string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := send(http.MethodPost, "/api/v1/auth/register", `{"username":"carol","password":"correct horse","name":"Carol"}`); w.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE users SET status = 'active', joined_period = '2026-01-01' WHERE username = 'carol'"); err != nil {
		t.Fatal(err)
	}
	w := send(http.MethodPost, "/api/v1/auth/login", `{"username":"carol","password":"correct horse"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	login := decode(t, w)
	session := []string{"Authorization", "Bearer " + login["access_token"].(string), "x-session-hash", login["session_hash"].(string)}
	targets := []string{"/api/v1/ledger", "/api/v1/reports?format=pdf"}
	for _, target := range targets {
		if w := send(http.MethodGet, target, "", session...); w.Code != http.StatusOK {
			t.Fatalf("active %s: %d %s", target, w.Code, w.Body.String())
		}
	}
	if _, err := f.pool.Exec(f.ctx, "UPDATE users SET status = 'inactive' WHERE username = 'carol'"); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		wantError(t, send(http.MethodGet, target, "", session...), http.StatusUnauthorized, "UNAUTHENTICATED")
	}
}
