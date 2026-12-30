package status

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/settings"
)

const (
	Paid               = "paid"
	Partial            = "partial"
	Unpaid             = "unpaid"
	RateMissing        = "rate_missing"
	SettlementUnknown  = "settlement_unknown"
	HistoryUnavailable = "history_unavailable"
)

type Member struct {
	ID           string
	Name         string
	Status       string
	JoinedPeriod string
	Changes      []dues.Change
	Deposits     []dues.Deposit
	Refunds      []dues.Refund
	Withdrawals  []dues.Withdrawal
}

// A stored rate entry with the instant it was recorded.
type RateRecord struct {
	Rate       dues.Rate
	RecordedAt time.Time
}

// The reminder day in force from the instant it was confirmed.
type ReminderRecord struct {
	Day int
	At  time.Time
}

// Everything a statement is computed from; each list is in the order it was recorded.
type Snapshot struct {
	At        time.Time
	Members   []Member
	Rates     []RateRecord
	Reminders []ReminderRecord
}

type Row struct {
	MemberID    string
	Name        string
	Period      dues.Period
	Charge      *int64
	Settled     *int64
	Outstanding *int64
	Status      string
	Reminder    *bool
}

// Rows for the period as known strictly before the cutoff; day is the calendar day the statement is read on.
func Compute(s Snapshot, period dues.Period, cutoff, day time.Time) ([]Row, error) {
	rates := ratesKnownBefore(s.Rates, cutoff)
	reminderDay := reminderDayBefore(s.Reminders, cutoff)
	var rows []Row
	for _, m := range s.Members {
		row, listed, err := memberRow(m, rates, period, cutoff, day, reminderDay)
		if err != nil {
			return nil, err
		}
		if listed {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.MemberID, b.MemberID) })
	return rows, nil
}

func memberRow(m Member, rates dues.Rates, period dues.Period, cutoff, day time.Time, reminderDay int) (Row, bool, error) {
	row := Row{MemberID: m.ID, Name: m.Name, Period: period}
	membership, err := dues.Known(m.Changes, cutoff)
	switch {
	case errors.Is(err, dues.ErrHistoryUnavailable):
		row.Status = HistoryUnavailable
		return row, true, nil
	case errors.Is(err, dues.ErrNotApproved) || (err == nil && !membership.Chargeable(period)):
		return Row{}, false, nil
	case err != nil:
		return Row{}, false, err
	}
	statement, err := dues.Calculate(dues.Input{Joined: &membership.Joined, Away: membership.Away, Rates: rates, Deposits: m.Deposits, Refunds: m.Refunds, Withdrawals: m.Withdrawals}, period, cutoff)
	if err != nil {
		return Row{}, false, err
	}
	month := statement.Months[len(statement.Months)-1]
	row.Charge, row.Settled, row.Outstanding = month.Charge, month.Settled, month.Outstanding
	switch {
	case month.Charge == nil:
		row.Status = RateMissing
	case month.Settled == nil:
		row.Status = SettlementUnknown
	case *month.Outstanding == 0:
		row.Status = Paid
	case *month.Settled == 0:
		row.Status = Unpaid
	default:
		row.Status = Partial
	}
	if month.Outstanding != nil {
		due := *month.Outstanding > 0 && (period.Before(dues.PeriodOf(day)) || dues.DayOfMonth(day) >= reminderDay)
		row.Reminder = &due
	}
	return row, true, nil
}

// The latest entry per month among those recorded before the cutoff.
func ratesKnownBefore(records []RateRecord, cutoff time.Time) dues.Rates {
	var rates dues.Rates
	for _, r := range records {
		if !r.RecordedAt.Before(cutoff) {
			continue
		}
		rates = slices.DeleteFunc(rates, func(e dues.Rate) bool { return e.From == r.Rate.From })
		rates = append(rates, r.Rate)
	}
	return rates
}

func reminderDayBefore(records []ReminderRecord, cutoff time.Time) int {
	day := settings.Defaults.ReminderDay
	for _, r := range records {
		if r.At.Before(cutoff) {
			day = r.Day
		}
	}
	return day
}
