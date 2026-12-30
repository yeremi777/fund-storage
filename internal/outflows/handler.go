package outflows

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/proof"
)

var proofExtensions = map[string]string{"image/jpeg": "jpg", "image/png": "png", "application/pdf": "pdf"}

type Store interface {
	evidenceStore
	withdrawalStore
	CreateExpense(ctx context.Context, actorID, key string, in ExpenseInput) (expense Expense, created bool, err error)
	CreateRefund(ctx context.Context, actorID, key string, in RefundInput) (refund Refund, created bool, err error)
	ExpenseProof(ctx context.Context, id string) (proof.File, error)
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
	h.registerEvidence(mux, h.store)
	h.registerWithdrawals(mux, h.store)
	mux.HandleFunc("POST /api/v1/admin/expenses", h.requireAdmin(h.createExpense))
	mux.HandleFunc("GET /api/v1/expenses/{id}/proof", h.require(h.downloadProof))
	mux.HandleFunc("POST /api/v1/admin/refunds", h.requireAdmin(h.createRefund))
}

type expenseBody struct {
	ID          string    `json:"id"`
	Amount      int64     `json:"amount"`
	Category    string    `json:"category"`
	Recipient   string    `json:"recipient"`
	Description string    `json:"description"`
	ExpenseDate string    `json:"expense_date"`
	HasProof    bool      `json:"has_proof"`
	ConfirmedAt time.Time `json:"confirmed_at"`
}

type refundBody struct {
	ID          string    `json:"id"`
	MemberID    string    `json:"member_id"`
	Amount      int64     `json:"amount"`
	RefundDate  string    `json:"refund_date"`
	ConfirmedAt time.Time `json:"confirmed_at"`
}

func (h Handler) createExpense(w http.ResponseWriter, r *http.Request, admin auth.User) {
	key := r.Header.Get("Idempotency-Key")
	if !formdata.IsUUID(key) {
		invalidRequest(w, "Idempotency-Key must be a UUID.")
		return
	}
	form, ok := httpx.DecodeMultipart(w, r)
	if !ok {
		return
	}
	input, err := parseExpense(form)
	if err == nil {
		err = checkDate(input.Date, h.now())
	}
	if requestError(w, err) {
		return
	}
	e, created, err := h.store.CreateExpense(r.Context(), admin.ID, key, input)
	if requestError(w, err) {
		return
	}
	writeJSON(w, created, expenseBody{ID: e.ID, Amount: e.Amount, Category: e.Category, Recipient: e.Recipient, Description: e.Description,
		ExpenseDate: e.ExpenseDate.Format(time.DateOnly), HasProof: e.HasProof, ConfirmedAt: e.ConfirmedAt.UTC()})
}

func (h Handler) createRefund(w http.ResponseWriter, r *http.Request, admin auth.User) {
	key := r.Header.Get("Idempotency-Key")
	if !formdata.IsUUID(key) {
		invalidRequest(w, "Idempotency-Key must be a UUID.")
		return
	}
	var input RefundInput
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		form, ok := httpx.DecodeMultipart(w, r)
		if !ok {
			return
		}
		if requestError(w, formdata.OnlyFields(form, "member_id", "amount", "refund_date", "verification_note")) {
			return
		}
		member, err := formdata.Field(form, "member_id")
		if requestError(w, err) {
			return
		}
		amount, err := formdata.Field(form, "amount")
		if requestError(w, err) {
			return
		}
		date, err := formdata.Field(form, "refund_date")
		if requestError(w, err) {
			return
		}
		note, err := formdata.VerificationNote(form)
		if requestError(w, err) {
			return
		}
		input, err = parseRefund(refundRequest{MemberID: &member, Amount: json.RawMessage(amount), RefundDate: &date, VerificationNote: note})
		if requestError(w, err) {
			return
		}
		input.Proof, err = formdata.ReadProof(form)
	} else {
		req, ok := httpx.DecodeJSON[refundRequest](w, r)
		if !ok {
			return
		}
		input, err = parseRefund(req)
	}
	if err == nil {
		err = checkDate(input.Date, h.now())
	}
	if requestError(w, err) {
		return
	}
	refund, created, err := h.store.CreateRefund(r.Context(), admin.ID, key, input)
	if requestError(w, err) {
		return
	}
	writeJSON(w, created, refundBody{ID: refund.ID, MemberID: refund.MemberID, Amount: refund.Amount,
		RefundDate: refund.RefundDate.Format(time.DateOnly), ConfirmedAt: refund.ConfirmedAt.UTC()})
}

func (h Handler) downloadProof(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	if !formdata.IsUUID(id) {
		httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Proof was not found.")
		return
	}
	file, err := h.store.ExpenseProof(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Proof was not found.")
		return
	}
	if err != nil {
		internalError(w, "load expense proof", err)
		return
	}
	header := w.Header()
	header.Set("Content-Type", file.MIME)
	header.Set("Content-Length", strconv.Itoa(len(file.Content)))
	header.Set("Content-Disposition", `attachment; filename="expense-`+id+`.`+proofExtensions[file.MIME]+`"`)
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(file.Content)
}

// A creation error written as its response; false means no error.
func requestError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if bad, ok := errors.AsType[*InvalidError](err); ok {
		invalidRequest(w, bad.Message)
		return true
	}
	for _, c := range []struct {
		err     error
		status  int
		code    string
		message string
	}{
		{proof.ErrTooLarge, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Proof exceeds 4 MiB."},
		{ErrPendingWithdrawal, http.StatusConflict, "PENDING_WITHDRAWAL", "A withdrawal is already pending."},
		{ErrReviewedWithdrawal, http.StatusConflict, "ALREADY_REVIEWED", "Withdrawal is already reviewed."},
		{ErrPersonalBalance, http.StatusConflict, "INSUFFICIENT_PERSONAL_BALANCE", "Amount exceeds Personal Balance."},
		{ErrNotFound, http.StatusNotFound, "NOT_FOUND", "Member was not found."},
		{ErrNotApproved, http.StatusConflict, "NOT_APPROVED", "Registration is not approved."},
		{ErrCreditUnavailable, http.StatusConflict, "CREDIT_UNAVAILABLE", "Credit is unavailable until every Dues rate is known."},
		{ErrInsufficientCredit, http.StatusConflict, "INSUFFICIENT_CREDIT", "Refund exceeds the available Credit."},
		{ErrInsufficientBalance, http.StatusConflict, "INSUFFICIENT_BALANCE", "Amount exceeds the Balance."},
		{dues.ErrFinancialRange, http.StatusConflict, "FINANCIAL_RANGE_EXCEEDED", "Financial result exceeds the supported range."},
		{ErrIdempotencyConflict, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Idempotency-Key was used with different input."},
	} {
		if errors.Is(err, c.err) {
			httpx.WriteError(w, c.status, c.code, c.message)
			return true
		}
	}
	internalError(w, "handle outflow request", err)
	return true
}

func invalidRequest(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
}

func internalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
}

func writeJSON(w http.ResponseWriter, created bool, body any) {
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
