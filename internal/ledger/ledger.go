package ledger

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	KindDeposit    = "deposit"
	KindExpense    = "expense"
	KindRefund     = "refund"
	KindWithdrawal = "withdrawal"

	Currency = "IDR"
)

var wib = time.FixedZone("WIB", 7*60*60)

// One confirmed inflow or outflow, with Balance filled by Build.
type Entry struct {
	Seq         int64
	SourceID    string
	ConfirmedAt time.Time
	Date        time.Time
	Kind        string
	MemberID    *string
	MemberName  *string
	Description string
	Inflow      int64
	Outflow     int64
	Balance     int64
}

// Zero values select everything. AsOf is echoed in the Statement and applied by the cutoff.
type Filter struct {
	Year     int
	Month    int
	Kind     string
	MemberID string
	AsOf     string
}

type Statement struct {
	Cutoff        time.Time
	Filter        Filter
	Closing       int64
	Inflow        int64
	Outflow       int64
	Entries       []Entry
	RangeExceeded bool
}

func (e Entry) LedgerID() string {
	if e.direction() == 0 {
		return fmt.Sprintf("inflow-%d", e.Seq)
	}
	return fmt.Sprintf("outflow-%d", e.Seq)
}

// Inflows are ranked before outflows at an equal instant.
func (e Entry) direction() int {
	if e.Kind == KindDeposit {
		return 0
	}
	return 1
}

// Running balances cover every confirmed entry before the cutoff, and the filter only selects rows.
func Build(entries []Entry, cutoff time.Time, f Filter) Statement {
	posted := slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return !e.ConfirmedAt.Before(cutoff) })
	slices.SortFunc(posted, func(a, b Entry) int {
		return cmp.Or(a.ConfirmedAt.Compare(b.ConfirmedAt), cmp.Compare(a.direction(), b.direction()), cmp.Compare(a.Seq, b.Seq))
	})
	st := Statement{Cutoff: cutoff, Filter: f, Entries: []Entry{}}
	for _, e := range posted {
		if e.Inflow < 0 || e.Outflow < 0 || e.Inflow > math.MaxInt64-st.Closing || e.Outflow > st.Closing+e.Inflow {
			st.RangeExceeded = true
			return st
		}
		st.Closing += e.Inflow
		st.Closing -= e.Outflow
		e.Balance = st.Closing
		if f.matches(e) {
			if e.Inflow > math.MaxInt64-st.Inflow || e.Outflow > math.MaxInt64-st.Outflow {
				st.RangeExceeded = true
				return st
			}
			st.Entries = append(st.Entries, e)
			st.Inflow += e.Inflow
			st.Outflow += e.Outflow
		}
	}
	return st
}

func (f Filter) matches(e Entry) bool {
	local := e.ConfirmedAt.In(wib)
	return (f.Year == 0 || local.Year() == f.Year) &&
		(f.Month == 0 || int(local.Month()) == f.Month) &&
		(f.Kind == "" || e.Kind == f.Kind) &&
		(f.MemberID == "" || (e.MemberID != nil && *e.MemberID == f.MemberID))
}
