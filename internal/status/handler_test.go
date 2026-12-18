package status

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

var testNow = at(time.April, 25, 12, 0)

type fakeStore struct {
	snapshot Snapshot
	err      error
}

func (f fakeStore) Snapshot(context.Context) (Snapshot, error) { return f.snapshot, f.err }

func require(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if role == "" {
			httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
			return
		}
		next(w, r, auth.User{ID: "u", Role: role})
	}
}

func get(store Store, target, role string) *httptest.ResponseRecorder {
	return getAt(testNow, store, target, role)
}

func getAt(now time.Time, store Store, target, role string) *httptest.ResponseRecorder {
	h := NewHandler(store, require)
	h.now = func() time.Time { return now }
	mux := http.NewServeMux()
	h.Register(mux)
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if role != "" {
		r.Header.Set("Authorization", "Bearer "+role)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestStatusDefaultsToTheCurrentWIBMonthAndReturnsTheRows(t *testing.T) {
	store := fakeStore{snapshot: aprilMember(verified(50000, at(time.April, 20, 10, 0)), pending(150000))}
	w := get(store, "/api/v1/status", auth.RoleMember)
	want := `[{"member_id":"m1","name":"Member m1","period":"2026-04","charge":200000,"settled":50000,"outstanding":150000,"status":"partial","reminder":true}]`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
}

func TestStatusReturnsNullFinancialFieldsAndEmptyList(t *testing.T) {
	snapshot := Snapshot{Members: []Member{member("m1", []dues.Change{approved(jan, at(time.January, 1, 0, 1))})}}
	w := get(fakeStore{snapshot: snapshot}, "/api/v1/status?period=2026-01", auth.RoleAdmin)
	want := `[{"member_id":"m1","name":"Member m1","period":"2026-01","charge":null,"settled":null,"outstanding":null,"status":"rate_missing","reminder":null}]`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	if w := get(fakeStore{}, "/api/v1/status", auth.RoleMember); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty body %s", w.Body)
	}
}

func TestStatusRejectsBadPeriodAndAsOf(t *testing.T) {
	for name, query := range map[string]string{
		"future period":        "period=2026-05",
		"malformed period":     "period=2026-4",
		"word period":          "period=april",
		"empty period":         "period=",
		"malformed as_of":      "as_of=2026-4-1",
		"future as_of":         "period=2026-04&as_of=2026-04-26",
		"as_of before month":   "period=2026-04&as_of=2026-03-31",
		"as_of with a time":    "as_of=2026-04-25T10:00:00Z",
		"as_of before default": "as_of=2026-03-31",
	} {
		t.Run(name, func(t *testing.T) {
			w := get(fakeStore{}, "/api/v1/status?"+query, auth.RoleMember)
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"VALIDATION_FAILED"`) {
				t.Fatalf("status %d body %s", w.Code, w.Body)
			}
		})
	}
}

func TestStatusAsOfUsesTheDailyCutoffUnlessItIsToday(t *testing.T) {
	deposit := verified(200000, at(time.April, 25, 9, 0))
	store := fakeStore{snapshot: aprilMember(deposit)}
	for name, tc := range map[string]struct{ query, status string }{
		"yesterday":      {"period=2026-04&as_of=2026-04-24", Unpaid},
		"today":          {"period=2026-04&as_of=2026-04-25", Paid},
		"no as_of":       {"period=2026-04", Paid},
		"first of month": {"period=2026-04&as_of=2026-04-01", Unpaid},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []struct {
				Status string `json:"status"`
			}
			w := get(store, "/api/v1/status?"+tc.query, auth.RoleMember)
			if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Status != tc.status {
				t.Fatalf("status %d body %s", w.Code, w.Body)
			}
		})
	}
}

func TestStatusReadsLaterSettlementsIntoAPastMonthByDefault(t *testing.T) {
	store := fakeStore{snapshot: aprilMember(verified(200000, at(time.April, 25, 9, 0)))}
	store.snapshot.Members[0].Changes = []dues.Change{approved(mar, at(time.March, 1, 0, 1))}
	store.snapshot.Rates = []RateRecord{rate(mar, 200000, at(time.March, 1, 0, 0))}
	var rows []struct {
		Status string `json:"status"`
	}
	w := get(store, "/api/v1/status?period=2026-03", auth.RoleMember)
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows[0].Status != Paid {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
}

func TestStatusNeedsASession(t *testing.T) {
	if w := get(fakeStore{}, "/api/v1/status", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}

func TestStatusAsOfEvaluatesTheReminderOnThatDay(t *testing.T) {
	store := fakeStore{snapshot: aprilMember()}
	for name, tc := range map[string]struct {
		query    string
		reminder bool
	}{
		"day before the reminder day": {"period=2026-04&as_of=2026-04-24", false},
		"on the reminder day":         {"period=2026-04&as_of=2026-04-25", true},
		"no as_of":                    {"period=2026-04", true},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []struct {
				Reminder *bool `json:"reminder"`
			}
			w := get(store, "/api/v1/status?"+tc.query, auth.RoleMember)
			if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Reminder == nil || *rows[0].Reminder != tc.reminder {
				t.Fatalf("status %d body %s", w.Code, w.Body)
			}
		})
	}
}

func TestStatusDefaultPeriodRollsOverAtWIBMidnight(t *testing.T) {
	store := fakeStore{snapshot: aprilMember()}
	for name, tc := range map[string]struct {
		now    time.Time
		period string
	}{
		"one minute before midnight": {time.Date(2026, time.April, 30, 16, 59, 0, 0, time.UTC), "2026-04"},
		"at midnight":                {time.Date(2026, time.April, 30, 17, 0, 0, 0, time.UTC), "2026-05"},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []struct {
				Period string `json:"period"`
			}
			w := getAt(tc.now, store, "/api/v1/status", auth.RoleMember)
			if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Period != tc.period {
				t.Fatalf("status %d body %s", w.Code, w.Body)
			}
		})
	}
}
