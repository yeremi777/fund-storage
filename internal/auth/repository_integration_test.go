//go:build integration

package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

func newRepository(t *testing.T) (Repository, context.Context) {
	t.Helper()
	pool, _ := dbtest.Migrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return NewRepository(pool), ctx
}

func newAdmin(t *testing.T, r Repository, ctx context.Context) string {
	t.Helper()
	if _, err := r.SeedAdmin(ctx, NewUser{Username: "boss", PasswordHash: testHash(), Name: "Boss"}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.pool.QueryRow(ctx, "SELECT id FROM users WHERE role = 'admin'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func digestOf(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestRegistrationLifecycle(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	first, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"})
	if err != nil || first.Status != StatusPending || first.Role != RoleMember || first.JoinedPeriod != nil {
		t.Fatalf("first = %+v, error = %v", first, err)
	}
	if _, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Other"}); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("duplicate error = %v", err)
	}
	second, err := r.CreatePending(ctx, NewUser{Username: "budi", PasswordHash: "hash", Name: "Budi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE users SET created_at = now() + interval '1 minute' WHERE id = $1", first.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := r.Pending(ctx)
	if err != nil || len(pending) != 2 || pending[0].ID != second.ID || pending[1].ID != first.ID {
		t.Fatalf("pending = %+v, error = %v", pending, err)
	}
	approved, err := r.Approve(ctx, first.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID)
	if err != nil || approved.Status != StatusActive || approved.JoinedPeriod == nil || *approved.JoinedPeriod != "2026-11" {
		t.Fatalf("approved = %+v, error = %v", approved, err)
	}
	if _, err := r.Approve(ctx, first.ID, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), adminID); !errors.Is(err, ErrNotPending) {
		t.Fatalf("second approval error = %v", err)
	}
	if err := r.Reject(ctx, first.ID, adminID); !errors.Is(err, ErrNotPending) {
		t.Fatalf("reject of active error = %v", err)
	}
	if err := r.Reject(ctx, second.ID, adminID); err != nil {
		t.Fatal(err)
	}
	if err := r.Reject(ctx, second.ID, adminID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second rejection error = %v", err)
	}
	if _, err := r.Approve(ctx, "00000000-0000-4000-8000-0000000000ff", time.Now(), adminID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown approval error = %v", err)
	}
	if _, err := r.CreatePending(ctx, NewUser{Username: "budi", PasswordHash: "hash", Name: "Budi"}); err != nil {
		t.Fatalf("rejected username was not freed: %v", err)
	}
}

func TestConcurrentReviewsProduceOneOutcome(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	pending, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var succeeded, notPending, notFound atomic.Int32
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = r.Approve(ctx, pending.ID, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), adminID)
			} else {
				err = r.Reject(ctx, pending.ID, adminID)
			}
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ErrNotPending):
				notPending.Add(1)
			case errors.Is(err, ErrNotFound):
				notFound.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if succeeded.Load() != 1 || succeeded.Load()+notPending.Load()+notFound.Load() != 20 {
		t.Fatalf("succeeded = %d, not pending = %d, not found = %d", succeeded.Load(), notPending.Load(), notFound.Load())
	}
}

