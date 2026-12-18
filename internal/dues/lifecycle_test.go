package dues

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

const monthly = 200_000

func approved(joined Period, at time.Time) Change {
	return Change{Kind: ChangeApproved, Joined: joined, At: at}
}

func corrected(joined Period, at time.Time) Change {
	return Change{Kind: ChangeJoinedCorrected, Joined: joined, At: at}
}

func deactivated(at time.Time) Change { return Change{Kind: ChangeDeactivated, At: at} }

func reactivated(at time.Time) Change { return Change{Kind: ChangeReactivated, At: at} }

func statementAt(t *testing.T, changes []Change, deposits []Deposit, refunds []Refund, month Period, cutoff time.Time) Statement {
	t.Helper()
	m, err := Known(changes, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	return calculate(t, Input{Joined: &m.Joined, Away: m.Away, Rates: Rates{{jan, monthly}}, Deposits: deposits, Refunds: refunds}, month, cutoff)
}

func outstandingByMonth(st Statement) map[Period]int64 {
	out := map[Period]int64{}
	for _, m := range st.Months {
		out[m.Period] = *m.Outstanding
	}
	return out
}

func TestCorrectionToAnEarlierMonthLeavesTheReopenedStatementUnchanged(t *testing.T) {
	changes := []Change{approved(feb, wibTime(time.February, 1, 8, 0, 0)), corrected(jan, wibTime(time.March, 5, 9, 0, 0))}
	deposits := []Deposit{verified(monthly, wibTime(time.February, 10, 9, 0, 0))}

	before := statementAt(t, changes, deposits, nil, feb, DayCutoff(wibTime(time.February, 28, 12, 0, 0)))
	if got := outstandingByMonth(before); !reflect.DeepEqual(got, map[Period]int64{feb: 0}) || *before.Credit != 0 {
		t.Fatalf("february 28 statement = %+v", before)
	}
	after := statementAt(t, changes, deposits, nil, mar, DayCutoff(wibTime(time.March, 5, 12, 0, 0)))
	if got := outstandingByMonth(after); !reflect.DeepEqual(got, map[Period]int64{jan: 0, feb: monthly, mar: monthly}) || *after.Credit != 0 {
		t.Fatalf("march 5 statement = %+v", after)
	}
}

func TestCorrectionToALaterMonthTurnsChargesIntoCredit(t *testing.T) {
	changes := []Change{approved(jan, wibTime(time.January, 2, 8, 0, 0)), corrected(feb, wibTime(time.March, 20, 9, 0, 0))}
	deposits := []Deposit{verified(3*monthly, wibTime(time.March, 10, 9, 0, 0))}

	before := statementAt(t, changes, deposits, nil, mar, DayCutoff(wibTime(time.March, 19, 12, 0, 0)))
	if got := outstandingByMonth(before); !reflect.DeepEqual(got, map[Period]int64{jan: 0, feb: 0, mar: 0}) || *before.Credit != 0 {
		t.Fatalf("before correction = %+v", before)
	}
	after := statementAt(t, changes, deposits, nil, mar, DayCutoff(wibTime(time.March, 20, 12, 0, 0)))
	if got := outstandingByMonth(after); !reflect.DeepEqual(got, map[Period]int64{feb: 0, mar: 0}) || *after.Credit != monthly {
		t.Fatalf("after correction = %+v", after)
	}
}

func TestVerificationWhileInactiveSettlesDuesThroughTheDepartureMonth(t *testing.T) {
	changes := []Change{approved(jan, wibTime(time.January, 2, 8, 0, 0)), deactivated(wibTime(time.February, 10, 9, 0, 0))}
	pendingRemainder := Deposit{Amount: 50_000, Status: DepositPending}
	atDeparture := []Deposit{verified(300_000, wibTime(time.February, 9, 9, 0, 0)), pendingRemainder}
	st := statementAt(t, changes, atDeparture, nil, mar, DayCutoff(wibTime(time.March, 1, 12, 0, 0)))
	if got := outstandingByMonth(st); !reflect.DeepEqual(got, map[Period]int64{jan: 0, feb: 100_000, mar: 0}) || *st.Owed != 100_000 {
		t.Fatalf("at departure = %+v", st)
	}
	verifiedLater := []Deposit{verified(300_000, wibTime(time.February, 9, 9, 0, 0)), verified(50_000, wibTime(time.March, 3, 9, 0, 0))}
	st = statementAt(t, changes, verifiedLater, nil, mar, DayCutoff(wibTime(time.March, 3, 12, 0, 0)))
	if got := outstandingByMonth(st); !reflect.DeepEqual(got, map[Period]int64{jan: 0, feb: 50_000, mar: 0}) || *st.Owed != 50_000 {
		t.Fatalf("after verification = %+v", st)
	}
}

func TestCreditCarriesThroughAbsenceAndIsConsumedOnReturn(t *testing.T) {
	changes := []Change{
		approved(jan, wibTime(time.January, 2, 8, 0, 0)),
		deactivated(wibTime(time.February, 10, 9, 0, 0)),
		reactivated(wibTime(time.April, 12, 9, 0, 0)),
	}
	deposits := []Deposit{verified(2*monthly+250_000, wibTime(time.January, 5, 9, 0, 0))}
	refunds := []Refund{{Amount: 30_000, ConfirmedAt: wibTime(time.March, 15, 9, 0, 0)}}

	march := statementAt(t, changes, deposits, refunds, mar, DayCutoff(wibTime(time.March, 31, 12, 0, 0)))
	if *march.Credit != 220_000 || *march.Owed != 0 {
		t.Fatalf("march = %+v", march)
	}
	april := statementAt(t, changes, deposits, refunds, apr, DayCutoff(wibTime(time.April, 12, 12, 0, 0)))
	if *april.Credit != 20_000 || *april.Owed != 0 {
		t.Fatalf("april = %+v", april)
	}
}

func TestLeavingAndReturningTwiceInOneMonthChargesThatMonthOnce(t *testing.T) {
	changes := []Change{
		approved(jan, wibTime(time.January, 2, 8, 0, 0)),
		deactivated(wibTime(time.April, 3, 9, 0, 0)),
		reactivated(wibTime(time.April, 5, 9, 0, 0)),
		deactivated(wibTime(time.April, 8, 9, 0, 0)),
		reactivated(wibTime(time.April, 20, 9, 0, 0)),
	}
	st := statementAt(t, changes, nil, nil, apr, DayCutoff(wibTime(time.April, 30, 12, 0, 0)))
	if got := outstandingByMonth(st); got[apr] != monthly || *st.Owed != 4*monthly {
		t.Fatalf("statement = %+v", st)
	}
}

func TestMonthsAwayChargeZeroBeforeTheFirstRate(t *testing.T) {
	changes := []Change{
		approved(jan, wibTime(time.January, 2, 8, 0, 0)),
		deactivated(wibTime(time.January, 10, 9, 0, 0)),
		reactivated(wibTime(time.April, 12, 9, 0, 0)),
	}
	m, err := Known(changes, wibTime(time.April, 30, 12, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Joined: &m.Joined, Away: m.Away, Rates: Rates{{apr, monthly}}}
	st := calculate(t, in, apr, wibTime(time.April, 30, 12, 0, 0))
	want := []Month{
		{Period: jan},
		{Period: feb, Charge: rp(0)},
		{Period: mar, Charge: rp(0)},
		{Period: apr, Charge: rp(monthly)},
	}
	if !reflect.DeepEqual(st.Months, want) || st.Owed != nil || st.Credit != nil {
		t.Fatalf("statement = %+v", st)
	}
}

func TestReturnInTheMonthAfterDepartureLeavesNoMonthAway(t *testing.T) {
	changes := []Change{
		approved(jan, wibTime(time.January, 2, 8, 0, 0)),
		deactivated(wibTime(time.February, 10, 9, 0, 0)),
		reactivated(wibTime(time.March, 5, 9, 0, 0)),
	}
	m, err := Known(changes, wibTime(time.March, 31, 12, 0, 0))
	if err != nil || len(m.Away) != 0 {
		t.Fatalf("membership = %+v, error = %v", m, err)
	}
}

func TestDepartureAtMidnightBelongsToTheNewMonth(t *testing.T) {
	changes := []Change{approved(jan, wibTime(time.January, 2, 8, 0, 0)), deactivated(wibTime(time.May, 1, 0, 0, 0))}
	m, err := Known(changes, wibTime(time.June, 1, 0, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	may, jun := Period{2026, time.May}, Period{2026, time.June}
	want := []Span{{From: jun}}
	if !reflect.DeepEqual(m.Away, want) {
		t.Fatalf("away = %+v, want %+v", m.Away, want)
	}
	earlier := []Change{approved(jan, wibTime(time.January, 2, 8, 0, 0)), deactivated(time.Date(2026, time.April, 30, 16, 59, 59, 0, time.UTC))}
	m, err = Known(earlier, wibTime(time.June, 1, 0, 0, 0))
	if err != nil || !reflect.DeepEqual(m.Away, []Span{{From: may}}) {
		t.Fatalf("away = %+v, error = %v", m.Away, err)
	}
}

func TestChangeAtTheCutoffIsExcluded(t *testing.T) {
	cutoff := wibTime(time.May, 1, 0, 0, 0)
	changes := []Change{approved(jan, wibTime(time.January, 2, 8, 0, 0)), corrected(feb, cutoff)}
	m, err := Known(changes, cutoff)
	if err != nil || m.Joined != jan {
		t.Fatalf("membership = %+v, error = %v", m, err)
	}
	m, err = Known(changes, cutoff.Add(time.Nanosecond))
	if err != nil || m.Joined != feb {
		t.Fatalf("membership = %+v, error = %v", m, err)
	}
}

func TestCutoffsBeforeApprovalShowNoMember(t *testing.T) {
	changes := []Change{approved(jan, wibTime(time.March, 5, 9, 0, 0))}
	if _, err := Known(changes, wibTime(time.March, 5, 9, 0, 0)); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("error = %v", err)
	}
	if _, err := Known(nil, wibTime(time.March, 5, 9, 0, 0)); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("error = %v", err)
	}
}

func TestBaselineAssumesContinuousMembershipAndHidesEarlierHistory(t *testing.T) {
	migrated := wibTime(time.March, 10, 9, 0, 0)
	active := []Change{{Kind: ChangeBaseline, Joined: jan, At: migrated}}
	if _, err := Known(active, migrated); !errors.Is(err, ErrHistoryUnavailable) {
		t.Fatalf("at baseline error = %v", err)
	}
	m, err := Known(active, wibTime(time.April, 1, 0, 0, 0))
	if err != nil || m.Joined != jan || len(m.Away) != 0 {
		t.Fatalf("active baseline = %+v, error = %v", m, err)
	}
	inactive := []Change{{Kind: ChangeBaseline, Joined: jan, Inactive: true, At: migrated}}
	m, err = Known(inactive, wibTime(time.June, 1, 0, 0, 0))
	if err != nil || !reflect.DeepEqual(m.Away, []Span{{From: apr}}) {
		t.Fatalf("inactive baseline = %+v, error = %v", m, err)
	}
}

func TestFirstDepartureBoundsTheJoiningMonth(t *testing.T) {
	if _, closed := FirstDeparture([]Change{approved(jan, wibTime(time.January, 2, 8, 0, 0))}); closed {
		t.Fatal("an open first period has no upper bound")
	}
	changes := []Change{
		approved(jan, wibTime(time.January, 2, 8, 0, 0)),
		deactivated(wibTime(time.March, 10, 9, 0, 0)),
		reactivated(wibTime(time.April, 10, 9, 0, 0)),
		deactivated(wibTime(time.May, 10, 9, 0, 0)),
	}
	if p, closed := FirstDeparture(changes); !closed || p != mar {
		t.Fatalf("first departure = %v, %v", p, closed)
	}
	baseline := []Change{{Kind: ChangeBaseline, Joined: jan, Inactive: true, At: wibTime(time.February, 3, 9, 0, 0)}}
	if p, closed := FirstDeparture(baseline); !closed || p != feb {
		t.Fatalf("baseline departure = %v, %v", p, closed)
	}
}

func TestChargeableFollowsTheJoiningDepartureAndReturnMonths(t *testing.T) {
	may := Period{2026, time.May}
	jun := Period{2026, time.June}
	m, err := Known([]Change{
		approved(feb, wibTime(time.February, 2, 8, 0, 0)),
		deactivated(wibTime(time.March, 10, 9, 0, 0)),
		reactivated(wibTime(time.May, 12, 9, 0, 0)),
	}, wibTime(time.June, 30, 0, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		month Period
		want  bool
	}{
		"before joining":     {jan, false},
		"joining month":      {feb, true},
		"departure month":    {mar, true},
		"full month away":    {apr, false},
		"return month":       {may, true},
		"month after return": {jun, true},
	} {
		if got := m.Chargeable(tc.month); got != tc.want {
			t.Errorf("%s (%v): chargeable = %v, want %v", name, tc.month, got, tc.want)
		}
	}
}
