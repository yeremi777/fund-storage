package dues

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestCalculateRejectsMoneyOverflow(t *testing.T) {
	cutoff := wibTime(time.February, 28, 12, 0, 0)
	for name, in := range map[string]Input{
		"dues across months": {Joined: &jan, Rates: Rates{{jan, math.MaxInt64}}},
		"verified deposits":  {Joined: &jan, Rates: Rates{{jan, 1}}, Deposits: []Deposit{verified(math.MaxInt64, cutoff.Add(-2*time.Hour)), verified(1, cutoff.Add(-time.Hour))}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Calculate(in, feb, cutoff); !errors.Is(err, ErrFinancialRange) {
				t.Fatalf("range error = %v", err)
			}
		})
	}
}

var (
	jan = Period{2026, time.January}
	feb = Period{2026, time.February}
	mar = Period{2026, time.March}
	apr = Period{2026, time.April}
)

func rp(v int64) *int64 { return &v }

func wibTime(month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(2026, month, day, hour, minute, second, 0, wib)
}

func verified(amount int64, at time.Time) Deposit {
	return Deposit{Amount: amount, Status: DepositVerified, VerifiedAt: at}
}

func calculate(t *testing.T, in Input, month Period, cutoff time.Time) Statement {
	t.Helper()
	st, err := Calculate(in, month, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestChargesStartAtJoiningMonthAndFollowRateHistory(t *testing.T) {
	in := Input{Joined: &jan, Rates: Rates{{jan, 100}, {mar, 120}}}
	st := calculate(t, in, mar, wibTime(time.March, 1, 0, 0, 0))
	want := []Month{
		{Period: jan, Charge: rp(100), Settled: rp(0), Outstanding: rp(100)},
		{Period: feb, Charge: rp(100), Settled: rp(0), Outstanding: rp(100)},
		{Period: mar, Charge: rp(120), Settled: rp(0), Outstanding: rp(120)},
	}
	if !reflect.DeepEqual(st.Months, want) || *st.Owed != 320 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func TestNothingIsOwedBeforeJoiningMonth(t *testing.T) {
	in := Input{Joined: &mar, Rates: Rates{{jan, 100}}}
	st := calculate(t, in, feb, wibTime(time.February, 28, 12, 0, 0))
	if len(st.Months) != 0 || *st.Owed != 0 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func TestAdminAndPendingRegistrationAccrueNoDues(t *testing.T) {
	st := calculate(t, Input{Rates: Rates{{jan, 100}}}, mar, wibTime(time.March, 1, 0, 0, 0))
	if len(st.Months) != 0 || *st.Owed != 0 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func settledMonth(p Period, charge, settled int64) Month {
	return Month{Period: p, Charge: rp(charge), Settled: rp(settled), Outstanding: rp(charge - settled)}
}

func TestAcceptanceExample(t *testing.T) {
	rates := Rates{{jan, 100}, {mar, 120}}
	pending150 := Deposit{Amount: 150, Status: DepositPending}
	verified150 := verified(150, wibTime(time.February, 10, 9, 0, 0))
	verified130 := verified(130, wibTime(time.February, 20, 9, 0, 0))
	refund30 := Refund{Amount: 30, ConfirmedAt: wibTime(time.February, 25, 9, 0, 0)}

	tests := []struct {
		name     string
		in       Input
		month    Period
		cutoff   time.Time
		months   []Month
		credit   int64
		outstand int64
	}{
		{
			name:   "january ends with no deposit",
			in:     Input{Joined: &jan, Rates: rates},
			month:  jan,
			cutoff: wibTime(time.February, 1, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 0)}, outstand: 100,
		},
		{
			name:   "a pending deposit settles nothing",
			in:     Input{Joined: &jan, Rates: rates, Deposits: []Deposit{pending150}},
			month:  feb,
			cutoff: wibTime(time.February, 2, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 0), settledMonth(feb, 100, 0)}, outstand: 200,
		},
		{
			name:   "verified deposit settles the oldest month first",
			in:     Input{Joined: &jan, Rates: rates, Deposits: []Deposit{verified150}},
			month:  feb,
			cutoff: wibTime(time.February, 11, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 100), settledMonth(feb, 100, 50)}, outstand: 50,
		},
		{
			name:   "a second deposit leaves credit",
			in:     Input{Joined: &jan, Rates: rates, Deposits: []Deposit{verified150, verified130}},
			month:  feb,
			cutoff: wibTime(time.February, 21, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 100), settledMonth(feb, 100, 100)}, credit: 80,
		},
		{
			name:   "a refund reduces credit",
			in:     Input{Joined: &jan, Rates: rates, Deposits: []Deposit{verified150, verified130}, Refunds: []Refund{refund30}},
			month:  feb,
			cutoff: wibTime(time.February, 26, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 100), settledMonth(feb, 100, 100)}, credit: 50,
		},
		{
			name:   "credit settles the next month at its new rate",
			in:     Input{Joined: &jan, Rates: rates, Deposits: []Deposit{verified150, verified130}, Refunds: []Refund{refund30}},
			month:  mar,
			cutoff: wibTime(time.March, 1, 0, 0, 0),
			months: []Month{settledMonth(jan, 100, 100), settledMonth(feb, 100, 100), settledMonth(mar, 120, 50)}, outstand: 70,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := calculate(t, tc.in, tc.month, tc.cutoff)
			if !reflect.DeepEqual(st.Months, tc.months) || *st.Owed != tc.outstand || *st.Credit != tc.credit {
				t.Fatalf("statement = %+v", st)
			}
		})
	}
}

