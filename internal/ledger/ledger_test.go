package ledger

import (
	"math"
	"slices"
	"testing"
	"time"
)

func TestBuildFlagsFinancialOverflow(t *testing.T) {
	entries := []Entry{deposit(1, alice, "2026-04-01T10:00:00+07:00", "2026-04-01", math.MaxInt64), deposit(2, alice, "2026-04-02T10:00:00+07:00", "2026-04-02", 1)}
	st := Build(entries, at("2026-04-03T00:00:00+07:00"), Filter{})
	if !st.RangeExceeded {
		t.Fatalf("overflow statement = %+v", st)
	}
}

const (
	alice = "00000000-0000-4000-8000-000000000001"
	bob   = "00000000-0000-4000-8000-000000000002"
)

func at(value string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		panic(err)
	}
	return t
}

func day(value string) time.Time {
	t, err := time.Parse(time.DateOnly, value)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr(s string) *string { return &s }

func deposit(seq int64, member, confirmed, paid string, amount int64) Entry {
	return Entry{Seq: seq, SourceID: "deposit-source", ConfirmedAt: at(confirmed), Date: day(paid), Kind: KindDeposit,
		MemberID: ptr(member), MemberName: ptr("Member " + member[len(member)-1:]), Description: "Deposit", Inflow: amount}
}

func expense(seq int64, confirmed, spent string, amount int64) Entry {
	return Entry{Seq: seq, SourceID: "expense-source", ConfirmedAt: at(confirmed), Date: day(spent), Kind: KindExpense, Description: "Expense", Outflow: amount}
}

func refund(seq int64, member, confirmed, paid string, amount int64) Entry {
	return Entry{Seq: seq, SourceID: "refund-source", ConfirmedAt: at(confirmed), Date: day(paid), Kind: KindRefund,
		MemberID: ptr(member), MemberName: ptr("Member " + member[len(member)-1:]), Description: "Refund", Outflow: amount}
}

// The April example of the specification, in whole IDR and out of order.
func aprilExample() []Entry {
	return []Entry{
		refund(1, alice, "2026-04-04T10:00:00+07:00", "2026-04-04", 50000),
		deposit(2, bob, "2026-04-03T10:00:00+07:00", "2026-04-03", 120000),
		expense(1, "2026-04-02T10:00:00+07:00", "2026-04-02", 80000),
		deposit(1, alice, "2026-04-01T10:00:00+07:00", "2026-03-31", 300000),
	}
}

func balances(entries []Entry) []int64 {
	var out []int64
	for _, e := range entries {
		out = append(out, e.Balance)
	}
	return out
}

func TestBuildRunsTheBalanceOverTheWholeFund(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-05T00:00:00+07:00"), Filter{})
	if got := balances(st.Entries); !slices.Equal(got, []int64{300000, 220000, 340000, 290000}) {
		t.Fatalf("balances %v", got)
	}
	if st.Closing != 290000 || st.Inflow != 420000 || st.Outflow != 130000 {
		t.Fatalf("closing %d inflow %d outflow %d", st.Closing, st.Inflow, st.Outflow)
	}
}

func TestMemberFilterKeepsTheFullFundBalance(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-05T00:00:00+07:00"), Filter{Year: 2026, Month: 4, MemberID: alice})
	if len(st.Entries) != 2 || st.Entries[0].Kind != KindDeposit || st.Entries[1].Kind != KindRefund {
		t.Fatalf("entries %+v", st.Entries)
	}
	if got := balances(st.Entries); !slices.Equal(got, []int64{300000, 290000}) {
		t.Fatalf("balances %v", got)
	}
	if st.Inflow != 300000 || st.Outflow != 50000 || st.Closing != 290000 {
		t.Fatalf("inflow %d outflow %d closing %d", st.Inflow, st.Outflow, st.Closing)
	}
}

func TestCutoffIsAppliedBeforeSumming(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-04T00:00:00+07:00"), Filter{})
	if st.Closing != 340000 || len(st.Entries) != 3 {
		t.Fatalf("closing %d entries %d", st.Closing, len(st.Entries))
	}
}

func TestCutoffExcludesTheInstantItself(t *testing.T) {
	entries := []Entry{
		deposit(1, alice, "2026-04-30T23:59:59.999999+07:00", "2026-04-30", 100),
		deposit(2, alice, "2026-05-01T00:00:00+07:00", "2026-05-01", 200),
	}
	st := Build(entries, at("2026-05-01T00:00:00+07:00"), Filter{})
	if len(st.Entries) != 1 || st.Closing != 100 {
		t.Fatalf("entries %d closing %d", len(st.Entries), st.Closing)
	}
}

func TestMonthFollowsTheConfirmationDateInWIB(t *testing.T) {
	entries := []Entry{
		deposit(1, alice, "2026-03-31T16:59:59Z", "2026-03-31", 1),
		deposit(2, alice, "2026-03-31T17:00:00Z", "2026-03-30", 10),
		deposit(3, alice, "2026-04-30T16:59:59Z", "2026-05-01", 100),
		deposit(4, alice, "2026-04-30T17:00:00Z", "2026-04-30", 1000),
	}
	cutoff := at("2026-06-01T00:00:00+07:00")
	april := Build(entries, cutoff, Filter{Year: 2026, Month: 4})
	if april.Inflow != 110 || len(april.Entries) != 2 {
		t.Fatalf("april inflow %d entries %d", april.Inflow, len(april.Entries))
	}
	if march := Build(entries, cutoff, Filter{Year: 2026, Month: 3}); march.Inflow != 1 {
		t.Fatalf("march inflow %d", march.Inflow)
	}
	if year := Build(entries, cutoff, Filter{Year: 2026}); year.Inflow != 1111 {
		t.Fatalf("year inflow %d", year.Inflow)
	}
	if other := Build(entries, cutoff, Filter{Year: 2025}); len(other.Entries) != 0 || other.Closing != 1111 {
		t.Fatalf("2025 entries %d closing %d", len(other.Entries), other.Closing)
	}
}

func TestKindFilterSelectsOneKind(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-05T00:00:00+07:00"), Filter{Kind: KindExpense})
	if len(st.Entries) != 1 || st.Entries[0].Kind != KindExpense || st.Inflow != 0 || st.Outflow != 80000 || st.Closing != 290000 {
		t.Fatalf("%+v", st)
	}
}

func TestMemberFilterExcludesExpenses(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-05T00:00:00+07:00"), Filter{MemberID: bob})
	if len(st.Entries) != 1 || st.Entries[0].Balance != 340000 {
		t.Fatalf("%+v", st.Entries)
	}
}

func TestEqualInstantsOrderInflowsFirstThenBySequence(t *testing.T) {
	const instant = "2026-04-01T10:00:00+07:00"
	entries := []Entry{
		expense(1, instant, "2026-04-01", 50),
		deposit(7, alice, instant, "2026-04-01", 40),
		deposit(5, bob, instant, "2026-04-01", 60),
	}
	st := Build(entries, at("2026-04-02T00:00:00+07:00"), Filter{})
	var ids []string
	for _, e := range st.Entries {
		ids = append(ids, e.LedgerID())
	}
	if !slices.Equal(ids, []string{"inflow-5", "inflow-7", "outflow-1"}) {
		t.Fatalf("order %v", ids)
	}
	if got := balances(st.Entries); !slices.Equal(got, []int64{60, 100, 50}) {
		t.Fatalf("balances %v", got)
	}
}

func TestEmptySelectionKeepsTheClosingBalance(t *testing.T) {
	st := Build(aprilExample(), at("2026-04-05T00:00:00+07:00"), Filter{Year: 2025})
	if st.Entries == nil || len(st.Entries) != 0 || st.Inflow != 0 || st.Outflow != 0 || st.Closing != 290000 {
		t.Fatalf("%+v", st)
	}
	if none := Build(nil, at("2026-04-05T00:00:00+07:00"), Filter{}); none.Entries == nil || none.Closing != 0 {
		t.Fatalf("%+v", none)
	}
}

func TestBuildLeavesItsInputUntouched(t *testing.T) {
	entries := aprilExample()
	Build(entries, at("2026-04-05T00:00:00+07:00"), Filter{})
	if entries[0].Kind != KindRefund || entries[0].Balance != 0 {
		t.Fatalf("input changed: %+v", entries[0])
	}
}
