//go:build integration

package auth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

var (
	december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	november = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	october  = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
)

func approvedMember(t *testing.T, r Repository, ctx context.Context, username, adminID string) User {
	t.Helper()
	pending, err := r.CreatePending(ctx, NewUser{Username: username, PasswordHash: testHash(), Name: username})
	if err != nil {
		t.Fatal(err)
	}
	member, err := r.Approve(ctx, pending.ID, november, adminID)
	if err != nil {
		t.Fatal(err)
	}
	return member
}

type recordedChange struct {
	Kind, StatusAfter string
	Actor             *string
	JoinedBefore      *string
	JoinedAfter       *string
	Assumed           bool
}

func recordedChanges(t *testing.T, r Repository, ctx context.Context, memberID string) []recordedChange {
	t.Helper()
	rows, err := r.pool.Query(ctx, `SELECT kind, status_after, actor_id::text, to_char(joined_before, 'YYYY-MM'), to_char(joined_after, 'YYYY-MM'), assumed_continuous
		FROM member_changes WHERE member_id = $1 ORDER BY seq`, memberID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []recordedChange
	for rows.Next() {
		var c recordedChange
		if err := rows.Scan(&c.Kind, &c.StatusAfter, &c.Actor, &c.JoinedBefore, &c.JoinedAfter, &c.Assumed); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func liveSessions(t *testing.T, r Repository, ctx context.Context, memberID string) int {
	t.Helper()
	var n int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM user_sessions WHERE user_id = $1 AND revoked_at IS NULL", memberID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestApprovalRecordsTheAdminAndTheChosenMonth(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	got := recordedChanges(t, r, ctx, member.ID)
	if len(got) != 1 || got[0].Kind != "approved" || got[0].Actor == nil || *got[0].Actor != adminID || *got[0].JoinedAfter != "2026-11" || got[0].JoinedBefore != nil || got[0].Assumed {
		t.Fatalf("changes = %+v", got)
	}
}

func TestCorrectionRecordsBeforeAndAfterMonthsOnce(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)

	corrected, err := r.SetJoinedPeriod(ctx, member.ID, october, adminID)
	if err != nil || corrected.JoinedPeriod == nil || *corrected.JoinedPeriod != "2026-10" || corrected.Status != StatusActive {
		t.Fatalf("corrected = %+v, error = %v", corrected, err)
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, october, adminID); err != nil {
		t.Fatal(err)
	}
	got := recordedChanges(t, r, ctx, member.ID)
	if len(got) != 2 || got[1].Kind != "joined_corrected" || *got[1].JoinedBefore != "2026-11" || *got[1].JoinedAfter != "2026-10" {
		t.Fatalf("changes = %+v", got)
	}
}

func TestJoinedPeriodIsBoundedByTheFirstClosedPeriod(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	if _, err := r.SetStatus(ctx, member.ID, StatusInactive, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE member_changes SET confirmed_at = $2 WHERE member_id = $1 AND kind = 'deactivated'", member.ID, time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, december, adminID); !errors.Is(err, ErrAfterDeparture) {
		t.Fatalf("month after the departure error = %v", err)
	}
	if got, err := r.SetJoinedPeriod(ctx, member.ID, november, adminID); err != nil || got.Status != StatusInactive {
		t.Fatalf("departure month = %+v, error = %v", got, err)
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, october, adminID); err != nil {
		t.Fatalf("earlier month error = %v", err)
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusActive, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, december, adminID); !errors.Is(err, ErrAfterDeparture) {
		t.Fatalf("the closed first period still bounds the month after a return: %v", err)
	}
}

func TestMemberCommandsRefuseTheAdminUnknownIDsAndRegistrations(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	pending, err := r.CreatePending(ctx, NewUser{Username: "budi", PasswordHash: "hash", Name: "Budi"})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		id  string
		err error
	}{
		"admin":   {adminID, ErrNotFound},
		"unknown": {"00000000-0000-4000-8000-0000000000ff", ErrNotFound},
		"pending": {pending.ID, ErrNotApproved},
	} {
		if _, err := r.SetStatus(ctx, tc.id, StatusInactive, adminID); !errors.Is(err, tc.err) {
			t.Fatalf("%s status error = %v", name, err)
		}
		if _, err := r.SetJoinedPeriod(ctx, tc.id, october, adminID); !errors.Is(err, tc.err) {
			t.Fatalf("%s joined period error = %v", name, err)
		}
	}
	if got := recordedChanges(t, r, ctx, pending.ID); len(got) != 0 {
		t.Fatalf("a refused command wrote %+v", got)
	}
}

func TestDeactivationRevokesSessionsForGoodAndRepeatsWriteNothing(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	future := time.Now().Add(time.Hour)
	for _, b := range []byte{1, 2} {
		if err := r.CreateSession(ctx, member.ID, digestOf(b), future); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := r.SetStatus(ctx, member.ID, StatusActive, adminID); err != nil || got.Status != StatusActive || liveSessions(t, r, ctx, member.ID) != 2 {
		t.Fatalf("repeated activation = %+v, error = %v", got, err)
	}
	for range 2 {
		if got, err := r.SetStatus(ctx, member.ID, StatusInactive, adminID); err != nil || got.Status != StatusInactive {
			t.Fatalf("deactivation = %+v, error = %v", got, err)
		}
	}
	if err := r.CreateSession(ctx, member.ID, digestOf(3), future); !errors.Is(err, ErrInactive) {
		t.Fatalf("sign-in while inactive error = %v", err)
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusActive, adminID); err != nil {
		t.Fatal(err)
	}
	for _, b := range []byte{1, 2} {
		if _, err := r.SessionUser(ctx, member.ID, digestOf(b)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("session %d survived the deactivation: %v", b, err)
		}
	}
	if err := r.CreateSession(ctx, member.ID, digestOf(4), future); err != nil {
		t.Fatalf("sign-in after the return: %v", err)
	}
	got := recordedChanges(t, r, ctx, member.ID)
	if len(got) != 3 || got[1].Kind != "deactivated" || got[2].Kind != "reactivated" || *got[1].Actor != adminID {
		t.Fatalf("changes = %+v", got)
	}
}

func TestConcurrentDeactivationsRaceSignInsWithoutLeavingASession(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	future := time.Now().Add(time.Hour)
	if err := r.CreateSession(ctx, member.ID, digestOf(200), future); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var issued, refused atomic.Int32
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := r.SetStatus(ctx, member.ID, StatusInactive, adminID); err != nil {
				t.Errorf("deactivation: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			switch err := r.CreateSession(ctx, member.ID, digestOf(byte(i+1)), future); {
			case err == nil:
				issued.Add(1)
			case errors.Is(err, ErrInactive):
				refused.Add(1)
			default:
				t.Errorf("sign-in: %v", err)
			}
		}()
	}
	wg.Wait()
	if issued.Load()+refused.Load() != 20 {
		t.Fatalf("issued = %d, refused = %d", issued.Load(), refused.Load())
	}
	deactivations := 0
	for _, c := range recordedChanges(t, r, ctx, member.ID) {
		if c.Kind == "deactivated" {
			deactivations++
		}
	}
	if deactivations != 1 || liveSessions(t, r, ctx, member.ID) != 0 {
		t.Fatalf("deactivations = %d, live sessions = %d", deactivations, liveSessions(t, r, ctx, member.ID))
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusActive, adminID); err != nil {
		t.Fatal(err)
	}
	if liveSessions(t, r, ctx, member.ID) != 0 {
		t.Fatal("a pre-deactivation session came back with the return")
	}
}

func TestFailedHistoryWriteRollsBackStatusAndSessions(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	if err := r.CreateSession(ctx, member.ID, digestOf(1), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE FUNCTION refuse_history() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'history is unavailable'; END $$`,
		"CREATE TRIGGER refuse_history BEFORE INSERT ON member_changes FOR EACH ROW EXECUTE FUNCTION refuse_history()",
	} {
		if _, err := r.pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusInactive, adminID); err == nil {
		t.Fatal("deactivation succeeded without a history write")
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, october, adminID); err == nil {
		t.Fatal("correction succeeded without a history write")
	}
	got, err := r.SessionUser(ctx, member.ID, digestOf(1))
	if err != nil || got.Status != StatusActive || *got.JoinedPeriod != "2026-11" {
		t.Fatalf("user = %+v, error = %v", got, err)
	}
}

func TestDeactivationThroughTheHandlerEndsSessionsAcrossAReturn(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	h := NewHandler(r, testSecret)
	handler := httpx.Handler(nil, nil, h.Register)
	admin, old := signIn(t, handler, "boss"), signIn(t, handler, "andi")

	if w := do(t, handler, "PUT", "/api/v1/admin/members/"+member.ID+"/status", `{"status":"inactive"}`, admin...); w.Code != 200 {
		t.Fatalf("deactivate = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, handler, "POST", "/api/v1/auth/login", `{"username":"andi","password":"correct horse"}`); w.Code != 403 || errorCode(t, w) != "ACCOUNT_INACTIVE" {
		t.Fatalf("sign-in while inactive = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, handler, "PUT", "/api/v1/admin/members/"+member.ID+"/status", `{"status":"active"}`, admin...); w.Code != 200 {
		t.Fatalf("reactivate = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, handler, "GET", "/api/v1/me", "", old...); w.Code != 401 || errorCode(t, w) != "UNAUTHENTICATED" {
		t.Fatalf("old session = %d %s", w.Code, w.Body.String())
	}
	if w := do(t, handler, "GET", "/api/v1/me", "", signIn(t, handler, "andi")...); w.Code != 200 {
		t.Fatalf("fresh session = %d", w.Code)
	}
	if w := do(t, handler, "PUT", "/api/v1/admin/members/"+member.ID+"/joined-period", `{"joined_period":"2026-10"}`, admin...); w.Code != 200 || decode(t, w)["joined_period"] != "2026-10" {
		t.Fatalf("correction = %d %s", w.Code, w.Body.String())
	}
}

func TestPersistedHistoryReplaysIntoTheMembershipKnownAtACutoff(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	away := approvedMember(t, r, ctx, "budi", adminID)
	wib := time.FixedZone("WIB", 7*60*60)
	at := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 9, 0, 0, 0, wib) }
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"UPDATE member_changes SET confirmed_at = $2, joined_after = '2026-01-01' WHERE member_id = $1", []any{member.ID, at(time.January, 2)}},
		{"INSERT INTO member_changes (member_id, kind, actor_id, confirmed_at, status_before, status_after) VALUES ($1, 'deactivated', $2, $3, 'active', 'inactive')", []any{member.ID, adminID, at(time.February, 10)}},
		{"INSERT INTO member_changes (member_id, kind, actor_id, confirmed_at, status_before, status_after) VALUES ($1, 'reactivated', $2, $3, 'inactive', 'active')", []any{member.ID, adminID, at(time.April, 12)}},
		{"DELETE FROM member_changes WHERE member_id = $1", []any{away.ID}},
		{"INSERT INTO member_changes (member_id, kind, confirmed_at, joined_after, status_after, assumed_continuous) VALUES ($1, 'baseline', $2, '2026-01-01', 'inactive', true)", []any{away.ID, at(time.March, 10)}},
	} {
		if _, err := r.pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	replay := func(memberID string, cutoff time.Time) (dues.Membership, error) {
		tx, err := r.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		changes, err := LoadChanges(ctx, tx, memberID)
		if err != nil {
			t.Fatal(err)
		}
		return dues.Known(changes, cutoff)
	}
	joined := dues.Period{Year: 2026, Month: time.January}
	march := dues.Period{Year: 2026, Month: time.March}
	if m, err := replay(member.ID, at(time.June, 1)); err != nil || m.Joined != joined || len(m.Away) != 1 || m.Away[0].From != march || *m.Away[0].To != march {
		t.Fatalf("returned member = %+v, error = %v", m, err)
	}
	if m, err := replay(member.ID, at(time.March, 1)); err != nil || len(m.Away) != 1 || m.Away[0].From != march || m.Away[0].To != nil {
		t.Fatalf("member away at March 1 = %+v, error = %v", m, err)
	}
	if _, err := replay(away.ID, at(time.March, 10)); !errors.Is(err, dues.ErrHistoryUnavailable) {
		t.Fatalf("cutoff at the baseline error = %v", err)
	}
	if m, err := replay(away.ID, at(time.June, 1)); err != nil || m.Joined != joined || len(m.Away) != 1 || m.Away[0].From != (dues.Period{Year: 2026, Month: time.April}) {
		t.Fatalf("inactive baseline = %+v, error = %v", m, err)
	}
}

func TestBaselineCapturesExistingMembersAtMigration(t *testing.T) {
	pool, db := dbtest.Create(t)
	dir := dbtest.MigrationsDir()
	if out, err := dbtest.Goose(t, dir, db, "up-to", "20261217084952"); err != nil {
		t.Fatalf("goose up-to: %s: %v", out, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	startedAt := time.Now()
	for _, statement := range []string{
		`INSERT INTO users (username, password_hash, role, name, status, joined_period) VALUES
			('boss', 'hash', 'admin', 'Boss', 'active', NULL),
			('active.one', 'hash', 'member', 'Active', 'active', '2026-01-01'),
			('away.one', 'hash', 'member', 'Away', 'inactive', '2026-02-01'),
			('waiting', 'hash', 'member', 'Waiting', 'pending', NULL)`,
		`INSERT INTO user_sessions (user_id, token_hash, expires_at)
			SELECT id, decode(repeat('ab', 32), 'hex'), now() + interval '1 day' FROM users WHERE username = 'active.one'`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := dbtest.Goose(t, dir, db, "up"); err != nil {
		t.Fatalf("goose up: %s: %v", out, err)
	}
	r := NewRepository(pool)
	for username, want := range map[string]recordedChange{
		"active.one": {Kind: "baseline", StatusAfter: "active", JoinedAfter: new("2026-01"), Assumed: true},
		"away.one":   {Kind: "baseline", StatusAfter: "inactive", JoinedAfter: new("2026-02"), Assumed: true},
	} {
		var id string
		var at time.Time
		if err := pool.QueryRow(ctx, "SELECT u.id, c.confirmed_at FROM users u JOIN member_changes c ON c.member_id = u.id WHERE u.username = $1", username).Scan(&id, &at); err != nil {
			t.Fatalf("%s: %v", username, err)
		}
		got := recordedChanges(t, r, ctx, id)
		if len(got) != 1 || got[0].Kind != want.Kind || got[0].StatusAfter != want.StatusAfter || *got[0].JoinedAfter != *want.JoinedAfter || got[0].Actor != nil || !got[0].Assumed || at.Before(startedAt.Add(-time.Minute)) || at.After(time.Now().Add(time.Minute)) {
			t.Fatalf("%s changes = %+v", username, got)
		}
	}
	var total int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM member_changes").Scan(&total); err != nil || total != 2 {
		t.Fatalf("baselines = %d, error = %v", total, err)
	}
	var live int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM user_sessions WHERE revoked_at IS NULL").Scan(&live); err != nil || live != 1 {
		t.Fatalf("live sessions = %d, error = %v", live, err)
	}
}
