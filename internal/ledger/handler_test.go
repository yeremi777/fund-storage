package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

func TestFinancialRangeRejectsLedgerAndReports(t *testing.T) {
	source := &fakeSource{entries: []Entry{deposit(1, alice, "2026-04-01T10:00:00+07:00", "2026-04-01", math.MaxInt64), deposit(2, alice, "2026-04-02T10:00:00+07:00", "2026-04-02", 1)}, at: testNow}
	h := newServer(source)
	for _, path := range []string{"/api/v1/ledger", "/api/v1/reports?format=pdf", "/api/v1/reports?format=xlsx"} {
		w := get(h, path, "alice")
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "FINANCIAL_RANGE_EXCEEDED") {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
	}
}

var users = map[string]auth.User{
	"alice": {ID: alice, Username: "alice", Role: auth.RoleMember, Status: auth.StatusActive},
	"admin": {ID: "00000000-0000-4000-8000-000000000009", Username: "admin", Role: auth.RoleAdmin, Status: auth.StatusActive},
}

var testNow = at("2026-04-10T12:00:00+07:00")

type fakeSource struct {
	entries []Entry
	at      time.Time
	err     error
	reads   int
}

func (f *fakeSource) Snapshot(context.Context) (Snapshot, error) {
	f.reads++
	return Snapshot{Entries: f.entries, At: f.at}, f.err
}

func fakeRequire(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || r.Header.Get("x-session-hash") == "" {
			httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
			return
		}
		next(w, r, user)
	}
}

func newServer(source *fakeSource) http.Handler {
	h := NewHandler(source, fakeRequire)
	h.now = func() time.Time { return testNow }
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

func exampleSource() *fakeSource {
	return &fakeSource{entries: aprilExample(), at: at("2026-04-10T12:00:00.5+07:00")}
}

func get(h http.Handler, target, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+user)
		r.Header.Set("x-session-hash", "session")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body
}

func wantError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}
	body := decode(t, w)
	if got := body["error"].(map[string]any)["code"]; got != code {
		t.Fatalf("code %v", got)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestRoutesNeedASession(t *testing.T) {
	h := newServer(exampleSource())
	for _, target := range []string{"/api/v1/ledger", "/api/v1/reports?format=pdf"} {
		wantError(t, get(h, target, ""), http.StatusUnauthorized, "UNAUTHENTICATED")
	}
}

func TestAdminAndMemberReadTheLedger(t *testing.T) {
	h := newServer(exampleSource())
	for _, user := range []string{"admin", "alice"} {
		if w := get(h, "/api/v1/ledger", user); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s: %d %s", user, w.Code, w.Body.String())
		}
	}
}

func TestLedgerResponseIsNotCached(t *testing.T) {
	w := get(newServer(exampleSource()), "/api/v1/ledger", "alice")
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestLedgerReturnsTheFilteredStatement(t *testing.T) {
	h := newServer(exampleSource())
	w := get(h, "/api/v1/ledger?year=2026&month=4&member_id="+alice, "alice")
	body := decode(t, w)
	if !slices.Equal(keys(body), []string{"closing_balance", "currency", "cutoff", "entries", "filters", "total_inflow", "total_outflow"}) {
		t.Fatalf("keys %v", keys(body))
	}
	if body["currency"] != "IDR" || body["closing_balance"] != 290000.0 || body["total_inflow"] != 300000.0 || body["total_outflow"] != 50000.0 {
		t.Fatalf("%v", body)
	}
	if body["cutoff"] != "2026-04-10T12:00:00.5+07:00" {
		t.Fatalf("cutoff %v", body["cutoff"])
	}
	filters := body["filters"].(map[string]any)
	if filters["year"] != 2026.0 || filters["month"] != 4.0 || filters["kind"] != nil || filters["member_id"] != alice || filters["as_of"] != nil {
		t.Fatalf("filters %v", filters)
	}
	entries := body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries %v", entries)
	}
	first := entries[0].(map[string]any)
	if !slices.Equal(keys(first), []string{"balance", "confirmed_at", "date", "description", "inflow", "kind", "ledger_id", "member_id", "member_name", "outflow", "source_id"}) {
		t.Fatalf("entry keys %v", keys(first))
	}
	if first["ledger_id"] != "inflow-1" || first["source_id"] != "deposit-source" || first["confirmed_at"] != "2026-04-01T10:00:00+07:00" || first["date"] != "2026-03-31" ||
		first["kind"] != "deposit" || first["member_id"] != alice || first["member_name"] != "Member 1" || first["description"] != "Deposit" ||
		first["inflow"] != 300000.0 || first["outflow"] != 0.0 || first["balance"] != 300000.0 {
		t.Fatalf("entry %v", first)
	}
}

