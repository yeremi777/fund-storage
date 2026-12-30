package status

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/formdata"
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

type statementMonth struct {
	Period      string `json:"period"`
	Charge      *int64 `json:"charge"`
	Settled     *int64 `json:"settled"`
	Outstanding *int64 `json:"outstanding"`
}

type statementBody struct {
	MemberID              string           `json:"member_id"`
	Currency              string           `json:"currency"`
	AsOf                  string           `json:"as_of"`
	Cutoff                string           `json:"cutoff"`
	Period                string           `json:"period"`
	CalculationStatus     string           `json:"calculation_status"`
	TotalVerifiedDeposits int64            `json:"total_verified_deposits"`
	PersonalBalance       int64            `json:"personal_balance"`
	TotalWithdrawals      int64            `json:"total_withdrawals"`
	TotalRefunds          int64            `json:"total_refunds"`
	OutstandingTotal      *int64           `json:"outstanding_total"`
	Credit                *int64           `json:"credit"`
	Months                []statementMonth `json:"months"`
}

func NewHandler(store Store, require guard) Handler {
	return Handler{store: store, require: require, now: time.Now}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("GET /api/v1/status", h.require(h.get))
	mux.HandleFunc("GET /api/v1/members", h.require(h.members))
	mux.HandleFunc("GET /api/v1/members/{id}/statement", h.require(h.statement))
}

func (h Handler) statement(w http.ResponseWriter, r *http.Request, caller auth.User) {
	id := r.PathValue("id")
	if !formdata.IsUUID(id) {
		validationFailed(w, "id must be a UUID.")
		return
	}
	id = strings.ToLower(id)
	if caller.Role != auth.RoleAdmin && caller.ID != id {
		httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Member was not found.")
		return
	}
	s, err := h.store.Snapshot(r.Context())
	if err != nil {
		internalError(w, "load member statement", err)
		return
	}
	cutoff := s.At
	day := cutoff.In(time.FixedZone("WIB", 7*60*60))
	if r.URL.Query().Has("as_of") {
		requested, err := dues.ParseDay(r.URL.Query().Get("as_of"))
		minimum, _ := dues.ParseDay("2000-01-01")
		if err != nil || requested.Before(minimum) || requested.After(day) {
			validationFailed(w, "as_of must be a day from 2000-01-01 through today as YYYY-MM-DD.")
			return
		}
		if requested.Format(time.DateOnly) != day.Format(time.DateOnly) {
			cutoff = dues.DayCutoff(requested)
		}
		day = requested
	}
	for _, m := range s.Members {
		if m.ID != id {
			continue
		}
		membership, membershipErr := dues.Known(m.Changes, cutoff)
		if errors.Is(membershipErr, dues.ErrNotApproved) {
			break
		}
		if membershipErr != nil && !errors.Is(membershipErr, dues.ErrHistoryUnavailable) {
			internalError(w, "calculate member statement", membershipErr)
			return
		}
		body := statementBody{MemberID: id, Currency: "IDR", AsOf: day.Format(time.DateOnly), Cutoff: cutoff.Format(time.RFC3339Nano), Period: dues.PeriodOf(day).String(), CalculationStatus: "known", Months: []statementMonth{}}
		for _, d := range m.Deposits {
			if d.Status == dues.DepositVerified && d.VerifiedAt.Before(cutoff) {
				body.TotalVerifiedDeposits, err = dues.AddMoney(body.TotalVerifiedDeposits, d.Amount)
				if err != nil {
					financialRange(w)
					return
				}
			}
		}
		for _, refund := range m.Refunds {
			if refund.ConfirmedAt.Before(cutoff) {
				body.TotalRefunds, err = dues.AddMoney(body.TotalRefunds, refund.Amount)
				if err != nil {
					financialRange(w)
					return
				}
			}
		}
		for _, withdrawal := range m.Withdrawals {
			if withdrawal.ConfirmedAt.Before(cutoff) {
				body.TotalWithdrawals, err = dues.AddMoney(body.TotalWithdrawals, withdrawal.Amount)
				if err != nil {
					financialRange(w)
					return
				}
			}
		}
		if body.TotalRefunds > body.TotalVerifiedDeposits || body.TotalWithdrawals > body.TotalVerifiedDeposits-body.TotalRefunds {
			financialRange(w)
			return
		}
		body.PersonalBalance = body.TotalVerifiedDeposits - body.TotalRefunds - body.TotalWithdrawals
		if errors.Is(membershipErr, dues.ErrHistoryUnavailable) {
			body.CalculationStatus = "history_unavailable"
		} else {
			st, err := dues.Calculate(dues.Input{Joined: &membership.Joined, Away: membership.Away, Rates: ratesKnownBefore(s.Rates, cutoff), Deposits: m.Deposits, Refunds: m.Refunds, Withdrawals: m.Withdrawals}, dues.PeriodOf(day), cutoff)
			if err != nil {
				if errors.Is(err, dues.ErrFinancialRange) {
					financialRange(w)
					return
				}
				internalError(w, "calculate member statement", err)
				return
			}
			body.OutstandingTotal, body.Credit = st.Owed, st.Credit
			for _, month := range st.Months {
				body.Months = append(body.Months, statementMonth{month.Period.String(), month.Charge, month.Settled, month.Outstanding})
			}
			if st.Credit == nil {
				body.CalculationStatus = "rate_missing"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Member was not found.")
}

func financialRange(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusConflict, "FINANCIAL_RANGE_EXCEEDED", "Financial result exceeds the supported range.")
}

func (h Handler) members(w http.ResponseWriter, r *http.Request, _ auth.User) {
	snapshot, err := h.store.Snapshot(r.Context())
	if err != nil {
		internalError(w, "load members", err)
		return
	}
	type row struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Status       string `json:"status"`
		JoinedPeriod string `json:"joined_period"`
	}
	slices.SortFunc(snapshot.Members, func(a, b Member) int { return strings.Compare(a.ID, b.ID) })
	rows := make([]row, 0, len(snapshot.Members))
	for _, m := range snapshot.Members {
		rows = append(rows, row{m.ID, m.Name, m.Status, m.JoinedPeriod})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(rows)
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
		if errors.Is(err, dues.ErrFinancialRange) {
			financialRange(w)
			return
		}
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
