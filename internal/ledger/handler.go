package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/httpx"
)

var (
	uuidPattern  = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	yearPattern  = regexp.MustCompile(`^\d{4}$`)
	monthPattern = regexp.MustCompile(`^\d{1,2}$`)
)

type Source interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

type guard func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc

type Handler struct {
	source  Source
	require guard
	now     func() time.Time
}

func NewHandler(source Source, require guard) Handler {
	return Handler{source: source, require: require, now: time.Now}
}

func (h Handler) Register(mux httpx.Mux) {
	mux.HandleFunc("GET /api/v1/ledger", h.require(h.ledger))
	mux.HandleFunc("GET /api/v1/reports", h.require(h.report))
}

type entryBody struct {
	LedgerID    string  `json:"ledger_id"`
	SourceID    string  `json:"source_id"`
	ConfirmedAt string  `json:"confirmed_at"`
	Date        string  `json:"date"`
	Kind        string  `json:"kind"`
	MemberID    *string `json:"member_id"`
	MemberName  *string `json:"member_name"`
	Description string  `json:"description"`
	Inflow      int64   `json:"inflow"`
	Outflow     int64   `json:"outflow"`
	Balance     int64   `json:"balance"`
}

type filtersBody struct {
	Year     *int    `json:"year"`
	Month    *int    `json:"month"`
	Kind     *string `json:"kind"`
	MemberID *string `json:"member_id"`
	AsOf     *string `json:"as_of"`
}

type statementBody struct {
	Cutoff         string      `json:"cutoff"`
	Currency       string      `json:"currency"`
	Filters        filtersBody `json:"filters"`
	ClosingBalance int64       `json:"closing_balance"`
	TotalInflow    int64       `json:"total_inflow"`
	TotalOutflow   int64       `json:"total_outflow"`
	Entries        []entryBody `json:"entries"`
}

func newStatementBody(st Statement) statementBody {
	body := statementBody{Cutoff: st.Cutoff.In(wib).Format(time.RFC3339Nano), Currency: Currency, ClosingBalance: st.Closing,
		TotalInflow: st.Inflow, TotalOutflow: st.Outflow, Entries: make([]entryBody, 0, len(st.Entries))}
	f := st.Filter
	if f.Year != 0 {
		body.Filters.Year = &f.Year
	}
	if f.Month != 0 {
		body.Filters.Month = &f.Month
	}
	if f.Kind != "" {
		body.Filters.Kind = &f.Kind
	}
	if f.MemberID != "" {
		body.Filters.MemberID = &f.MemberID
	}
	if f.AsOf != "" {
		body.Filters.AsOf = &f.AsOf
	}
	for _, e := range st.Entries {
		body.Entries = append(body.Entries, entryBody{LedgerID: e.LedgerID(), SourceID: e.SourceID, ConfirmedAt: e.ConfirmedAt.In(wib).Format(time.RFC3339Nano),
			Date: e.Date.Format(time.DateOnly), Kind: e.Kind, MemberID: e.MemberID, MemberName: e.MemberName, Description: e.Description,
			Inflow: e.Inflow, Outflow: e.Outflow, Balance: e.Balance})
	}
	return body
}

func (h Handler) ledger(w http.ResponseWriter, r *http.Request, _ auth.User) {
	st, ok := h.statement(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(newStatementBody(st))
}

func (h Handler) report(w http.ResponseWriter, r *http.Request, _ auth.User) {
	format := r.URL.Query().Get("format")
	if format != "pdf" && format != "xlsx" {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "format must be pdf or xlsx.")
		return
	}
	st, ok := h.statement(w, r)
	if !ok {
		return
	}
	contentType, render := "application/pdf", writePDF
	if format == "xlsx" {
		contentType, render = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", writeXLSX
	}
	file, err := render(st)
	if err != nil {
		slog.Error("render report", "format", format, "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
		return
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Length", strconv.Itoa(len(file)))
	header.Set("Content-Disposition", `attachment; filename="fund-ledger-`+st.Cutoff.Add(-time.Nanosecond).In(wib).Format(time.DateOnly)+"."+format+`"`)
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(file)
}

// The statement behind the API and both exports.
func (h Handler) statement(w http.ResponseWriter, r *http.Request) (Statement, bool) {
	filter, closed, err := h.parseFilter(r.URL.Query())
	if err != nil {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error())
		return Statement{}, false
	}
	snap, err := h.source.Snapshot(r.Context())
	if err != nil {
		slog.Error("read ledger", "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error.")
		return Statement{}, false
	}
	cutoff := snap.At
	if closed != nil {
		cutoff = *closed
	}
	statement := Build(snap.Entries, cutoff, filter)
	if statement.RangeExceeded {
		httpx.WriteError(w, http.StatusConflict, "FINANCIAL_RANGE_EXCEEDED", "Financial result exceeds the supported range.")
		return Statement{}, false
	}
	return statement, true
}

// The cutoff is set only for a closed past day.
func (h Handler) parseFilter(q url.Values) (f Filter, cutoff *time.Time, err error) {
	if q.Has("year") {
		if !yearPattern.MatchString(q.Get("year")) {
			return f, nil, errors.New("year must be a four-digit year.")
		}
		f.Year, _ = strconv.Atoi(q.Get("year"))
		if f.Year < 2000 {
			return f, nil, errors.New("year must be 2000 or later.")
		}
	}
	if q.Has("month") {
		month, _ := strconv.Atoi(q.Get("month"))
		if !monthPattern.MatchString(q.Get("month")) || month < 1 || month > 12 {
			return f, nil, errors.New("month must be 1 to 12.")
		}
		if f.Year == 0 {
			return f, nil, errors.New("month needs a year.")
		}
		f.Month = month
	}
	if q.Has("kind") {
		f.Kind = q.Get("kind")
		if f.Kind != KindDeposit && f.Kind != KindExpense && f.Kind != KindRefund && f.Kind != KindWithdrawal {
			return f, nil, errors.New("kind must be deposit, expense, refund or withdrawal.")
		}
	}
	if q.Has("member_id") {
		if !uuidPattern.MatchString(q.Get("member_id")) {
			return f, nil, errors.New("member_id must be a UUID.")
		}
		f.MemberID = strings.ToLower(q.Get("member_id"))
	}
	if q.Has("as_of") {
		asOf, err := time.ParseInLocation(time.DateOnly, q.Get("as_of"), wib)
		if err != nil || asOf.After(h.now().In(wib)) {
			return f, nil, errors.New("as_of must be a date up to today as YYYY-MM-DD.")
		}
		f.AsOf = q.Get("as_of")
		if f.AsOf != h.now().In(wib).Format(time.DateOnly) {
			closed := dues.DayCutoff(asOf)
			cutoff = &closed
		}
	}
	return f, cutoff, nil
}