func TestExpenseEntryHasNoMember(t *testing.T) {
	body := decode(t, get(newServer(exampleSource()), "/api/v1/ledger?kind=expense", "alice"))
	entry := body["entries"].([]any)[0].(map[string]any)
	if entry["member_id"] != nil || entry["member_name"] != nil || entry["outflow"] != 80000.0 {
		t.Fatalf("%v", entry)
	}
}

func TestPastAsOfEndsAtTheFollowingLocalMidnight(t *testing.T) {
	body := decode(t, get(newServer(exampleSource()), "/api/v1/ledger?as_of=2026-04-03", "alice"))
	if body["cutoff"] != "2026-04-04T00:00:00+07:00" || body["closing_balance"] != 340000.0 || len(body["entries"].([]any)) != 3 {
		t.Fatalf("%v", body)
	}
	if body["filters"].(map[string]any)["as_of"] != "2026-04-03" {
		t.Fatalf("filters %v", body["filters"])
	}
}

func TestTodayAsOfUsesTheSnapshotInstant(t *testing.T) {
	body := decode(t, get(newServer(exampleSource()), "/api/v1/ledger?as_of=2026-04-10", "alice"))
	if body["cutoff"] != "2026-04-10T12:00:00.5+07:00" {
		t.Fatalf("cutoff %v", body["cutoff"])
	}
}

func TestEmptySelectionReturnsAnEmptyList(t *testing.T) {
	w := get(newServer(exampleSource()), "/api/v1/ledger?year=2025", "alice")
	body := decode(t, w)
	if !strings.Contains(w.Body.String(), `"entries":[]`) || body["closing_balance"] != 290000.0 || body["total_inflow"] != 0.0 || body["total_outflow"] != 0.0 {
		t.Fatalf("%s", w.Body.String())
	}
}

func TestInvalidSelectorsAreRefused(t *testing.T) {
	h := newServer(exampleSource())
	for _, query := range []string{
		"month=4", "year=2026&month=0", "year=2026&month=13", "year=2026&month=x", "year=26", "year=abc", "year=1999", "year=", "year=+2026",
		"kind=transfer", "kind=", "member_id=alice", "member_id=", "as_of=2026-4-3", "as_of=2026-04-11", "as_of=2026-02-30", "as_of=", "as_of=2026-04-03T10:00:00Z",
	} {
		for _, path := range []string{"/api/v1/ledger?", "/api/v1/reports?format=pdf&"} {
			wantError(t, get(h, path+query, "alice"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		}
	}
}

func TestAsOfTodayInWIBIsAccepted(t *testing.T) {
	h := newServer(exampleSource())
	for _, asOf := range []string{"2026-04-10", "2026-04-09", "2000-01-01"} {
		if w := get(h, "/api/v1/ledger?as_of="+asOf, "alice"); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", asOf, w.Code, w.Body.String())
		}
	}
}

func TestInvalidSelectorsDoNotReadTheLedger(t *testing.T) {
	source := exampleSource()
	get(newServer(source), "/api/v1/ledger?"+url.Values{"kind": {"x"}}.Encode(), "alice")
	if source.reads != 0 {
		t.Fatalf("%d reads", source.reads)
	}
}

func TestStoreFailureIsAnInternalError(t *testing.T) {
	source := exampleSource()
	source.err = errors.New("database is down")
	for _, target := range []string{"/api/v1/ledger", "/api/v1/reports?format=xlsx"} {
		w := get(newServer(source), target, "alice")
		wantError(t, w, http.StatusInternalServerError, "INTERNAL_ERROR")
		if strings.Contains(w.Body.String(), "database") {
			t.Fatalf("cause leaked: %s", w.Body.String())
		}
	}
}

func TestMemberIDMatchesInAnyCase(t *testing.T) {
	body := decode(t, get(newServer(exampleSource()), "/api/v1/ledger?member_id="+strings.ToUpper(alice), "alice"))
	if len(body["entries"].([]any)) != 2 || body["filters"].(map[string]any)["member_id"] != alice {
		t.Fatalf("%v", body)
	}
}