func TestRejectedAndPendingDepositsContributeZero(t *testing.T) {
	in := Input{Joined: &jan, Rates: Rates{{jan, 100}}, Deposits: []Deposit{
		{Amount: 500, Status: DepositRejected},
		{Amount: 500, Status: DepositPending},
		verified(40, wibTime(time.January, 5, 9, 0, 0)),
	}}
	st := calculate(t, in, jan, wibTime(time.February, 1, 0, 0, 0))
	if !reflect.DeepEqual(st.Months, []Month{settledMonth(jan, 100, 40)}) || *st.Owed != 60 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func TestCalculateRejectsInvalidInput(t *testing.T) {
	rates := Rates{{jan, 100}}
	cutoff := wibTime(time.February, 1, 0, 0, 0)
	at := wibTime(time.January, 5, 9, 0, 0)
	for name, in := range map[string]Input{
		"zero deposit":                  {Joined: &jan, Rates: rates, Deposits: []Deposit{verified(0, at)}},
		"negative refund":               {Joined: &jan, Rates: rates, Refunds: []Refund{{Amount: -1, ConfirmedAt: at}}},
		"refund above deposits":         {Joined: &jan, Rates: rates, Deposits: []Deposit{verified(10, at)}, Refunds: []Refund{{Amount: 11, ConfirmedAt: at}}},
		"unknown status":                {Joined: &jan, Rates: rates, Deposits: []Deposit{{Amount: 10, Status: "paid"}}},
		"verified without a time":       {Joined: &jan, Rates: rates, Deposits: []Deposit{{Amount: 10, Status: DepositVerified}}},
		"refund without a time":         {Joined: &jan, Rates: rates, Deposits: []Deposit{verified(10, at)}, Refunds: []Refund{{Amount: 5}}},
		"negative rate":                 {Joined: &jan, Rates: Rates{{jan, -100}}, Deposits: []Deposit{verified(10, at)}},
		"zero rate":                     {Joined: &jan, Rates: Rates{{jan, 0}}},
		"two rates from the same month": {Joined: &jan, Rates: Rates{{jan, 100}, {jan, 120}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Calculate(in, jan, cutoff); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestRefundIsCountedOnlyBeforeTheCutoff(t *testing.T) {
	cutoff := wibTime(time.February, 1, 0, 0, 0)
	for name, tc := range map[string]struct {
		confirmedAt time.Time
		wantCredit  int64
	}{
		"one second before midnight": {wibTime(time.January, 31, 23, 59, 59), 85},
		"exactly at midnight":        {cutoff, 90},
	} {
		t.Run(name, func(t *testing.T) {
			in := Input{
				Joined:   &jan,
				Rates:    Rates{{jan, 10}},
				Deposits: []Deposit{verified(100, wibTime(time.January, 5, 9, 0, 0))},
				Refunds:  []Refund{{Amount: 5, ConfirmedAt: tc.confirmedAt}},
			}
			if st := calculate(t, in, jan, cutoff); *st.Credit != tc.wantCredit {
				t.Fatalf("credit = %d, want %d", *st.Credit, tc.wantCredit)
			}
		})
	}
}

func TestMonthsRunAcrossTheYearBoundary(t *testing.T) {
	dec2026 := Period{2026, time.December}
	in := Input{
		Joined:   &dec2026,
		Rates:    Rates{{dec2026, 100}},
		Deposits: []Deposit{verified(150, wibTime(time.December, 10, 9, 0, 0))},
	}
	st := calculate(t, in, Period{2027, time.February}, time.Date(2027, time.March, 1, 0, 0, 0, 0, wib))
	want := []Month{
		settledMonth(dec2026, 100, 100),
		settledMonth(Period{2027, time.January}, 100, 50),
		settledMonth(Period{2027, time.February}, 100, 0),
	}
	if !reflect.DeepEqual(st.Months, want) || *st.Owed != 150 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func TestMissingRatesWithholdSettlementOwedAndCredit(t *testing.T) {
	deposits := []Deposit{verified(250, wibTime(time.February, 10, 9, 0, 0))}
	cutoff := wibTime(time.March, 1, 0, 0, 0)

	st := calculate(t, Input{Joined: &jan, Rates: Rates{{mar, 120}}, Deposits: deposits}, mar, cutoff)
	want := []Month{{Period: jan}, {Period: feb}, {Period: mar, Charge: rp(120)}}
	if !reflect.DeepEqual(st.Months, want) || st.Owed != nil || st.Credit != nil {
		t.Fatalf("statement = %+v", st)
	}
	if !st.Months[0].RateMissing() || !st.Months[1].RateMissing() || st.Months[2].RateMissing() {
		t.Fatalf("rate missing flags = %+v", st.Months)
	}

	filled := calculate(t, Input{Joined: &jan, Rates: Rates{{jan, 100}, {mar, 120}}, Deposits: deposits}, mar, cutoff)
	wantFilled := []Month{settledMonth(jan, 100, 100), settledMonth(feb, 100, 100), settledMonth(mar, 120, 50)}
	if !reflect.DeepEqual(filled.Months, wantFilled) || *filled.Owed != 70 || *filled.Credit != 0 {
		t.Fatalf("statement = %+v", filled)
	}
}

func statementOfDay(t *testing.T, in Input, day time.Time) Statement {
	t.Helper()
	return calculate(t, in, PeriodOf(day), DayCutoff(day))
}

func TestPeriodAndCutoffFollowWIB(t *testing.T) {
	lastUTCMoment := time.Date(2026, time.April, 30, 17, 0, 0, 0, time.UTC)
	if got, want := PeriodOf(lastUTCMoment), (Period{2026, time.May}); got != want {
		t.Fatalf("period = %v, want %v", got, want)
	}
	if got, want := DayCutoff(lastUTCMoment), wibTime(time.May, 2, 0, 0, 0); !got.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", got, want)
	}
	if got, want := DayCutoff(wibTime(time.April, 30, 23, 59, 59)), wibTime(time.May, 1, 0, 0, 0); !got.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", got, want)
	}
	if got, want := DayCutoff(wibTime(time.December, 31, 12, 0, 0)), time.Date(2027, time.January, 1, 0, 0, 0, 0, wib); !got.Equal(want) {
		t.Fatalf("cutoff = %v, want %v", got, want)
	}
}

func TestDailyStatementIncludesConfirmationsBeforeLocalMidnight(t *testing.T) {
	april30 := wibTime(time.April, 30, 12, 0, 0)
	for name, tc := range map[string]struct {
		verifiedAt time.Time
		wantApril  int64
	}{
		"one second before midnight": {wibTime(time.April, 30, 23, 59, 59), 0},
		"exactly at midnight":        {wibTime(time.May, 1, 0, 0, 0), 100},
		"five minutes after":         {wibTime(time.May, 1, 0, 5, 0), 100},
	} {
		t.Run(name, func(t *testing.T) {
			joined := apr
			in := Input{Joined: &joined, Rates: Rates{{apr, 100}}, Deposits: []Deposit{verified(100, tc.verifiedAt)}}
			if got := *statementOfDay(t, in, april30).Months[0].Outstanding; got != tc.wantApril {
				t.Fatalf("april outstanding on april 30 = %d, want %d", got, tc.wantApril)
			}
		})
	}

	joined := apr
	in := Input{Joined: &joined, Rates: Rates{{apr, 100}, {Period{2026, time.May}, 100}}, Deposits: []Deposit{verified(100, wibTime(time.May, 1, 0, 5, 0))}}
	may1 := statementOfDay(t, in, wibTime(time.May, 1, 8, 0, 0))
	if got := *may1.Months[0].Outstanding; got != 0 {
		t.Fatalf("april outstanding on may 1 = %d", got)
	}
	if got := *may1.Months[1].Outstanding; got != 100 {
		t.Fatalf("may outstanding on may 1 = %d", got)
	}
}

func TestRefundConfirmedAfterTheCutoffLeavesEarlierStatementUnchanged(t *testing.T) {
	in := Input{
		Joined:   &mar,
		Rates:    Rates{{mar, 100}},
		Deposits: []Deposit{verified(150000, wibTime(time.March, 10, 9, 0, 0))},
		Refunds:  []Refund{{Amount: 50000, ConfirmedAt: wibTime(time.April, 2, 9, 0, 0)}},
	}
	march31 := statementOfDay(t, in, wibTime(time.March, 31, 12, 0, 0))
	if *march31.Credit != 149900 {
		t.Fatalf("march 31 credit = %d", *march31.Credit)
	}
	april2 := statementOfDay(t, in, wibTime(time.April, 2, 12, 0, 0))
	if *april2.Credit != 99800 {
		t.Fatalf("april 2 credit = %d", *april2.Credit)
	}
}

func TestWithdrawalConsumesOnlyRecordedCredit(t *testing.T) {
	at := wibTime(time.January, 10, 12, 0, 0)
	in := Input{
		Joined: &jan, Rates: Rates{{jan, 200}},
		Deposits:    []Deposit{verified(300, at)},
		Withdrawals: []Withdrawal{{Amount: 250, CreditAmount: 100, ConfirmedAt: at.Add(time.Hour)}},
	}
	st := calculate(t, in, jan, at.Add(2*time.Hour))
	if *st.Owed != 0 || *st.Credit != 0 || *st.Months[0].Settled != 200 {
		t.Fatalf("statement = %+v", st)
	}
	st = calculate(t, in, feb, wibTime(time.February, 1, 12, 0, 0))
	if *st.Owed != 200 || *st.Credit != 0 {
		t.Fatalf("statement = %+v", st)
	}
}

func TestWithdrawnPrincipalCannotBecomeCreditAfterJoiningCorrection(t *testing.T) {
	received := wibTime(time.February, 10, 12, 0, 0)
	payout := received.Add(time.Hour)
	in := Input{Joined: &feb, Rates: Rates{{jan, 200}}, Deposits: []Deposit{verified(400, received)},
		Withdrawals: []Withdrawal{{Amount: 400, CreditAmount: 0, ConfirmedAt: payout}}}
	st := calculate(t, in, feb, payout.Add(time.Hour))
	if *st.Credit != 0 || *st.Owed != 0 {
		t.Fatalf("credit=%d owed=%d", *st.Credit, *st.Owed)
	}
	st = calculate(t, in, mar, wibTime(time.March, 1, 12, 0, 0))
	if *st.Credit != 0 || *st.Owed != 200 {
		t.Fatalf("credit=%d owed=%d", *st.Credit, *st.Owed)
	}
}
