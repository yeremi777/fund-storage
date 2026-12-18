package rates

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

var (
	testNow  = time.Date(2026, 3, 10, 3, 0, 0, 0, time.UTC)
	recorded = time.Date(2026, 3, 1, 1, 0, 0, 0, time.UTC)
)

type fakeStore struct {
	entries []Entry
	actor   string
	current dues.Period
	err     error
}

func (f *fakeStore) Schedule(context.Context) ([]Entry, error) { return f.entries, f.err }

func (f *fakeStore) Set(_ context.Context, actorID string, from dues.Period, amount int64, current dues.Period) (Entry, error) {
	f.actor, f.current = actorID, current
	d, err := decide(f.entries, from, amount, current)
	if err != nil {
		return Entry{}, err
	}
	if !d.write {
		return *d.existing, nil
	}
	e := Entry{Seq: 99, From: from, Amount: amount, RecordedAt: testNow}
	f.entries = append(f.entries, e)
	return e, nil
}

func fakeRequire(adminOnly bool) func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			role := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if role == "" {
				httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
				return
			}
			if adminOnly && role != auth.RoleAdmin {
				httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Admin access is required.")
				return
			}
			next(w, r, auth.User{ID: "actor-" + role, Role: role})
		}
	}
}

func newServer(store *fakeStore) http.Handler {
	h := NewHandler(store, fakeRequire(false), fakeRequire(true))
	h.now = func() time.Time { return testNow }
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

func send(h http.Handler, method, target, body, role string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if role != "" {
		r.Header.Set("Authorization", "Bearer "+role)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Error.Code
}

func TestPutSavesTheRateAndReturnsIt(t *testing.T) {
	store := &fakeStore{}
	w := send(newServer(store), http.MethodPut, "/api/v1/admin/dues-rates/2026-06", `{"amount":150000}`, auth.RoleAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["effective_month"] != "2026-06" || got["amount"] != float64(150000) || got["recorded_at"] != "2026-03-10T03:00:00Z" {
		t.Fatalf("body = %v", got)
	}
	if store.actor != "actor-admin" || store.current != (dues.Period{Year: 2026, Month: time.March}) {
		t.Fatalf("actor %q, current %v", store.actor, store.current)
	}
}

func TestPutReplayReturnsTheStoredEntryWithoutAWrite(t *testing.T) {
	store := &fakeStore{entries: []Entry{{Seq: 1, From: jan, Amount: 100, RecordedAt: recorded}}}
	w := send(newServer(store), http.MethodPut, "/api/v1/admin/dues-rates/2026-01", `{"amount":100}`, auth.RoleAdmin)
	if w.Code != http.StatusOK || len(store.entries) != 1 || !strings.Contains(w.Body.String(), `"recorded_at":"2026-03-01T01:00:00Z"`) {
		t.Fatalf("status %d entries %d body %s", w.Code, len(store.entries), w.Body)
	}
}

func TestPutRefusesToChangeAMonthInForce(t *testing.T) {
	store := &fakeStore{entries: []Entry{{Seq: 1, From: jan, Amount: 100, RecordedAt: recorded}}}
	w := send(newServer(store), http.MethodPut, "/api/v1/admin/dues-rates/2026-02", `{"amount":120}`, auth.RoleAdmin)
	if w.Code != http.StatusConflict || errorCode(t, w) != "RATE_IN_FORCE" || len(store.entries) != 1 {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
}

func TestPutValidatesTheMonthAndAmount(t *testing.T) {
	for name, tc := range map[string]struct{ month, body string }{
		"month without zero padding": {"2026-6", `{"amount":100}`},
		"month before 2000":          {"1999-12", `{"amount":100}`},
		"not a month":                {"june", `{"amount":100}`},
		"missing amount":             {"2026-06", `{}`},
		"null amount":                {"2026-06", `{"amount":null}`},
		"zero":                       {"2026-06", `{"amount":0}`},
		"negative":                   {"2026-06", `{"amount":-5}`},
		"fraction":                   {"2026-06", `{"amount":10500.50}`},
		"exponent":                   {"2026-06", `{"amount":1e3}`},
		"above bigint":               {"2026-06", `{"amount":9223372036854775808}`},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeStore{}
			w := send(newServer(store), http.MethodPut, "/api/v1/admin/dues-rates/"+tc.month, tc.body, auth.RoleAdmin)
			if w.Code != http.StatusUnprocessableEntity || errorCode(t, w) != "VALIDATION_FAILED" || len(store.entries) != 0 {
				t.Fatalf("status %d body %s", w.Code, w.Body)
			}
		})
	}
}

func TestPutAcceptsTheLargestBigint(t *testing.T) {
	w := send(newServer(&fakeStore{}), http.MethodPut, "/api/v1/admin/dues-rates/2026-06", `{"amount":9223372036854775807}`, auth.RoleAdmin)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
}

func TestPutRejectsMalformedAndUnknownFields(t *testing.T) {
	for _, body := range []string{`{`, `{"amount":100,"extra":1}`, `{"amount":"abc"}`} {
		w := send(newServer(&fakeStore{}), http.MethodPut, "/api/v1/admin/dues-rates/2026-06", body, auth.RoleAdmin)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "MALFORMED_JSON" {
			t.Errorf("%s: status %d body %s", body, w.Code, w.Body)
		}
	}
}

func TestPutIsAdminOnly(t *testing.T) {
	store := &fakeStore{}
	for role, status := range map[string]int{auth.RoleMember: http.StatusForbidden, "": http.StatusUnauthorized} {
		w := send(newServer(store), http.MethodPut, "/api/v1/admin/dues-rates/2026-06", `{"amount":100}`, role)
		if w.Code != status || len(store.entries) != 0 {
			t.Errorf("role %q: status %d", role, w.Code)
		}
	}
}

func TestGetListsTheScheduleForAnySignedInUser(t *testing.T) {
	store := &fakeStore{entries: []Entry{{Seq: 1, From: jan, Amount: 100, RecordedAt: recorded}, {Seq: 2, From: jun, Amount: 150, RecordedAt: recorded}}}
	w := send(newServer(store), http.MethodGet, "/api/v1/dues-rates", "", auth.RoleMember)
	want := `[{"effective_month":"2026-01","amount":100,"recorded_at":"2026-03-01T01:00:00Z"},{"effective_month":"2026-06","amount":150,"recorded_at":"2026-03-01T01:00:00Z"}]`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	if w := send(newServer(&fakeStore{}), http.MethodGet, "/api/v1/dues-rates", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status %d", w.Code)
	}
	if w := send(newServer(&fakeStore{}), http.MethodGet, "/api/v1/dues-rates", "", auth.RoleAdmin); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty schedule body %s", w.Body)
	}
}
