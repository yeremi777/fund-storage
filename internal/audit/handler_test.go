package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeStore struct {
	report Report
	limit  int
	after  *Cursor
	err    error
}

func (f *fakeStore) List(_ context.Context, limit int, after *Cursor) (Report, error) {
	f.limit, f.after = limit, after
	return f.report, f.err
}

type testUser struct{ admin bool }

func newServer(store Store, admin bool) http.Handler {
	guard := func(next func(http.ResponseWriter, *http.Request, testUser)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !admin {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			next(w, r, testUser{admin: true})
		}
	}
	mux := http.NewServeMux()
	NewHandler(store, guard).Register(mux)
	return mux
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestListDefaultsToTheLatest200Events(t *testing.T) {
	store := &fakeStore{}
	rec := get(t, newServer(store, true), "/api/v1/admin/audit")
	if rec.Code != http.StatusOK || store.limit != 200 || store.after != nil {
		t.Fatalf("status %d, limit %d, after %v", rec.Code, store.limit, store.after)
	}
}

func TestListReturnsEventsFailedSignInsAndNextCursor(t *testing.T) {
	target := "d1"
	at := time.Date(2026, 12, 18, 9, 30, 15, 123456000, time.UTC)
	store := &fakeStore{report: Report{
		Events:        []Event{{ID: 7, ActorID: "a1", Action: "deposit.approved", TargetType: "deposit", TargetID: &target, Details: json.RawMessage(`{"amount":50000}`), ConfirmedAt: at}},
		More:          true,
		FailedSignIns: 3,
	}}
	rec := get(t, newServer(store, true), "/api/v1/admin/audit?limit=1")
	var body struct {
		Events []struct {
			ID          int64           `json:"id"`
			ActorID     string          `json:"actor_id"`
			Action      string          `json:"action"`
			TargetType  string          `json:"target_type"`
			TargetID    *string         `json:"target_id"`
			Details     json.RawMessage `json:"details"`
			ConfirmedAt time.Time       `json:"confirmed_at"`
		} `json:"events"`
		NextCursor    *string `json:"next_cursor"`
		FailedSignIns int     `json:"failed_sign_ins_24h"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || store.limit != 1 || body.FailedSignIns != 3 || len(body.Events) != 1 {
		t.Fatalf("status %d, limit %d, body %s", rec.Code, store.limit, rec.Body)
	}
	e := body.Events[0]
	if e.ID != 7 || e.ActorID != "a1" || e.Action != "deposit.approved" || e.TargetType != "deposit" || *e.TargetID != "d1" || string(e.Details) != `{"amount":50000}` || !e.ConfirmedAt.Equal(at) {
		t.Fatalf("event = %+v", e)
	}
	next, err := ParseCursor(*body.NextCursor)
	if err != nil || !next.At.Equal(at) || next.ID != 7 {
		t.Fatalf("next_cursor = %v, %+v, %v", *body.NextCursor, next, err)
	}
}

func TestListOmitsTheCursorOnTheLastPage(t *testing.T) {
	store := &fakeStore{report: Report{Events: []Event{{ID: 1, Details: json.RawMessage(`{}`)}}}}
	rec := get(t, newServer(store, true), "/api/v1/admin/audit")
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if string(body["next_cursor"]) != "null" {
		t.Fatalf("next_cursor = %s, want null", body["next_cursor"])
	}
}

func TestListPassesTheDecodedCursor(t *testing.T) {
	store := &fakeStore{}
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rec := get(t, newServer(store, true), "/api/v1/admin/audit?cursor="+Cursor{At: at, ID: 9}.String())
	if rec.Code != http.StatusOK || store.after == nil || !store.after.At.Equal(at) || store.after.ID != 9 {
		t.Fatalf("status %d, after %+v", rec.Code, store.after)
	}
}

func TestListRejectsInvalidQueryValues(t *testing.T) {
	for _, query := range []string{"limit=0", "limit=1001", "limit=abc", "limit=", "cursor=nonsense"} {
		store := &fakeStore{}
		rec := get(t, newServer(store, true), "/api/v1/admin/audit?"+query)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 422", query, rec.Code)
		}
	}
}

func TestListAcceptsTheLimitBounds(t *testing.T) {
	for _, limit := range []string{"1", "1000"} {
		rec := get(t, newServer(&fakeStore{}, true), "/api/v1/admin/audit?limit="+limit)
		if rec.Code != http.StatusOK {
			t.Errorf("limit=%s: status %d, want 200", limit, rec.Code)
		}
	}
}

func TestListIsGuardedByTheAdminCheck(t *testing.T) {
	store := &fakeStore{}
	rec := get(t, newServer(store, false), "/api/v1/admin/audit")
	if rec.Code != http.StatusForbidden || store.limit != 0 {
		t.Fatalf("status %d, store called with limit %d", rec.Code, store.limit)
	}
}
