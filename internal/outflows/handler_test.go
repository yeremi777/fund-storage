package outflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/proof"
)

const (
	bobID   = "00000000-0000-4000-8000-000000000002"
	adminID = "00000000-0000-4000-8000-000000000009"
	key1    = "5b0c7a4e-2f3d-4c64-9a3b-0d6a4f1f7a10"
	key2    = "b1f0a3d2-6c7e-4e29-8d51-3f6a9c2e4b77"
)

var users = map[string]auth.User{
	"alice": {ID: aliceID, Username: "alice", Role: auth.RoleMember, Status: auth.StatusActive},
	"bob":   {ID: bobID, Username: "bob", Role: auth.RoleMember, Status: auth.StatusActive},
	"admin": {ID: adminID, Username: "admin", Role: auth.RoleAdmin, Status: auth.StatusActive},
}

type fakeStore struct {
	evidenceStore
	withdrawalStore
	expenses []Expense
	refunds  []Refund
	keys     map[string]string
	digests  map[string][32]byte
	proofs   map[string]proof.File
	creates  int
	reject   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{keys: map[string]string{}, digests: map[string][32]byte{}, proofs: map[string]proof.File{}}
}

func (f *fakeStore) replay(scoped string, digest [32]byte) (id string, found bool, err error) {
	id, found = f.keys[scoped]
	if found && f.digests[scoped] != digest {
		return "", true, ErrIdempotencyConflict
	}
	return id, found, nil
}

func (f *fakeStore) CreateExpense(_ context.Context, actorID, key string, in ExpenseInput) (Expense, bool, error) {
	f.creates++
	scoped := "expense/" + actorID + "/" + key
	id, found, err := f.replay(scoped, in.digest())
	if err != nil {
		return Expense{}, false, err
	}
	if found {
		for _, e := range f.expenses {
			if e.ID == id {
				return e, false, nil
			}
		}
	}
	if f.reject != nil {
		return Expense{}, false, f.reject
	}
	e := Expense{ID: fmt.Sprintf("00000000-0000-4000-8000-1%011d", len(f.expenses)+1), Amount: in.Amount, Category: in.Category, Recipient: in.Recipient,
		Description: in.Description, ExpenseDate: in.Date, HasProof: in.Proof != nil, ConfirmedAt: testNow}
	if in.Proof != nil {
		f.proofs[e.ID] = *in.Proof
	}
	f.expenses = append(f.expenses, e)
	f.keys[scoped], f.digests[scoped] = e.ID, in.digest()
	return e, true, nil
}

func (f *fakeStore) CreateRefund(_ context.Context, actorID, key string, in RefundInput) (Refund, bool, error) {
	f.creates++
	scoped := "refund/" + actorID + "/" + key
	id, found, err := f.replay(scoped, in.digest())
	if err != nil {
		return Refund{}, false, err
	}
	if found {
		for _, r := range f.refunds {
			if r.ID == id {
				return r, false, nil
			}
		}
	}
	if f.reject != nil {
		return Refund{}, false, f.reject
	}
	r := Refund{ID: fmt.Sprintf("00000000-0000-4000-8000-2%011d", len(f.refunds)+1), MemberID: in.MemberID, Amount: in.Amount, RefundDate: in.Date, ConfirmedAt: testNow}
	f.refunds = append(f.refunds, r)
	f.keys[scoped], f.digests[scoped] = r.ID, in.digest()
	return r, true, nil
}

func (f *fakeStore) ExpenseProof(_ context.Context, id string) (proof.File, error) {
	file, ok := f.proofs[id]
	if !ok {
		return proof.File{}, ErrNotFound
	}
	return file, nil
}

func fakeRequire(adminOnly bool) func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			user, ok := users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			if !ok || r.Header.Get("x-session-hash") == "" {
				httpx.WriteError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Valid bearer token and x-session-hash are required.")
				return
			}
			if adminOnly && user.Role != auth.RoleAdmin {
				httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Admin access is required.")
				return
			}
			next(w, r, user)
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

