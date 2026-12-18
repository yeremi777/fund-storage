package status

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

type Store interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

type guard func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc

type Handler struct {
	store   Store
	require guard
	now     func() time.Time
}

func NewHandler(store Store, require guard) Handler {
	return Handler{store: store, require: require, now: time.Now}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("GET /api/v1/status", h.require(h.get))
}

type rowBody struct {
	MemberID    string `json:"member_id"`
	Name        string `json:"name"`
	Period      string `json:"period"`
	Charge      *int64 `json:"charge"`
	Settled     *int64 `json:"settled"`
	Outstanding *int64 `json:"outstanding"`
	Status      string `json:"status"`
	Reminder    *bool  `json:"reminder"`
}

func (h Handler) get(w http.ResponseWriter, r *http.Request, _ auth.User) {
	now := h.now()
	query := r.URL.Query()
	period := dues.PeriodOf(now)
	if query.Has("period") {
		parsed, err := dues.ParsePeriod(query.Get("period"))
		if err != nil || period.Before(parsed) {
			validationFailed(w, "period must be a month as YYYY-MM no later than the current month.")
			return
		}
		period = parsed
	}
	cutoff, day := now, now
	if query.Has("as_of") {
		asOf, err := dues.ParseDay(query.Get("as_of"))
		if err != nil || dues.DayCutoff(now).Before(dues.DayCutoff(asOf)) || dues.PeriodOf(asOf).Before(period) {
			validationFailed(w, "as_of must be a date as YYYY-MM-DD from the first day of the period through today.")
			return
		}
		if dues.DayCutoff(asOf).Before(dues.DayCutoff(now)) {
			cutoff, day = dues.DayCutoff(asOf), asOf
		}
	}
	snapshot, err := h.store.Snapshot(r.Context())
	if err != nil {
		internalError(w, "load status snapshot", err)
		return
	}
	rows, err := Compute(snapshot, period, cutoff, day)
	if err != nil {
		internalError(w, "compute status", err)
		return
	}
	bodies := make([]rowBody, 0, len(rows))
	for _, row := range rows {
		bodies = append(bodies, rowBody{MemberID: row.MemberID, Name: row.Name, Period: row.Period.String(), Charge: row.Charge, Settled: row.Settled,
			Outstanding: row.Outstanding, Status: row.Status, Reminder: row.Reminder})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(bodies)
}

func validationFailed(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
}

func internalError(w http.ResponseWriter, operation string, err error) {
	slog.Error(operation, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
}
