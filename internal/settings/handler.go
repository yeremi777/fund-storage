package settings

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

type Store interface {
	Current(ctx context.Context) (Settings, error)
	Update(ctx context.Context, actorID string, p Patch) (Settings, error)
}

type guard func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc

type Handler struct {
	store        Store
	require      guard
	requireAdmin guard
}

func NewHandler(store Store, require, requireAdmin guard) Handler {
	return Handler{store: store, require: require, requireAdmin: requireAdmin}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("GET /api/v1/settings", h.require(h.get))
	mux.HandleFunc("PATCH /api/v1/admin/settings", h.requireAdmin(h.patch))
}

type body struct {
	AppName       string  `json:"app_name"`
	BankName      *string `json:"bank_name"`
	AccountHolder *string `json:"account_holder"`
	AccountNumber *string `json:"account_number"`
	ReminderDay   int     `json:"reminder_day"`
}

func newBody(s Settings) body {
	return body{AppName: s.AppName, BankName: s.BankName, AccountHolder: s.AccountHolder, AccountNumber: s.AccountNumber, ReminderDay: s.ReminderDay}
}

func (h Handler) get(w http.ResponseWriter, r *http.Request, _ auth.User) {
	current, err := h.store.Current(r.Context())
	if err != nil {
		internalError(w, "read settings", err)
		return
	}
	writeJSON(w, newBody(current))
}

func (h Handler) patch(w http.ResponseWriter, r *http.Request, admin auth.User) {
	input, ok := httpx.DecodeJSON[Patch](w, r)
	if !ok {
		return
	}
	saved, err := h.store.Update(r.Context(), admin.ID, input)
	if bad, isInvalid := errors.AsType[*InvalidError](err); isInvalid {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", bad.Message)
		return
	}
	if err != nil {
		internalError(w, "update settings", err)
		return
	}
	writeJSON(w, newBody(saved))
}

func internalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
