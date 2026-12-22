package status

import (
	"context"
	"encoding/json"
	"math"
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
		next(w, r, auth.User{ID: "11111111-1111-1111-1111-111111111111", Role: role})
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

func TestMemberDirectoryIncludesInactiveAndExcludesPending(t *testing.T) {
	s := Snapshot{Members: []Member{{ID: "b", Name: "B", Status: auth.StatusInactive, JoinedPeriod: "2026-01"}, {ID: "a", Name: "A", Status: auth.StatusActive, JoinedPeriod: "2026-02"}}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members", auth.RoleMember)
	want := `[{"id":"a","name":"A","status":"active","joined_period":"2026-02"},{"id":"b","name":"B","status":"inactive","joined_period":"2026-01"}]`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("directory status %d body %s", w.Code, w.Body)
	}
	if w := get(fakeStore{}, "/api/v1/members", auth.RoleMember); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty directory %s", w.Body)
	}
}

func TestMemberStatementShowsCreditAndProtectsOtherMembers(t *testing.T) {
	s := Snapshot{At: at(time.February, 10, 12, 0), Members: []Member{member("11111111-1111-1111-1111-111111111111", []dues.Change{approved(jan, at(time.January, 1, 0, 1))}, verified(500000, at(time.January, 5, 9, 0)))}, Rates: []RateRecord{rate(jan, 200000, at(time.January, 1, 0, 0))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/11111111-1111-1111-1111-111111111111/statement", auth.RoleMember)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"outstanding_total":0`) || !strings.Contains(w.Body.String(), `"credit":100000`) || !strings.Contains(w.Body.String(), `"total_verified_deposits":500000`) {
		t.Fatalf("statement status %d body %s", w.Code, w.Body)
	}
	if w := get(fakeStore{snapshot: s}, "/api/v1/members/22222222-2222-2222-2222-222222222222/statement", auth.RoleMember); w.Code != http.StatusNotFound {
		t.Fatalf("other member status %d body %s", w.Code, w.Body)
	}
	if w := get(fakeStore{snapshot: s}, "/api/v1/members/11111111-1111-1111-1111-111111111111/statement?as_of=2026-01-31", auth.RoleMember); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"credit":300000`) {
		t.Fatalf("historical statement status %d body %s", w.Code, w.Body)
	}
}

func TestMemberStatementRejectsOverflow(t *testing.T) {
	s := Snapshot{At: at(time.January, 10, 12, 0), Members: []Member{member("11111111-1111-1111-1111-111111111111", []dues.Change{approved(jan, at(time.January, 1, 0, 1))}, verified(math.MaxInt64, at(time.January, 5, 9, 0)), verified(1, at(time.January, 6, 9, 0)))}, Rates: []RateRecord{rate(jan, 1, at(time.January, 1, 0, 0))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/11111111-1111-1111-1111-111111111111/statement", auth.RoleMember)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"FINANCIAL_RANGE_EXCEEDED"`) {
		t.Fatalf("overflow status %d body %s", w.Code, w.Body)
	}
}

func TestMemberStatementMissingRateAndHistoricalApproval(t *testing.T) {
	s := Snapshot{At: at(time.February, 10, 12, 0), Members: []Member{member("11111111-1111-1111-1111-111111111111", []dues.Change{approved(jan, at(time.January, 2, 9, 0))}, verified(500000, at(time.January, 5, 9, 0)))}, Rates: []RateRecord{rate(feb, 200000, at(time.February, 1, 0, 0))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/11111111-1111-1111-1111-111111111111/statement", auth.RoleMember)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"calculation_status":"rate_missing"`) || !strings.Contains(w.Body.String(), `"credit":null`) {
		t.Fatalf("missing rate status %d body %s", w.Code, w.Body)
	}
	w = get(fakeStore{snapshot: s}, "/api/v1/members/11111111-1111-1111-1111-111111111111/statement?as_of=2026-01-01", auth.RoleMember)
	if w.Code != http.StatusNotFound {
		t.Fatalf("before approval status %d body %s", w.Code, w.Body)
	}
}

func TestMemberStatementPreservesCreditWhenInactive(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	s := Snapshot{At: at(time.March, 10, 12, 0), Members: []Member{{ID: id, Status: auth.StatusInactive, JoinedPeriod: "2026-01", Changes: []dues.Change{approved(jan, at(time.January, 1, 0, 1)), {Kind: dues.ChangeDeactivated, At: at(time.February, 10, 9, 0)}}, Deposits: []dues.Deposit{verified(500000, at(time.January, 5, 9, 0))}}}, Rates: []RateRecord{rate(jan, 200000, at(time.January, 1, 0, 0))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/"+id+"/statement", auth.RoleAdmin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"credit":100000`) || !strings.Contains(w.Body.String(), `"period":"2026-03","charge":0`) {
		t.Fatalf("inactive statement = %d %s", w.Code, w.Body)
	}
}

func TestMemberStatementReportsUnavailableLegacyHistory(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	s := Snapshot{At: at(time.March, 10, 12, 0), Members: []Member{member(id, []dues.Change{{Kind: dues.ChangeBaseline, At: at(time.February, 1, 12, 0), Joined: jan}}, verified(100000, at(time.January, 10, 9, 0)))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/"+id+"/statement?as_of=2026-01-31", auth.RoleAdmin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"calculation_status":"history_unavailable"`) || !strings.Contains(w.Body.String(), `"total_verified_deposits":100000`) || !strings.Contains(w.Body.String(), `"months":[]`) {
		t.Fatalf("legacy statement = %d %s", w.Code, w.Body)
	}
}

func TestMemberStatementAcceptsUppercaseUUID(t *testing.T) {
	id := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	s := Snapshot{At: at(time.January, 10, 12, 0), Members: []Member{member(id, []dues.Change{approved(jan, at(time.January, 1, 0, 1))})}, Rates: []RateRecord{rate(jan, 1, at(time.January, 1, 0, 0))}}
	w := get(fakeStore{snapshot: s}, "/api/v1/members/AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA/statement", auth.RoleAdmin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"member_id":"`+id+`"`) {
		t.Fatalf("uppercase ID = %d %s", w.Code, w.Body)
	}
}

func TestMemberStatementRejectsInvalidSelectors(t *testing.T) {
	s := Snapshot{At: at(time.January, 10, 12, 0)}
	for _, path := range []string{
		"/api/v1/members/invalid/statement",
		"/api/v1/members/11111111-1111-1111-1111-111111111111/statement?as_of=2026-02-01",
		"/api/v1/members/11111111-1111-1111-1111-111111111111/statement?as_of=1999-12-31",
		"/api/v1/members/11111111-1111-1111-1111-111111111111/statement?as_of=2026-01-99",
	} {
		w := get(fakeStore{snapshot: s}, path, auth.RoleAdmin)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":"VALIDATION_FAILED"`) {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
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
