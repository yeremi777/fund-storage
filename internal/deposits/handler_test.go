package deposits

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/proof"
)

const (
	aliceID = "00000000-0000-4000-8000-000000000001"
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
	deposits []*Deposit
	keys     map[string]string
	digests  map[string][32]byte
	proofs   map[string]proof.File
	submits  int
}

func newFakeStore() *fakeStore {
	return &fakeStore{keys: map[string]string{}, digests: map[string][32]byte{}, proofs: map[string]proof.File{}}
}

func (f *fakeStore) find(id string) *Deposit {
	for _, d := range f.deposits {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func (f *fakeStore) Submit(_ context.Context, memberID, key string, s Submission, now time.Time) (Deposit, bool, error) {
	f.submits++
	scoped := memberID + "/" + key
	if id, ok := f.keys[scoped]; ok {
		if f.digests[scoped] != s.digest() {
			return Deposit{}, false, ErrIdempotencyConflict
		}
		return *f.find(id), false, nil
	}
	if err := s.checkWindow(now); err != nil {
		return Deposit{}, false, err
	}
	d := &Deposit{ID: fmt.Sprintf("00000000-0000-4000-8000-1%011d", len(f.deposits)+1), MemberID: memberID, Amount: s.Amount, Method: s.Method,
		PaymentDate: s.PaymentDate, Note: s.Note, Status: StatusPending, ProofStatus: ProofNone, SubmittedAt: testNow.Add(time.Duration(len(f.deposits)) * time.Minute)}
	switch {
	case s.Proof != nil:
		d.ProofStatus = ProofAttached
		f.proofs[d.ID] = *s.Proof
	case s.ProofDirect:
		d.ProofStatus = ProofAwaiting
	}
	f.deposits = append(f.deposits, d)
	f.keys[scoped], f.digests[scoped] = d.ID, s.digest()
	return *d, true, nil
}

func (f *fakeStore) List(_ context.Context, memberID, status string) ([]Deposit, error) {
	var out []Deposit
	for _, d := range slices.Backward(f.deposits) {
		if (memberID == "" || d.MemberID == memberID) && (status == "" || d.Status == status) {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (f *fakeStore) Approve(_ context.Context, id, reviewerID string, a Approval) (Deposit, error) {
	d := f.find(id)
	switch {
	case d == nil:
		return Deposit{}, ErrNotFound
	case d.Status != StatusPending:
		return Deposit{}, ErrAlreadyReviewed
	}
	if err := d.checkApproval(a); err != nil {
		return Deposit{}, err
	}
	if a.Proof != nil {
		f.proofs[id], d.ProofStatus = *a.Proof, ProofAttached
	}
	reviewedAt := testNow.Add(time.Hour)
	d.Status, d.ConfirmedPaymentDate, d.ReviewerID, d.ReviewedAt = StatusVerified, &a.PaymentDate, &reviewerID, &reviewedAt
	return *d, nil
}

func (f *fakeStore) Reject(_ context.Context, id, reviewerID, reason string) (Deposit, error) {
	d := f.find(id)
	switch {
	case d == nil:
		return Deposit{}, ErrNotFound
	case d.Status != StatusPending:
		return Deposit{}, ErrAlreadyReviewed
	}
	reviewedAt := testNow.Add(time.Hour)
	d.Status, d.ReviewerID, d.ReviewedAt, d.RejectionReason = StatusRejected, &reviewerID, &reviewedAt, &reason
	return *d, nil
}

func (f *fakeStore) Proof(_ context.Context, id, memberID string) (proof.File, error) {
	d := f.find(id)
	file, ok := f.proofs[id]
	if d == nil || !ok || (memberID != "" && d.MemberID != memberID) {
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

func newServer(store *fakeStore) http.Handler { return newServerAt(store, testNow) }

func newServerAt(store *fakeStore, now time.Time) http.Handler {
	h := NewHandler(store, fakeRequire(false), fakeRequire(true))
	h.now = func() time.Time { return now }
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

func submit(t *testing.T, h http.Handler, user, key string, fields map[string]string, files ...upload) *httptest.ResponseRecorder {
	t.Helper()
	r := multipartRequest(t, http.MethodPost, "/api/v1/deposits", fields, files...)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return send(h, r, user)
}

func reviewRequest(t *testing.T, id, action string, fields map[string]string, files ...upload) *http.Request {
	t.Helper()
	return multipartRequest(t, http.MethodPost, "/api/v1/admin/deposits/"+id+"/"+action, fields, files...)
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
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func wantError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status || decode[errorBody](t, w).Error.Code != code {
		t.Fatalf("status=%d body=%s, want %d %s", w.Code, w.Body.String(), status, code)
	}
}

func TestSubmitCreatesAPendingDeposit(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	w := submit(t, h, "alice", key1, validFields(map[string]string{"note": " by hand "}))
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got := decode[map[string]any](t, w)
	want := map[string]any{"member_id": aliceID, "amount": float64(250000), "method": "cash", "payment_date": "2026-12-16", "note": "by hand",
		"status": "pending", "proof_status": "none", "confirmed_payment_date": nil, "reviewed_at": nil, "rejection_reason": nil}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
	if got["id"] == "" || got["submitted_at"] == nil {
		t.Fatalf("missing id or submitted_at: %v", got)
	}
}

func TestSubmitTakesTheMemberFromTheSession(t *testing.T) {
	store := newFakeStore()
	w := submit(t, newServer(store), "alice", key1, validFields(map[string]string{"member_id": bobID}))
	wantError(t, w, http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	if store.submits != 0 {
		t.Fatal("a rejected request reached the store")
	}
}

func TestSubmitProofModes(t *testing.T) {
	h := newServer(newFakeStore())
	for name, tc := range map[string]struct {
		key    string
		fields map[string]string
		files  []upload
		proof  string
	}{
		"attached file":   {key1, validFields(map[string]string{"method": "bank_transfer"}), []upload{pngUpload(t)}, "attached"},
		"sent directly":   {key2, validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}), nil, "awaiting_attachment"},
		"cash needs none": {"6c1d3e8a-9b2f-4a5c-8e7d-1f2a3b4c5d6e", validFields(nil), nil, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			w := submit(t, h, "alice", tc.key, tc.fields, tc.files...)
			if got := decode[map[string]any](t, w)["proof_status"]; w.Code != http.StatusCreated || got != tc.proof {
				t.Fatalf("status=%d proof_status=%v body=%s", w.Code, got, w.Body.String())
			}
		})
	}
}

func TestSubmitRequiresAUUIDIdempotencyKey(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	for _, key := range []string{"", "not-a-uuid", key1 + "x"} {
		wantError(t, submit(t, h, "alice", key, validFields(nil)), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	}
	if store.submits != 0 {
		t.Fatal("a request without a valid key reached the store")
	}
}

func TestSubmitIsMemberOnly(t *testing.T) {
	h := newServer(newFakeStore())
	wantError(t, submit(t, h, "admin", key1, validFields(nil)), http.StatusForbidden, "FORBIDDEN")
	wantError(t, submit(t, h, "", key1, validFields(nil)), http.StatusUnauthorized, "UNAUTHENTICATED")
}

func TestSubmitRetries(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	first := decode[map[string]any](t, submit(t, h, "alice", key1, validFields(nil)))
	t.Run("a matching retry returns the original", func(t *testing.T) {
		w := submit(t, h, "alice", key1, validFields(map[string]string{"note": "  "}))
		if w.Code != http.StatusOK || decode[map[string]any](t, w)["id"] != first["id"] || len(store.deposits) != 1 {
			t.Fatalf("status=%d deposits=%d body=%s", w.Code, len(store.deposits), w.Body.String())
		}
	})
	t.Run("changed input conflicts", func(t *testing.T) {
		wantError(t, submit(t, h, "alice", key1, validFields(map[string]string{"amount": "250001"})), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
	})
	t.Run("another member may reuse the key", func(t *testing.T) {
		if w := submit(t, h, "bob", key1, validFields(nil)); w.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("a retry after review shows the current status", func(t *testing.T) {
		approved := send(h, reviewRequest(t, first["id"].(string), "approve", map[string]string{"verification_note": "Received and checked.", "payment_date": "2026-12-16"}), "admin")
		if approved.Code != http.StatusOK {
			t.Fatalf("approve: %d %s", approved.Code, approved.Body.String())
		}
		w := submit(t, h, "alice", key1, validFields(nil))
		if got := decode[map[string]any](t, w); w.Code != http.StatusOK || got["status"] != "verified" || got["id"] != first["id"] {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("a retry after the date window moved on still matches", func(t *testing.T) {
		edge := map[string]string{"payment_date": "2025-11-12"}
		if w := submit(t, h, "bob", key2, validFields(edge)); w.Code != http.StatusCreated {
			t.Fatalf("first: %d %s", w.Code, w.Body.String())
		}
		later := newServerAt(store, testNow.Add(24*time.Hour))
		if w := submit(t, later, "bob", key2, validFields(edge)); w.Code != http.StatusOK {
			t.Fatalf("retry: status=%d body=%s", w.Code, w.Body.String())
		}
		wantError(t, submit(t, later, "bob", "6c1d3e8a-9b2f-4a5c-8e7d-1f2a3b4c5d6f", validFields(edge)), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	})
	t.Run("a second key makes a second deposit", func(t *testing.T) {
		if w := submit(t, h, "alice", key2, validFields(nil)); w.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
}

func TestSubmitFailedValidationConsumesNoKey(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	wantError(t, submit(t, h, "alice", key1, validFields(map[string]string{"amount": "10"})), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	if w := submit(t, h, "alice", key1, validFields(nil)); w.Code != http.StatusCreated {
		t.Fatalf("corrected request: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSubmitSizeLimits(t *testing.T) {
	h := newServer(newFakeStore())
	t.Run("a proof above 4 MiB is 413", func(t *testing.T) {
		big := append([]byte("%PDF-"), make([]byte, 4194304)...)
		wantError(t, submit(t, h, "alice", key1, validFields(nil), upload{field: "proof", contentType: "application/pdf", content: big}), http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
	})
	t.Run("a body above 5 MiB is 413", func(t *testing.T) {
		wantError(t, submit(t, h, "alice", key1, validFields(map[string]string{"note": strings.Repeat("x", 5<<20)})), http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
	})
	t.Run("a note with a NUL byte is 422", func(t *testing.T) {
		wantError(t, submit(t, h, "alice", key1, validFields(map[string]string{"note": "a\x00b"})), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	})
	t.Run("a mismatched proof is 422", func(t *testing.T) {
		wantError(t, submit(t, h, "alice", key1, validFields(nil), upload{field: "proof", contentType: "application/pdf", content: samplePNG(t)}), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	})
	t.Run("a json body is 422", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/deposits", strings.NewReader(`{"amount":5000}`))
		r.Header.Set("Idempotency-Key", key1)
		r.Header.Set("Content-Type", "application/json")
		wantError(t, send(h, r, "alice"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	})
}

func TestListScopes(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	submit(t, h, "alice", key1, validFields(nil))
	submit(t, h, "bob", key1, validFields(map[string]string{"amount": "5000", "note": "private"}))
	submit(t, h, "alice", key2, validFields(map[string]string{"amount": "7000"}))
	send(h, reviewRequest(t, store.deposits[0].ID, "approve", map[string]string{"verification_note": "Received and checked.", "payment_date": "2026-12-16"}), "admin")
	ids := func(w *httptest.ResponseRecorder) []string {
		var out []string
		for _, d := range decode[[]map[string]any](t, w) {
			out = append(out, d["id"].(string))
		}
		return out
	}
	list := func(target, user string) *httptest.ResponseRecorder {
		return send(h, httptest.NewRequest(http.MethodGet, target, nil), user)
	}
	d := store.deposits
	for name, tc := range map[string]struct {
		target, user string
		want         []string
	}{
		"own newest first":      {"/api/v1/deposits", "alice", []string{d[2].ID, d[0].ID}},
		"own with filter":       {"/api/v1/deposits?status=pending", "alice", []string{d[2].ID}},
		"another member's own":  {"/api/v1/deposits", "bob", []string{d[1].ID}},
		"admin sees all":        {"/api/v1/admin/deposits", "admin", []string{d[2].ID, d[1].ID, d[0].ID}},
		"admin with filter":     {"/api/v1/admin/deposits?status=verified", "admin", []string{d[0].ID}},
		"filter without result": {"/api/v1/admin/deposits?status=rejected", "admin", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := list(tc.target, tc.user)
			if got := ids(w); w.Code != http.StatusOK || !slices.Equal(got, tc.want) {
				t.Fatalf("status=%d got %v want %v", w.Code, got, tc.want)
			}
		})
	}
	t.Run("an empty list is an array", func(t *testing.T) {
		if body := strings.TrimSpace(list("/api/v1/admin/deposits?status=rejected", "admin").Body.String()); body != "[]" {
			t.Fatal(body)
		}
	})
	t.Run("an unknown status is 422", func(t *testing.T) {
		wantError(t, list("/api/v1/deposits?status=done", "alice"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	})
	t.Run("the admin cannot use the member list and a member cannot use the admin list", func(t *testing.T) {
		wantError(t, list("/api/v1/deposits", "admin"), http.StatusForbidden, "FORBIDDEN")
		wantError(t, list("/api/v1/admin/deposits", "alice"), http.StatusForbidden, "FORBIDDEN")
		wantError(t, list("/api/v1/deposits", ""), http.StatusUnauthorized, "UNAUTHENTICATED")
	})
}

func pendingDeposit(t *testing.T, h http.Handler, fields map[string]string, files ...upload) string {
	t.Helper()
	w := submit(t, h, "alice", fmt.Sprintf("00000000-0000-4000-8000-%012d", time.Now().UnixNano()%1_000_000_000_000), fields, files...)
	if w.Code != http.StatusCreated {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	return decode[map[string]any](t, w)["id"].(string)
}

func TestApprove(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	t.Run("a cash deposit is verified", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(nil))
		w := send(h, reviewRequest(t, id, "approve", map[string]string{"verification_note": "Received and checked.", "payment_date": "2026-12-15"}), "admin")
		got := decode[map[string]any](t, w)
		if w.Code != http.StatusOK || got["status"] != "verified" || got["confirmed_payment_date"] != "2026-12-15" || got["payment_date"] != "2026-12-16" || got["reviewed_at"] == nil {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("the missing proof is attached by the admin", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(map[string]string{"method": "bank_transfer", "proof_sent_directly": "true"}))
		w := send(h, reviewRequest(t, id, "approve", map[string]string{"verification_note": "Received and checked.", "payment_date": "2026-12-16"}, pngUpload(t)), "admin")
		if got := decode[map[string]any](t, w); w.Code != http.StatusOK || got["proof_status"] != "attached" || got["status"] != "verified" {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("a missing proof blocks verification", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}))
		wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": "2026-12-16"}), "admin"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		if store.find(id).Status != StatusPending {
			t.Fatal("deposit left pending state")
		}
	})
	t.Run("a repeat review is 409", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(nil))
		send(h, reviewRequest(t, id, "approve", map[string]string{"verification_note": "Received and checked.", "payment_date": "2026-12-16"}), "admin")
		wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": "2026-12-16"}), "admin"), http.StatusConflict, "ALREADY_REVIEWED")
		wantError(t, send(h, jsonRequest(id, `{"reason":"too late"}`), "admin"), http.StatusConflict, "ALREADY_REVIEWED")
	})
	t.Run("an invalid date is 422", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(nil))
		for _, date := range []string{"", "soon", "2024-01-01", "2026-12-25"} {
			wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": date}), "admin"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		}
	})
	t.Run("an unknown or malformed id is 404", func(t *testing.T) {
		for _, id := range []string{"00000000-0000-4000-8000-0000000000ff", "nope"} {
			wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": "2026-12-16"}), "admin"), http.StatusNotFound, "NOT_FOUND")
		}
	})
	t.Run("a member cannot review", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(nil))
		wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": "2026-12-16"}), "alice"), http.StatusForbidden, "FORBIDDEN")
	})
	t.Run("an oversized proof is 413", func(t *testing.T) {
		id := pendingDeposit(t, h, validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}))
		big := append([]byte("%PDF-"), make([]byte, 4194304)...)
		wantError(t, send(h, reviewRequest(t, id, "approve", map[string]string{"payment_date": "2026-12-16"}, upload{field: "proof", contentType: "application/pdf", content: big}), "admin"), http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
	})
}

func jsonRequest(id, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/admin/deposits/"+id+"/reject", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestReject(t *testing.T) {
	h := newServer(newFakeStore())
	id := pendingDeposit(t, h, validFields(nil))
	t.Run("a short reason is 422", func(t *testing.T) {
		for _, body := range []string{`{"reason":"no"}`, `{"reason":"   a  "}`, `{}`, `{"reason":"` + strings.Repeat("x", 501) + `"}`, `{"reason":"bad \u0000 text"}`} {
			wantError(t, send(h, jsonRequest(id, body), "admin"), http.StatusUnprocessableEntity, "VALIDATION_FAILED")
		}
	})
	t.Run("a malformed body or unknown field is 400", func(t *testing.T) {
		wantError(t, send(h, jsonRequest(id, `{`), "admin"), http.StatusBadRequest, "MALFORMED_JSON")
		wantError(t, send(h, jsonRequest(id, `{"reason":"fine","extra":1}`), "admin"), http.StatusBadRequest, "MALFORMED_JSON")
	})
	t.Run("the reason is trimmed and stored", func(t *testing.T) {
		w := send(h, jsonRequest(id, `{"reason":"  amount does not match  "}`), "admin")
		got := decode[map[string]any](t, w)
		if w.Code != http.StatusOK || got["status"] != "rejected" || got["rejection_reason"] != "amount does not match" || got["reviewed_at"] == nil {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("a repeat is 409", func(t *testing.T) {
		wantError(t, send(h, jsonRequest(id, `{"reason":"again"}`), "admin"), http.StatusConflict, "ALREADY_REVIEWED")
	})
	t.Run("an unknown id is 404", func(t *testing.T) {
		wantError(t, send(h, jsonRequest("00000000-0000-4000-8000-0000000000ff", `{"reason":"again"}`), "admin"), http.StatusNotFound, "NOT_FOUND")
	})
	t.Run("a member cannot reject", func(t *testing.T) {
		wantError(t, send(h, jsonRequest(pendingDeposit(t, h, validFields(nil)), `{"reason":"mine"}`), "alice"), http.StatusForbidden, "FORBIDDEN")
	})
}

func TestProofDownload(t *testing.T) {
	store := newFakeStore()
	h := newServer(store)
	withProof := pendingDeposit(t, h, validFields(map[string]string{"method": "bank_transfer"}), pngUpload(t))
	without := pendingDeposit(t, h, validFields(nil))
	get := func(id, user string) *httptest.ResponseRecorder {
		return send(h, httptest.NewRequest(http.MethodGet, "/api/v1/deposits/"+id+"/proof", nil), user)
	}
	for _, user := range []string{"alice", "admin"} {
		t.Run(user+" may download", func(t *testing.T) {
			w := get(withProof, user)
			header := w.Header()
			if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), samplePNG(t)) {
				t.Fatalf("status=%d", w.Code)
			}
			for name, want := range map[string]string{"Content-Type": "image/png", "Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff",
				"Content-Disposition": `attachment; filename="deposit-` + withProof + `.png"`} {
				if header.Get(name) != want {
					t.Errorf("%s = %q, want %q", name, header.Get(name), want)
				}
			}
		})
	}
	t.Run("another member gets 404", func(t *testing.T) {
		wantError(t, get(withProof, "bob"), http.StatusNotFound, "NOT_FOUND")
	})
	t.Run("a deposit without a file and an unknown id are both 404", func(t *testing.T) {
		wantError(t, get(without, "alice"), http.StatusNotFound, "NOT_FOUND")
		wantError(t, get("00000000-0000-4000-8000-0000000000ff", "admin"), http.StatusNotFound, "NOT_FOUND")
		wantError(t, get("nope", "admin"), http.StatusNotFound, "NOT_FOUND")
	})
	t.Run("both session headers are needed", func(t *testing.T) {
		wantError(t, get(withProof, ""), http.StatusUnauthorized, "UNAUTHENTICATED")
		r := httptest.NewRequest(http.MethodGet, "/api/v1/deposits/"+withProof+"/proof", nil)
		r.Header.Set("Authorization", "Bearer alice")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		wantError(t, w, http.StatusUnauthorized, "UNAUTHENTICATED")
	})
}
