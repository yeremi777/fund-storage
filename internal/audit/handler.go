package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/yeremi777/fund-storage/internal/httpx"
)

type Store interface {
	List(ctx context.Context, limit int, after *Cursor) (Report, error)
}

// One page of events and the failed sign-in count at request time.
type Report struct {
	Events        []Event
	More          bool
	FailedSignIns int
}

type Handler struct {
	store Store
	admin func(http.HandlerFunc) http.HandlerFunc
}

// The guard is the admin check of the auth package, whatever its user type.
func NewHandler[U any](store Store, requireAdmin func(func(http.ResponseWriter, *http.Request, U)) http.HandlerFunc) Handler {
	admin := func(next http.HandlerFunc) http.HandlerFunc {
		return requireAdmin(func(w http.ResponseWriter, r *http.Request, _ U) { next(w, r) })
	}
	return Handler{store: store, admin: admin}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("GET /api/v1/admin/audit", h.admin(h.list))
}

type eventBody struct {
	ID          int64           `json:"id"`
	ActorID     string          `json:"actor_id"`
	Action      string          `json:"action"`
	TargetType  string          `json:"target_type"`
	TargetID    *string         `json:"target_id"`
	Details     json.RawMessage `json:"details"`
	ConfirmedAt time.Time       `json:"confirmed_at"`
}

func (h Handler) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := DefaultLimit
	if query.Has("limit") {
		parsed, err := strconv.Atoi(query.Get("limit"))
		if err != nil || parsed < 1 || parsed > MaxLimit {
			validationFailed(w, "limit must be an integer from 1 to 1000.")
			return
		}
		limit = parsed
	}
	var after *Cursor
	if query.Has("cursor") {
		cursor, err := ParseCursor(query.Get("cursor"))
		if err != nil {
			validationFailed(w, "cursor is not valid.")
			return
		}
		after = &cursor
	}
	report, err := h.store.List(r.Context(), limit, after)
	if err != nil {
		slog.Error("list audit events", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
		return
	}
	events := make([]eventBody, 0, len(report.Events))
	for _, e := range report.Events {
		events = append(events, eventBody{ID: e.ID, ActorID: e.ActorID, Action: e.Action, TargetType: e.TargetType, TargetID: e.TargetID, Details: e.Details, ConfirmedAt: e.ConfirmedAt.UTC()})
	}
	var next *string
	if report.More && len(report.Events) > 0 {
		last := report.Events[len(report.Events)-1]
		cursor := Cursor{At: last.ConfirmedAt, ID: last.ID}.String()
		next = &cursor
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Events        []eventBody `json:"events"`
		NextCursor    *string     `json:"next_cursor"`
		FailedSignIns int         `json:"failed_sign_ins_24h"`
	}{events, next, report.FailedSignIns})
}

func validationFailed(w http.ResponseWriter, message string) {
	httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", message)
}
