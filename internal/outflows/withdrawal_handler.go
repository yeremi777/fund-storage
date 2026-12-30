package outflows

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

type withdrawalStore interface {
	SubmitWithdrawal(context.Context, string, string, int64) (Withdrawal, bool, error)
	ListWithdrawals(context.Context, string, string) ([]Withdrawal, error)
	ReviewWithdrawal(context.Context, string, string, *WithdrawalApproval, string) (Withdrawal, error)
}

func (h Handler) registerWithdrawals(mux httpx.Mux, store withdrawalStore) {
	mux.HandleFunc("POST /api/v1/withdrawals", h.require(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if u.Role != auth.RoleMember {
			httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Member access is required.")
			return
		}
		key := r.Header.Get("Idempotency-Key")
		if !formdata.IsUUID(key) {
			invalidRequest(w, "Idempotency-Key must be a UUID.")
			return
		}
		req, ok := httpx.DecodeJSON[struct {
			Amount json.RawMessage `json:"requested_amount"`
		}](w, r)
		if !ok {
			return
		}
		amount, err := parseWithdrawalAmount(string(req.Amount))
		if requestError(w, err) {
			return
		}
		result, created, err := store.SubmitWithdrawal(r.Context(), u.ID, key, amount)
		if !requestError(w, err) {
			writeJSON(w, created, result)
		}
	}))
	list := func(w http.ResponseWriter, r *http.Request, u auth.User) {
		member := u.ID
		if u.Role == auth.RoleAdmin {
			member = ""
		}
		status := r.URL.Query().Get("status")
		if status != "" && status != "pending" && status != "approved" && status != "rejected" {
			invalidRequest(w, "status must be pending, approved or rejected.")
			return
		}
		result, err := store.ListWithdrawals(r.Context(), member, status)
		if !requestError(w, err) {
			w.Header().Set("Cache-Control", "private, no-store")
			writeJSON(w, false, result)
		}
	}
	mux.HandleFunc("GET /api/v1/withdrawals", h.require(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if u.Role != auth.RoleMember {
			httpx.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Member access is required.")
			return
		}
		list(w, r, u)
	}))
	mux.HandleFunc("GET /api/v1/admin/withdrawals", h.requireAdmin(list))
	mux.HandleFunc("POST /api/v1/admin/withdrawals/{id}/approve", h.requireAdmin(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		id := r.PathValue("id")
		if !formdata.IsUUID(id) {
			invalidRequest(w, "id must be a UUID.")
			return
		}
		form, ok := httpx.DecodeMultipart(w, r)
		if !ok {
			return
		}
		if requestError(w, formdata.OnlyFields(form, "approved_amount", "payout_date", "verification_note")) {
			return
		}
		value, err := formdata.Field(form, "approved_amount")
		if requestError(w, err) {
			return
		}
		amount, err := parseWithdrawalAmount(value)
		if requestError(w, err) {
			return
		}
		value, err = formdata.Field(form, "payout_date")
		if requestError(w, err) {
			return
		}
		date, err := formdata.ParseDay("payout_date", value)
		if err == nil {
			err = checkDate(date, h.now())
		}
		if requestError(w, err) {
			return
		}
		file, err := formdata.ReadProof(form)
		if requestError(w, err) {
			return
		}
		note, err := formdata.VerificationNote(form)
		if requestError(w, err) {
			return
		}
		if file == nil && note == nil {
			invalidRequest(w, "proof or verification_note is required.")
			return
		}
		result, err := store.ReviewWithdrawal(r.Context(), id, u.ID, &WithdrawalApproval{Amount: amount, Date: date, Note: note, Proof: file}, "")
		if !requestError(w, err) {
			writeJSON(w, false, result)
		}
	}))
	mux.HandleFunc("POST /api/v1/admin/withdrawals/{id}/reject", h.requireAdmin(func(w http.ResponseWriter, r *http.Request, u auth.User) {
		id := r.PathValue("id")
		if !formdata.IsUUID(id) {
			invalidRequest(w, "id must be a UUID.")
			return
		}
		req, ok := httpx.DecodeJSON[struct {
			Reason string `json:"reason"`
		}](w, r)
		if !ok {
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if n := utf8.RuneCountInString(reason); n < 3 || n > 500 || !formdata.ValidText(reason) {
			invalidRequest(w, "reason must be 3 to 500 characters of valid text.")
			return
		}
		result, err := store.ReviewWithdrawal(r.Context(), id, u.ID, nil, reason)
		if !requestError(w, err) {
			writeJSON(w, false, result)
		}
	}))
}

func parseWithdrawalAmount(value string) (int64, error) {
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil || amount <= 0 || strings.HasPrefix(value, "+") {
		return 0, invalid("amount must be a positive whole rupiah value.")
	}
	return amount, nil
}
