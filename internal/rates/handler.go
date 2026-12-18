package rates

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

type Store interface {
	Schedule(ctx context.Context) ([]Entry, error)
	Set(ctx context.Context, actorID string, from dues.Period, amount int64, current dues.Period) (Entry, error)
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
	mux.HandleFunc("GET /api/v1/dues-rates", h.require(h.list))
	mux.HandleFunc("PUT /api/v1/admin/dues-rates/{month}", h.requireAdmin(h.put))
}

type entryBody struct {
	EffectiveMonth string    `json:"effective_month"`
	Amount         int64     `json:"amount"`
	RecordedAt     time.Time `json:"recorded_at"`
}

func newEntryBody(e Entry) entryBody {
	return entryBody{EffectiveMonth: e.From.String(), Amount: e.Amount, RecordedAt: e.RecordedAt.UTC()}
}

func (h Handler) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	schedule, err := h.store.Schedule(r.Context())
	if err != nil {
		internalError(w, "list dues rates", err)
		return
	}
	bodies := make([]entryBody, 0, len(schedule))
	for _, e := range schedule {
		bodies = append(bodies, newEntryBody(e))
	}
	writeJSON(w, http.StatusOK, bodies)
}

func (h Handler) put(w http.ResponseWriter, r *http.Request, admin auth.User) {
	from, err := dues.ParsePeriod(r.PathValue("month"))
	if err != nil || from.Year < 2000 {
		validationFailed(w, "Month must be YYYY-MM from 2000-01.")
		return
	}
	input, ok := httpx.DecodeJSON[struct {
		Amount *json.Number `json:"amount"`
	}](w, r)
	if !ok {
		return
	}
	var amount int64
	if input.Amount != nil {
		amount, err = strconv.ParseInt(input.Amount.String(), 10, 64)
	}
	if input.Amount == nil || err != nil || amount < 1 {
		validationFailed(w, "amount must be a positive whole rupiah value.")
		return
	}
	entry, err := h.store.Set(r.Context(), admin.ID, from, amount, dues.PeriodOf(h.now()))
	switch {
	case errors.Is(err, dues.ErrRateLocked):
		httpx.WriteError(w, http.StatusConflict, "RATE_IN_FORCE", "A rate already covers that month and can only change from a future month.")
		return
	case err != nil:
		internalError(w, "set dues rate", err)
		return
	}
	writeJSON(w, http.StatusOK, newEntryBody(entry))
}

func validationFailed(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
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