func TestSessions(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	pending, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "old-hash", Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, pending.ID, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	credential, err := r.Credentials(ctx, "andi")
	if err != nil || credential.User.ID != pending.ID || credential.PasswordHash != "old-hash" || credential.User.Status != StatusActive {
		t.Fatalf("credential = %+v, error = %v", credential, err)
	}
	if _, err := r.Credentials(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown credential error = %v", err)
	}
	future := time.Now().Add(time.Hour)
	for _, b := range []byte{1, 2} {
		if err := r.CreateSession(ctx, pending.ID, digestOf(b), future); err != nil {
			t.Fatal(err)
		}
	}
	user, err := r.SessionUser(ctx, pending.ID, digestOf(1))
	if err != nil || user.Username != "andi" || user.JoinedPeriod == nil || *user.JoinedPeriod != "2026-12" {
		t.Fatalf("user = %+v, error = %v", user, err)
	}
	if _, err := r.SessionUser(ctx, "00000000-0000-4000-8000-0000000000ff", digestOf(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's session error = %v", err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(9)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session error = %v", err)
	}
	if err := r.ChangePassword(ctx, pending.ID, digestOf(1), "new-hash"); err != nil {
		t.Fatal(err)
	}
	if hash, err := r.PasswordHash(ctx, pending.ID); err != nil || hash != "new-hash" {
		t.Fatalf("hash = %q, error = %v", hash, err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(1)); err != nil {
		t.Fatalf("presenting session was revoked: %v", err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(2)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other session was kept: %v", err)
	}
	if err := r.RevokeSession(ctx, pending.ID, digestOf(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked session was kept: %v", err)
	}
	if err := r.CreateSession(ctx, pending.ID, digestOf(3), time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(3)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session was kept: %v", err)
	}
	if err := r.CreateSession(ctx, pending.ID, digestOf(4), future); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE users SET status = 'inactive' WHERE id = $1", pending.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionUser(ctx, pending.ID, digestOf(4)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session of an inactive user was kept: %v", err)
	}
}

func TestUsernameLockout(t *testing.T) {
	r, ctx := newRepository(t)
	ip := digestOf(7)
	for i, want := range []int{4, 3, 2, 1, 0} {
		attempt, err := r.ReserveAttempt(ctx, "andi", ip)
		if err != nil || attempt.Remaining != want {
			t.Fatalf("attempt %d = %+v, error = %v", i+1, attempt, err)
		}
	}
	_, err := r.ReserveAttempt(ctx, "andi", ip)
	locked, ok := errors.AsType[*LockedError](err)
	if !ok || locked.RetryAfter <= 14*time.Minute || locked.RetryAfter > 15*time.Minute {
		t.Fatalf("sixth attempt error = %v", err)
	}
	if _, err := r.ReserveAttempt(ctx, "budi", ip); err != nil {
		t.Fatalf("another username was locked: %v", err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE user_login_attempts SET created_at = now() - interval '14 minutes' WHERE id = (SELECT min(id) FROM user_login_attempts WHERE username = 'andi')"); err != nil {
		t.Fatal(err)
	}
	_, err = r.ReserveAttempt(ctx, "andi", ip)
	locked, ok = errors.AsType[*LockedError](err)
	if !ok || locked.RetryAfter <= 0 || locked.RetryAfter > 2*time.Minute {
		t.Fatalf("attempt with an old failure error = %v", err)
	}
	var recorded int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM user_login_attempts WHERE username = 'andi'").Scan(&recorded); err != nil || recorded != 5 {
		t.Fatalf("recorded = %d, error = %v", recorded, err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE user_login_attempts SET created_at = now() - interval '16 minutes' WHERE username = 'andi'"); err != nil {
		t.Fatal(err)
	}
	if attempt, err := r.ReserveAttempt(ctx, "andi", ip); err != nil || attempt.Remaining != 4 {
		t.Fatalf("attempt after the window = %+v, error = %v", attempt, err)
	}
}

func TestSuccessResetsOnlyTheUsernameCount(t *testing.T) {
	r, ctx := newRepository(t)
	ip := digestOf(7)
	for range 4 {
		if _, err := r.ReserveAttempt(ctx, "andi", ip); err != nil {
			t.Fatal(err)
		}
	}
	attempt, err := r.ReserveAttempt(ctx, "andi", ip)
	if err != nil || attempt.Remaining != 0 {
		t.Fatalf("fifth attempt = %+v, error = %v", attempt, err)
	}
	if err := r.ConfirmAttempt(ctx, attempt.ID); err != nil {
		t.Fatal(err)
	}
	next, err := r.ReserveAttempt(ctx, "andi", ip)
	if err != nil || next.Remaining != 4 {
		t.Fatalf("attempt after success = %+v, error = %v", next, err)
	}
	var failures int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM user_login_attempts WHERE ip_hash = $1 AND NOT success", ip).Scan(&failures); err != nil || failures != 5 {
		t.Fatalf("ip failures = %d, error = %v", failures, err)
	}
}

func TestIPLockout(t *testing.T) {
	r, ctx := newRepository(t)
	ip := digestOf(7)
	names := []string{"a01", "a02", "a03", "a04", "a05", "a06", "a07", "a08", "a09", "a10", "a11", "a12", "a13", "a14", "a15", "a16", "a17", "a18", "a19", "a20"}
	for _, name := range names {
		if _, err := r.ReserveAttempt(ctx, name, ip); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	_, err := r.ReserveAttempt(ctx, "fresh", ip)
	locked, ok := errors.AsType[*LockedError](err)
	if !ok || locked.RetryAfter <= 14*time.Minute || locked.RetryAfter > 15*time.Minute {
		t.Fatalf("twenty-first attempt error = %v", err)
	}
	if _, err := r.ReserveAttempt(ctx, "fresh", digestOf(8)); err != nil {
		t.Fatalf("another IP was locked: %v", err)
	}
	if _, err := r.pool.Exec(ctx, "UPDATE user_login_attempts SET created_at = now() - interval '16 minutes' WHERE ip_hash = $1", ip); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReserveAttempt(ctx, "fresh", ip); err != nil {
		t.Fatalf("IP stayed locked after the window: %v", err)
	}
}

func TestConcurrentWrongPasswordsRecordFiveFailures(t *testing.T) {
	r, ctx := newRepository(t)
	var wg sync.WaitGroup
	var reserved, locked atomic.Int32
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.ReserveAttempt(ctx, "andi", digestOf(7))
			if _, ok := errors.AsType[*LockedError](err); ok {
				locked.Add(1)
			} else if err == nil {
				reserved.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	var recorded int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM user_login_attempts WHERE username = 'andi'").Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if reserved.Load() != 5 || locked.Load() != 15 || recorded != 5 {
		t.Fatalf("reserved = %d, locked = %d, recorded = %d", reserved.Load(), locked.Load(), recorded)
	}
}

func TestSeedAdmin(t *testing.T) {
	r, ctx := newRepository(t)
	admin := NewUser{Username: "admin", PasswordHash: "hash", Name: "Admin"}
	if created, err := r.SeedAdmin(ctx, admin); err != nil || !created {
		t.Fatalf("first seed = %v, error = %v", created, err)
	}
	if created, err := r.SeedAdmin(ctx, NewUser{Username: "boss", PasswordHash: "hash", Name: "Admin"}); err != nil || created {
		t.Fatalf("second seed = %v, error = %v", created, err)
	}
	var admins int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin'").Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("admins = %d, error = %v", admins, err)
	}
	credential, err := r.Credentials(ctx, "admin")
	if err != nil || credential.User.Role != RoleAdmin || credential.User.Status != StatusActive || credential.User.JoinedPeriod != nil {
		t.Fatalf("credential = %+v, error = %v", credential, err)
	}
}

func TestAdminExists(t *testing.T) {
	r, ctx := newRepository(t)
	if exists, err := r.AdminExists(ctx); err != nil || exists {
		t.Fatalf("empty database = %v, error = %v", exists, err)
	}
	if _, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"}); err != nil {
		t.Fatal(err)
	}
	if exists, err := r.AdminExists(ctx); err != nil || exists {
		t.Fatalf("members only = %v, error = %v", exists, err)
	}
	if _, err := r.SeedAdmin(ctx, NewUser{Username: "admin", PasswordHash: "hash", Name: "Admin"}); err != nil {
		t.Fatal(err)
	}
	if exists, err := r.AdminExists(ctx); err != nil || !exists {
		t.Fatalf("seeded = %v, error = %v", exists, err)
	}
}

func TestConcurrentSeedsCreateOneAdmin(t *testing.T) {
	r, ctx := newRepository(t)
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := r.SeedAdmin(ctx, NewUser{Username: "admin", PasswordHash: "hash", Name: "Admin"})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if ok {
				created.Add(1)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatalf("created = %d", created.Load())
	}
}

func TestSeedAdminRefusesAUsernameUsedByAMember(t *testing.T) {
	r, ctx := newRepository(t)
	if _, err := r.CreatePending(ctx, NewUser{Username: "admin", PasswordHash: "hash", Name: "Someone"}); err != nil {
		t.Fatal(err)
	}
	if created, err := r.SeedAdmin(ctx, NewUser{Username: "admin", PasswordHash: "hash", Name: "Admin"}); !errors.Is(err, ErrUsernameTaken) || created {
		t.Fatalf("seed = %v, error = %v", created, err)
	}
}

func TestPasswordChangesAndSignInsShareOneLockout(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	h := NewHandler(r, testSecret)
	handler := httpx.Handler(nil, nil, h.Register)
	hash, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: hash, Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, pending.ID, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	session := signIn(t, handler, "andi")
	wrong := `{"current_password":"wrong horse","new_password":"new password"}`
	for _, remaining := range []float64{4, 3, 2} {
		w := do(t, handler, "POST", "/api/v1/auth/password", wrong, session...)
		if w.Code != 403 || errorDetails(t, w)["remaining"] != remaining {
			t.Fatalf("wrong change = %d %s", w.Code, w.Body.String())
		}
	}
	for range 2 {
		if w := do(t, handler, "POST", "/api/v1/auth/login", `{"username":"andi","password":"wrong horse"}`); w.Code != 401 {
			t.Fatalf("wrong sign-in = %d %s", w.Code, w.Body.String())
		}
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"password change": do(t, handler, "POST", "/api/v1/auth/password", `{"current_password":"correct horse","new_password":"new password"}`, session...),
		"sign-in":         do(t, handler, "POST", "/api/v1/auth/login", `{"username":"andi","password":"correct horse"}`),
	} {
		if w.Code != 429 || errorCode(t, w) != "LOCKED" {
			t.Fatalf("%s after five failures = %d %s", name, w.Code, w.Body.String())
		}
	}
	if hash, err := r.PasswordHash(ctx, pending.ID); err != nil || !verifyPassword(hash, "correct horse") {
		t.Fatal("a locked change altered the password")
	}
}

func auditActions(t *testing.T, r Repository, ctx context.Context) []string {
	t.Helper()
	rows, err := r.pool.Query(ctx, "SELECT action FROM audit_events ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	return actions
}

func TestRegistrationDecisionsAndLifecycleChangesAreAudited(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	approved, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := r.CreatePending(ctx, NewUser{Username: "budi", PasswordHash: "hash", Name: "Budi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, approved.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	if err := r.Reject(ctx, rejected.ID, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetJoinedPeriod(ctx, approved.ID, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetStatus(ctx, approved.ID, StatusInactive, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetStatus(ctx, approved.ID, StatusActive, adminID); err != nil {
		t.Fatal(err)
	}
	want := []string{"registration.approved", "registration.rejected", "member.joined_period_corrected", "member.deactivated", "member.reactivated"}
	if got := auditActions(t, r, ctx); !slices.Equal(got, want) {
		t.Fatalf("actions = %v, want %v", got, want)
	}
}

func TestRepeatedAndFailedWritesCreateNoAuditEvent(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, member.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, member.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID); !errors.Is(err, ErrNotPending) {
		t.Fatalf("second approval error = %v", err)
	}
	if err := r.Reject(ctx, member.ID, adminID); !errors.Is(err, ErrNotPending) {
		t.Fatalf("reject of active error = %v", err)
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusActive, adminID); err != nil {
		t.Fatal(err)
	}
	if got := auditActions(t, r, ctx); !slices.Equal(got, []string{"registration.approved"}) {
		t.Fatalf("actions = %v", got)
	}
}

func TestOnlyAdminSignInsAreAudited(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member, err := r.CreatePending(ctx, NewUser{Username: "andi", PasswordHash: "hash", Name: "Andi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Approve(ctx, member.ID, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), adminID); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	if err := r.CreateSession(ctx, member.ID, digestOf(1), expires); err != nil {
		t.Fatal(err)
	}
	if got := auditActions(t, r, ctx); !slices.Equal(got, []string{"registration.approved"}) {
		t.Fatalf("after a member sign-in: %v", got)
	}
	if err := r.CreateSession(ctx, adminID, digestOf(2), expires); err != nil {
		t.Fatal(err)
	}
	var actor string
	if err := r.pool.QueryRow(ctx, "SELECT actor_id FROM audit_events WHERE action = 'auth.signed_in'").Scan(&actor); err != nil || actor != adminID {
		t.Fatalf("actor = %q, error = %v", actor, err)
	}
}

func TestADeniedSignInCreatesNoAuditEvent(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	if _, err := r.pool.Exec(ctx, "DELETE FROM user_sessions"); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateSession(ctx, adminID, digestOf(3), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateSession(ctx, adminID, digestOf(3), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("a duplicate session digest was accepted")
	}
	var n int
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action = 'auth.signed_in'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("sign-in events = %d, error = %v", n, err)
	}
}

func TestAFailedAuditWriteRollsBackEveryAuditedChange(t *testing.T) {
	r, ctx := newRepository(t)
	adminID := newAdmin(t, r, ctx)
	member := approvedMember(t, r, ctx, "andi", adminID)
	toApprove, err := r.CreatePending(ctx, NewUser{Username: "budi", PasswordHash: "hash", Name: "Budi"})
	if err != nil {
		t.Fatal(err)
	}
	toReject, err := r.CreatePending(ctx, NewUser{Username: "cici", PasswordHash: "hash", Name: "Cici"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CreateSession(ctx, member.ID, digestOf(1), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	adminSessions := liveSessions(t, r, ctx, adminID)
	for _, statement := range []string{
		`CREATE FUNCTION refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit is unavailable'; END $$`,
		"CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_audit()",
	} {
		if _, err := r.pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Approve(ctx, toApprove.ID, november, adminID); err == nil {
		t.Fatal("approval succeeded without an audit event")
	}
	if err := r.Reject(ctx, toReject.ID, adminID); err == nil {
		t.Fatal("rejection succeeded without an audit event")
	}
	if _, err := r.SetStatus(ctx, member.ID, StatusInactive, adminID); err == nil {
		t.Fatal("deactivation succeeded without an audit event")
	}
	if _, err := r.SetJoinedPeriod(ctx, member.ID, october, adminID); err == nil {
		t.Fatal("correction succeeded without an audit event")
	}
	if err := r.CreateSession(ctx, adminID, digestOf(2), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("admin sign-in succeeded without an audit event")
	}
	var approveStatus string
	var rejectedStillPending, memberChanges int
	if err := r.pool.QueryRow(ctx, "SELECT status FROM users WHERE id = $1", toApprove.ID).Scan(&approveStatus); err != nil || approveStatus != StatusPending {
		t.Fatalf("approval target = %q, error = %v", approveStatus, err)
	}
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE id = $1 AND status = 'pending'", toReject.ID).Scan(&rejectedStillPending); err != nil || rejectedStillPending != 1 {
		t.Fatalf("rejection target rows = %d, error = %v", rejectedStillPending, err)
	}
	if err := r.pool.QueryRow(ctx, "SELECT count(*) FROM member_changes WHERE member_id IN ($1, $2)", toApprove.ID, member.ID).Scan(&memberChanges); err != nil || memberChanges != 1 {
		t.Fatalf("member changes = %d, error = %v", memberChanges, err)
	}
	got, err := r.SessionUser(ctx, member.ID, digestOf(1))
	if err != nil || got.Status != StatusActive || *got.JoinedPeriod != "2026-11" {
		t.Fatalf("member = %+v, error = %v", got, err)
	}
	if n := liveSessions(t, r, ctx, adminID); n != adminSessions {
		t.Fatalf("admin sessions = %d, want %d", n, adminSessions)
	}
}
