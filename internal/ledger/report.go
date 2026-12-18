package ledger

import (
	"strconv"
	"strings"
	"time"
)

const (
	fileTimeLayout = "2006-01-02 15:04:05"
	reportTitle    = "Fund ledger"
)

// A report column, with its width in PDF points.
type column struct {
	Title  string
	Amount bool
	Width  float64
}

var columns = []column{
	{"Ledger ID", false, 48},
	{"Source ID", false, 72},
	{"Confirmed (WIB)", false, 70},
	{"Date", false, 46},
	{"Kind", false, 38},
	{"Member ID", false, 72},
	{"Member", false, 66},
	{"Description", false, 182},
	{"Inflow (IDR)", true, 54},
	{"Outflow (IDR)", true, 54},
	{"Balance (IDR)", true, 58},
}

// A report cell, numeric whole IDR when Amount is set and literal text otherwise.
type cell struct {
	Text   string
	Amount bool
	Value  int64
	Bold   bool
}

func (c cell) String() string {
	if c.Amount {
		return formatIDR(c.Value)
	}
	return c.Text
}

func (e Entry) cells() []cell {
	return []cell{{Text: e.LedgerID()}, {Text: e.SourceID}, {Text: e.ConfirmedAt.In(wib).Format(fileTimeLayout)}, {Text: e.Date.Format(time.DateOnly)},
		{Text: e.Kind}, {Text: deref(e.MemberID)}, {Text: deref(e.MemberName)}, {Text: e.Description},
		{Amount: true, Value: e.Inflow}, {Amount: true, Value: e.Outflow}, {Amount: true, Value: e.Balance}}
}

type field struct {
	Label string
	Cell  cell
}

func (st Statement) fields() []field {
	return []field{
		{"Currency", cell{Text: Currency}},
		{"Time zone", cell{Text: "WIB (UTC+07:00)"}},
		{"Confirmed before", cell{Text: st.Cutoff.In(wib).Format(fileTimeLayout)}},
		{"Filters", cell{Text: st.Filter.text()}},
		{"Closing balance", cell{Amount: true, Value: st.Closing}},
		{"Filtered inflow", cell{Amount: true, Value: st.Inflow}},
		{"Filtered outflow", cell{Amount: true, Value: st.Outflow}},
	}
}

func (f Filter) text() string {
	var parts []string
	if f.Year != 0 {
		parts = append(parts, "year "+strconv.Itoa(f.Year))
	}
	if f.Month != 0 {
		parts = append(parts, "month "+strconv.Itoa(f.Month))
	}
	if f.Kind != "" {
		parts = append(parts, "kind "+f.Kind)
	}
	if f.MemberID != "" {
		parts = append(parts, "member "+f.MemberID)
	}
	if f.AsOf != "" {
		parts = append(parts, "as of "+f.AsOf)
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// A whole-rupiah amount with thousands separators.
func formatIDR(n int64) string {
	digits := strconv.FormatInt(n, 10)
	sign := ""
	if n < 0 {
		sign, digits = "-", digits[1:]
	}
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return sign + digits
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