func send(h http.Handler, r *http.Request, user string) *httptest.ResponseRecorder {
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+user)
		r.Header.Set("x-session-hash", "session")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func postExpense(t *testing.T, h http.Handler, user, key string, fields map[string]string, files ...upload) *httptest.ResponseRecorder {
	t.Helper()
	r := multipartRequest(t, http.MethodPost, "/api/v1/admin/expenses", fields, files...)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return send(h, r, user)
}

func postRefund(h http.Handler, user, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/admin/refunds", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return send(h, r, user)
}

func refundJSON(memberID string, amount int64) string {
	return fmt.Sprintf(`{"member_id":%q,"amount":%d,"refund_date":"2026-12-17"}`, memberID, amount)
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

type errorBody struct {
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func wantError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status || decode[errorBody](t, w).Error.Code != code {
		t.Fatalf("status=%d body=%s, want %d %s", w.Code, w.Body.String(), status, code)
	}
}

func TestExpenseIsCreatedWithItsRecord(t *testing.T) {
	store := newFakeStore()
	w := postExpense(t, newServer(store), "admin", key1, expenseFields(nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got := decode[map[string]any](t, w)
	want := map[string]any{"amount": float64(70000), "category": "food", "recipient": "Warung Bu Sari", "description": "Lunch for the trip",
		"expense_date": "2026-12-16", "has_proof": false, "confirmed_at": "2026-12-17T03:00:00Z"}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
	if got["id"] == "" || got["id"] == nil {
		t.Fatalf("missing id: %v", got)
	}
	if _, ok := got["member_id"]; ok {
		t.Error("an expense carries no member id")
	}
}

func TestExpenseWithProofReportsIt(t *testing.T) {
	store := newFakeStore()
	w := postExpense(t, newServer(store), "admin", key1, expenseFields(nil), pngUpload(t))
	if w.Code != http.StatusCreated || decode[map[string]any](t, w)["has_proof"] != true {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestExpenseIsAdminOnly(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	wantError(t, postExpense(t, h, "alice", key1, expenseFields(nil)), http.StatusForbidden, "FORBIDDEN")
	wantError(t, postExpense(t, h, "", key1, expenseFields(nil)), http.StatusUnauthorized, "UNAUTHENTICATED")
	if store.creates != 0 {
		t.Fatal("a refused caller reached the store")
	}
}

func TestCreationRequiresAUUIDIdempotencyKey(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	for _, key := range []string{"", "not-a-uuid", key1 + "x"} {
		wantError(t, postExpense(t, h, "admin", key, expenseFields(nil)), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		wantError(t, postRefund(h, "admin", key, refundJSON(aliceID, 1)), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	}
	if store.creates != 0 {
		t.Fatal("a request without a valid key reached the store")
	}
}

func TestInvalidExpenseInputNeverReachesTheStore(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	for name, fields := range map[string]map[string]string{
		"unknown category": expenseFields(map[string]string{"category": "snacks"}),
		"zero amount":      expenseFields(map[string]string{"amount": "0"}),
		"member id":        expenseFields(map[string]string{"member_id": aliceID}),
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, postExpense(t, h, "admin", key1, fields), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		})
	}
	if store.creates != 0 {
		t.Fatal("invalid input reached the store")
	}
}

func TestExpenseDateAfterTomorrowIsRejected(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	wantError(t, postExpense(t, h, "admin", key1, expenseFields(map[string]string{"expense_date": "2026-12-19"})), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	if store.creates != 0 {
		t.Fatal("a date after tomorrow reached the store")
	}
	if w := postExpense(t, h, "admin", key1, expenseFields(map[string]string{"expense_date": "2026-12-18"})); w.Code != http.StatusCreated {
		t.Fatalf("tomorrow: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestExpenseProofSizeBoundary(t *testing.T) {
	pdf := func(size int) upload {
		body := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte{' '}, size-len("%PDF-1.4\n%%EOF"))...)
		return upload{"proof", "application/pdf", append(body, []byte("%%EOF")...)}
	}
	h := newServer(newFakeStore())
	if w := postExpense(t, h, "admin", key1, expenseFields(nil), pdf(proof.MaxSize)); w.Code != http.StatusCreated {
		t.Fatalf("at the limit: status=%d body=%s", w.Code, w.Body.String())
	}
	wantError(t, postExpense(t, h, "admin", key2, expenseFields(nil), pdf(proof.MaxSize+1)), http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
	huge := upload{"proof", "application/pdf", make([]byte, 5<<20)}
	wantError(t, postExpense(t, h, "admin", key2, expenseFields(nil), huge), http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
}

func TestExpenseReplayAndConflict(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	first := postExpense(t, h, "admin", key1, expenseFields(nil), pngUpload(t))
	replay := postExpense(t, h, "admin", key1, expenseFields(nil), pngUpload(t))
	if replay.Code != http.StatusOK || decode[map[string]any](t, replay)["id"] != decode[map[string]any](t, first)["id"] || len(store.expenses) != 1 {
		t.Fatalf("replay status=%d body=%s expenses=%d", replay.Code, replay.Body.String(), len(store.expenses))
	}
	wantError(t, postExpense(t, h, "admin", key1, expenseFields(map[string]string{"amount": "70001"}), pngUpload(t)), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
	wantError(t, postExpense(t, h, "admin", key1, expenseFields(nil), upload{"proof", "application/pdf", samplePDF()}), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
	wantError(t, postExpense(t, h, "admin", key1, expenseFields(nil)), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
}

func TestKeysAreScopedToTheOperation(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	if w := postExpense(t, h, "admin", key1, expenseFields(nil)); w.Code != http.StatusCreated {
		t.Fatalf("expense: %d %s", w.Code, w.Body.String())
	}
	if w := postRefund(h, "admin", key1, refundJSON(aliceID, 5)); w.Code != http.StatusCreated {
		t.Fatalf("refund with the expense key: %d %s", w.Code, w.Body.String())
	}
}

func TestCreationOutcomesMapToErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"credit unavailable":   {ErrCreditUnavailable, http.StatusConflict, "CREDIT_UNAVAILABLE"},
		"insufficient credit":  {ErrInsufficientCredit, http.StatusConflict, "INSUFFICIENT_CREDIT"},
		"insufficient balance": {ErrInsufficientBalance, http.StatusConflict, "INSUFFICIENT_BALANCE"},
		"financial range":      {dues.ErrFinancialRange, http.StatusConflict, "FINANCIAL_RANGE_EXCEEDED"},
		"unknown member":       {ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		"pending registration": {ErrNotApproved, http.StatusConflict, "NOT_APPROVED"},
		"database failure":     {errors.New("connection reset"), http.StatusInternalServerError, "INTERNAL_ERROR"},
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			store.reject = tc.err
			h := newServer(store)
			wantError(t, postRefund(h, "admin", key1, refundJSON(aliceID, 5)), tc.status, tc.code)
			if tc.status == http.StatusConflict && strings.HasPrefix(tc.code, "INSUFFICIENT") {
				wantError(t, postExpense(t, h, "admin", key1, expenseFields(nil)), tc.status, tc.code)
			}
			if len(store.refunds)+len(store.expenses) != 0 {
				t.Fatal("a refused operation was stored")
			}
		})
	}
}

func TestRefundIsCreated(t *testing.T) {
	store := newFakeStore()
	w := postRefund(newServer(store), "admin", key1, refundJSON(aliceID, 60000))
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got := decode[map[string]any](t, w)
	want := map[string]any{"member_id": aliceID, "amount": float64(60000), "refund_date": "2026-12-17", "confirmed_at": "2026-12-17T03:00:00Z"}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
	if got["id"] == nil || got["id"] == "" {
		t.Fatalf("missing id: %v", got)
	}
}

func TestRefundIsAdminOnly(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	wantError(t, postRefund(h, "alice", key1, refundJSON(aliceID, 5)), http.StatusForbidden, "FORBIDDEN")
	wantError(t, postRefund(h, "", key1, refundJSON(aliceID, 5)), http.StatusUnauthorized, "UNAUTHENTICATED")
	if store.creates != 0 {
		t.Fatal("a refused caller reached the store")
	}
}

func TestInvalidRefundInput(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	for name, body := range map[string]string{
		"zero amount":         refundJSON(aliceID, 0),
		"fractional amount":   `{"member_id":"` + aliceID + `","amount":10500.50,"refund_date":"2026-12-17"}`,
		"member not a uuid":   refundJSON("alice", 5),
		"date after tomorrow": `{"member_id":"` + aliceID + `","amount":5,"refund_date":"2026-12-19"}`,
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, postRefund(h, "admin", key1, body), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		})
	}
	wantError(t, postRefund(h, "admin", key1, `{"member_id":`), http.StatusBadRequest, "MALFORMED_JSON")
	wantError(t, postRefund(h, "admin", key1, `{"member_id":"`+aliceID+`","amount":5,"refund_date":"2026-12-17","note":"x"}`), http.StatusBadRequest, "MALFORMED_JSON")
	if store.creates != 0 {
		t.Fatal("invalid input reached the store")
	}
}

func TestRefundReplayAndConflict(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	first := postRefund(h, "admin", key1, refundJSON(aliceID, 60000))
	replay := postRefund(h, "admin", key1, refundJSON(aliceID, 60000))
	if replay.Code != http.StatusOK || decode[map[string]any](t, replay)["id"] != decode[map[string]any](t, first)["id"] || len(store.refunds) != 1 {
		t.Fatalf("replay status=%d body=%s refunds=%d", replay.Code, replay.Body.String(), len(store.refunds))
	}
	wantError(t, postRefund(h, "admin", key1, refundJSON(aliceID, 60001)), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
	wantError(t, postRefund(h, "admin", key1, refundJSON(bobID, 60000)), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
}

func getProof(h http.Handler, id, user string) *httptest.ResponseRecorder {
	return send(h, httptest.NewRequest(http.MethodGet, "/api/v1/expenses/"+id+"/proof", nil), user)
}

func TestEveryUserReadsAnExpenseProof(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	created := decode[map[string]any](t, postExpense(t, h, "admin", key1, expenseFields(nil), pngUpload(t)))
	id := created["id"].(string)
	for _, user := range []string{"alice", "bob", "admin"} {
		w := getProof(h, id, user)
		header := w.Header()
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), samplePNG(t)) || header.Get("Content-Type") != "image/png" ||
			header.Get("Content-Disposition") != `attachment; filename="expense-`+id+`.png"` || header.Get("Cache-Control") != "private, no-store" || header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: status=%d headers=%v", user, w.Code, header)
		}
	}
}

func TestExpenseProofRouteRefusesAndHides(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	withProof := decode[map[string]any](t, postExpense(t, h, "admin", key1, expenseFields(nil), pngUpload(t)))["id"].(string)
	without := decode[map[string]any](t, postExpense(t, h, "admin", key2, expenseFields(map[string]string{"amount": "5"})))["id"].(string)
	wantError(t, getProof(h, withProof, ""), http.StatusUnauthorized, "UNAUTHENTICATED")
	wantError(t, getProof(h, without, "alice"), http.StatusNotFound, "NOT_FOUND")
	wantError(t, getProof(h, "00000000-0000-4000-8000-ffffffffffff", "alice"), http.StatusNotFound, "NOT_FOUND")
	wantError(t, getProof(h, "not-a-uuid", "alice"), http.StatusNotFound, "NOT_FOUND")

	noSession := httptest.NewRequest(http.MethodGet, "/api/v1/expenses/"+withProof+"/proof", nil)
	noSession.Header.Set("Authorization", "Bearer alice")
	wantError(t, send(h, noSession, ""), http.StatusUnauthorized, "UNAUTHENTICATED")
}
