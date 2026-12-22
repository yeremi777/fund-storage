package deposits

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/proof"
)

var proofExtensions = map[string]string{"image/jpeg": "jpg", "image/png": "png", "application/pdf": "pdf"}

type Store interface {
	Submit(ctx context.Context, memberID, key string, s Submission, now time.Time) (deposit Deposit, created bool, err error)
	List(ctx context.Context, memberID, status string) ([]Deposit, error)
	Approve(ctx context.Context, id, reviewerID string, a Approval) (Deposit, error)
	Reject(ctx context.Context, id, reviewerID, reason string) (Deposit, error)
	Proof(ctx context.Context, id, memberID string) (proof.File, error)
}

type guard func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc

type Handler struct {
	store        Store
	require      guard
	requireAdmin guard
	now          func() time.Time
}

func NewHandler(store Store, require, requireAdmin guard) Handler {
	return Handler{store: store, require: require, requireAdmin: requireAdmin, now: time.Now}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("POST /api/v1/deposits", h.requireMember(h.submit))
	mux.HandleFunc("GET /api/v1/deposits", h.requireMember(h.listOwn))
	mux.HandleFunc("GET /api/v1/deposits/{id}/proof", h.require(h.downloadProof))
	mux.HandleFunc("GET /api/v1/admin/deposits", h.requireAdmin(h.listAll))
	mux.HandleFunc("POST /api/v1/admin/deposits/{id}/approve", h.requireAdmin(h.approve))
	mux.HandleFunc("POST /api/v1/admin/deposits/{id}/reject", h.requireAdmin(h.reject))
}

type depositBody struct {
	ID                   string     `json:"id"`
	MemberID             string     `json:"member_id"`
	Amount               int64      `json:"amount"`
	Method               string     `json:"method"`
	PaymentDate          string     `json:"payment_date"`
	Note                 *string    `json:"note"`
	Status               string     `json:"status"`
	ProofStatus          string     `json:"proof_status"`
	SubmittedAt          time.Time  `json:"submitted_at"`
	ConfirmedPaymentDate *string    `json:"confirmed_payment_date"`
	ReviewedAt           *time.Time `json:"reviewed_at"`
	RejectionReason      *string    `json:"rejection_reason"`
}

func newDepositBody(d Deposit) depositBody {
	body := depositBody{ID: d.ID, MemberID: d.MemberID, Amount: d.Amount, Method: d.Method, PaymentDate: d.PaymentDate.Format(time.DateOnly), Note: d.Note,
		Status: d.Status, ProofStatus: d.ProofStatus, SubmittedAt: d.SubmittedAt.UTC(), ReviewedAt: d.ReviewedAt, RejectionReason: d.RejectionReason}
	if d.ConfirmedPaymentDate != nil {
		date := d.ConfirmedPaymentDate.Format(time.DateOnly)
		body.ConfirmedPaymentDate = &date
	}
	if body.ReviewedAt != nil {
		reviewed := body.ReviewedAt.UTC()
		body.ReviewedAt = &reviewed
	}
	return body
}

func (h Handler) submit(w http.ResponseWriter, r *http.Request, member auth.User) {
	key := r.Header.Get("Idempotency-Key")
	if !formdata.IsUUID(key) {
		invalidRequest(w, "Idempotency-Key must be a UUID.")
		return
	}
	form, ok := httpx.DecodeMultipart(w, r)
	if !ok {
		return
	}
	submission, err := parseSubmission(form)
	if requestError(w, err) {
		return
	}
	deposit, created, err := h.store.Submit(r.Context(), member.ID, key, submission, h.now())
	if errors.Is(err, ErrIdempotencyConflict) {
		httpx.WriteError(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Idempotency-Key was used with different input.")
		return
	}
	if requestError(w, err) {
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, newDepositBody(deposit))
}

func (h Handler) listOwn(w http.ResponseWriter, r *http.Request, member auth.User) {
	h.list(w, r, member.ID)
}

func (h Handler) listAll(w http.ResponseWriter, r *http.Request, _ auth.User) {
	h.list(w, r, "")
}

func (h Handler) list(w http.ResponseWriter, r *http.Request, memberID string) {
	status := r.URL.Query().Get("status")
	if status != "" && !slices.Contains([]string{StatusPending, StatusVerified, StatusRejected}, status) {
		invalidRequest(w, "status must be pending, verified or rejected.")
		return
	}
	deposits, err := h.store.List(r.Context(), memberID, status)
	if err != nil {
		internalError(w, "list deposits", err)
		return
	}
	bodies := make([]depositBody, 0, len(deposits))
	for _, d := range deposits {
		bodies = append(bodies, newDepositBody(d))
	}
	writeJSON(w, http.StatusOK, bodies)
}

func (h Handler) approve(w http.ResponseWriter, r *http.Request, admin auth.User) {
	id := r.PathValue("id")
	if !formdata.IsUUID(id) {
		notFound(w)
		return
	}
	form, ok := httpx.DecodeMultipart(w, r)
	if !ok {
		return
	}
	approval, err := parseApproval(form)
	if requestError(w, err) {
		return
	}
	deposit, err := h.store.Approve(r.Context(), id, admin.ID, approval)
	if reviewError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, newDepositBody(deposit))
}

func (h Handler) reject(w http.ResponseWriter, r *http.Request, admin auth.User) {
	id := r.PathValue("id")
	if !formdata.IsUUID(id) {
		notFound(w)
		return
	}
	input, ok := httpx.DecodeJSON[struct {
		Reason *string `json:"reason"`
	}](w, r)
	if !ok {
		return
	}
	var raw string
	if input.Reason != nil {
		raw = *input.Reason
	}
	reason, err := parseReason(raw)
	if requestError(w, err) {
		return
	}
	deposit, err := h.store.Reject(r.Context(), id, admin.ID, reason)
	if reviewError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, newDepositBody(deposit))
}

func (h Handler) downloadProof(w http.ResponseWriter, r *http.Request, user auth.User) {
	id := r.PathValue("id")
	if !formdata.IsUUID(id) {
		notFound(w)
		return
	}
	scope := user.ID
	if user.Role == auth.RoleAdmin {
		scope = ""
	}
	file, err := h.store.Proof(r.Context(), id, scope)
	if errors.Is(err, ErrNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		internalError(w, "load proof", err)
		return
	}
	header := w.Header()
	header.Set("Content-Type", file.MIME)
	header.Set("Content-Length", strconv.Itoa(len(file.Content)))
	header.Set("Content-Disposition", `attachment; filename="deposit-`+id+`.`+proofExtensions[file.MIME]+`"`)
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(file.Content)
}

func (h Handler) requireMember(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return h.require(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		if user.Role != auth.RoleMember {
			httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Member access is required.")
			return
		}
		next(w, r, user)
	})
}

func requestError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if bad, ok := errors.AsType[*InvalidError](err); ok {
		invalidRequest(w, bad.Message)
	} else if errors.Is(err, proof.ErrTooLarge) {
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Proof exceeds 4 MiB.")
	} else {
		internalError(w, "handle deposit request", err)
	}
	return true
}

func reviewError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		notFound(w)
	case errors.Is(err, ErrAlreadyReviewed):
		httpx.WriteError(w, http.StatusConflict, "ALREADY_REVIEWED", "Deposit was already reviewed.")
	case errors.Is(err, dues.ErrFinancialRange):
		httpx.WriteError(w, http.StatusConflict, "FINANCIAL_RANGE_EXCEEDED", "Financial result exceeds the supported range.")
	default:
		return requestError(w, err)
	}
	return true
}

func invalidRequest(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
}

func notFound(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Deposit was not found.")
}

func internalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
