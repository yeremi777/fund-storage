package status

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/dues"
)

var (
	wib = time.FixedZone("WIB", 7*60*60)
	jan = dues.Period{Year: 2026, Month: time.January}
	feb = dues.Period{Year: 2026, Month: time.February}
	mar = dues.Period{Year: 2026, Month: time.March}
	apr = dues.Period{Year: 2026, Month: time.April}
	may = dues.Period{Year: 2026, Month: time.May}
)

func at(month time.Month, day, hour, minute int) time.Time {
	return time.Date(2026, month, day, hour, minute, 0, 0, wib)
}

func rp(v int64) *int64 { return &v }
func yes(v bool) *bool  { return &v }

func approved(joined dues.Period, when time.Time) dues.Change {
	return dues.Change{Kind: dues.ChangeApproved, At: when, Joined: joined}
}

func verified(amount int64, when time.Time) dues.Deposit {
	return dues.Deposit{Amount: amount, Status: dues.DepositVerified, VerifiedAt: when}
}

func rate(from dues.Period, amount int64, recorded time.Time) RateRecord {
	return RateRecord{Rate: dues.Rate{From: from, Amount: amount}, RecordedAt: recorded}
}

func member(id string, changes []dues.Change, deposits ...dues.Deposit) Member {
	return Member{ID: id, Name: "Member " + id, Changes: changes, Deposits: deposits}
}

func only(t *testing.T, rows []Row) Row {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	return rows[0]
}

func aprilMember(deposits ...dues.Deposit) Snapshot {
	return Snapshot{
		Members:   []Member{member("m1", []dues.Change{approved(apr, at(time.April, 1, 0, 1))}, deposits...)},
		Rates:     []RateRecord{rate(apr, 200000, at(time.March, 1, 9, 0))},
		Reminders: []ReminderRecord{{Day: 25, At: at(time.March, 2, 9, 0)}},
	}
}

func mustCompute(t *testing.T, s Snapshot, period dues.Period, cutoff, day time.Time) []Row {
	t.Helper()
	rows, err := Compute(s, period, cutoff, day)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func current(t *testing.T, s Snapshot, period dues.Period, instant time.Time) []Row {
	t.Helper()
	return mustCompute(t, s, period, instant, instant)
}

func pending(amount int64) dues.Deposit {
	return dues.Deposit{Amount: amount, Status: dues.DepositPending}
}

func TestAprilExamplePendingAmountLeavesTheReminderOn(t *testing.T) {
	snapshot := aprilMember(verified(50000, at(time.April, 20, 10, 0)), pending(150000))
	row := only(t, current(t, snapshot, apr, at(time.April, 25, 12, 0)))
	want := Row{MemberID: "m1", Name: "Member m1", Period: apr, Charge: rp(200000), Settled: rp(50000), Outstanding: rp(150000), Status: Partial, Reminder: yes(true)}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row = %+v, want %+v", row, want)
	}
}

func TestAprilExampleRejectingTheSecondDepositChangesNothing(t *testing.T) {
	snapshot := aprilMember(verified(50000, at(time.April, 20, 10, 0)), dues.Deposit{Amount: 150000, Status: dues.DepositRejected})
	row := only(t, current(t, snapshot, apr, at(time.April, 25, 12, 0)))
	if row.Status != Partial || *row.Outstanding != 150000 || !*row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestAprilExampleVerifyingTheSecondDepositSettlesTheMonth(t *testing.T) {
	snapshot := aprilMember(verified(50000, at(time.April, 20, 10, 0)), verified(150000, at(time.April, 24, 10, 0)))
	row := only(t, current(t, snapshot, apr, at(time.April, 25, 12, 0)))
	if row.Status != Paid || *row.Outstanding != 0 || *row.Settled != 200000 || *row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestARefundConfirmedBeforeTheCutoffReducesTheSettledAmount(t *testing.T) {
	snapshot := aprilMember(verified(300000, at(time.April, 20, 10, 0)))
	snapshot.Members[0].Refunds = []dues.Refund{{Amount: 150000, ConfirmedAt: at(time.April, 22, 10, 0)}}
	row := only(t, current(t, snapshot, apr, at(time.April, 25, 12, 0)))
	if row.Status != Partial || *row.Settled != 150000 || *row.Outstanding != 50000 {
		t.Fatalf("row = %+v", row)
	}
}

func TestReminderStartsOnTheConfiguredDayOfTheCurrentMonth(t *testing.T) {
	snapshot := aprilMember()
	for name, tc := range map[string]struct {
		cutoff time.Time
		want   bool
	}{
		"day before":               {at(time.April, 24, 23, 59), false},
		"configured day":           {at(time.April, 25, 0, 0), true},
		"after the configured day": {at(time.April, 30, 12, 0), true},
	} {
		t.Run(name, func(t *testing.T) {
			row := only(t, current(t, snapshot, apr, tc.cutoff))
			if *row.Reminder != tc.want || row.Status != Unpaid {
				t.Fatalf("row = %+v", row)
			}
		})
	}
}

func TestAnEarlierUnpaidMonthAlwaysCarriesTheReminder(t *testing.T) {
	snapshot := aprilMember()
	row := only(t, current(t, snapshot, apr, at(time.May, 2, 9, 0)))
	if row.Status != Unpaid || !*row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestAnEarlierMonthIsPaidWithoutAReminder(t *testing.T) {
	snapshot := aprilMember(verified(200000, at(time.April, 3, 9, 0)))
	row := only(t, current(t, snapshot, apr, at(time.May, 2, 9, 0)))
	if row.Status != Paid || *row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestADepositVerifiedAfterMidnightMissesTheEarlierDailyStatement(t *testing.T) {
	snapshot := aprilMember(verified(200000, at(time.May, 1, 0, 5)))
	asOf, _ := dues.ParseDay("2026-04-30")
	closed := only(t, mustCompute(t, snapshot, apr, dues.DayCutoff(asOf), asOf))
	if closed.Status != Unpaid || *closed.Outstanding != 200000 || !*closed.Reminder {
		t.Fatalf("April 30 statement = %+v", closed)
	}
	reopened := only(t, current(t, snapshot, apr, at(time.May, 1, 0, 6)))
	if reopened.Status != Paid {
		t.Fatalf("current statement = %+v", reopened)
	}
}

func TestReminderDayIsTheOneKnownAtTheCutoff(t *testing.T) {
	snapshot := aprilMember()
	snapshot.Reminders = append(snapshot.Reminders, ReminderRecord{Day: 10, At: at(time.April, 20, 9, 0)})
	if row := only(t, current(t, snapshot, apr, at(time.April, 15, 12, 0))); *row.Reminder {
		t.Fatalf("April 15 uses the old day 25: %+v", row)
	}
	if row := only(t, current(t, snapshot, apr, at(time.April, 21, 12, 0))); !*row.Reminder {
		t.Fatalf("April 21 uses the new day 10: %+v", row)
	}
}

func TestReminderDayDefaultsToTheFirstWhenNoSettingsAreStored(t *testing.T) {
	snapshot := aprilMember()
	snapshot.Reminders = nil
	if row := only(t, current(t, snapshot, apr, at(time.April, 1, 9, 0))); !*row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestRateMissingMonthHasNoChargeAndNoReminder(t *testing.T) {
	snapshot := Snapshot{Members: []Member{member("m1", []dues.Change{approved(jan, at(time.January, 1, 0, 1))})}}
	row := only(t, current(t, snapshot, jan, at(time.April, 10, 9, 0)))
	want := Row{MemberID: "m1", Name: "Member m1", Period: jan, Status: RateMissing}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row = %+v", row)
	}
}

func TestMonthAfterAGapKnowsItsChargeButNotItsSettlement(t *testing.T) {
	snapshot := Snapshot{
		Members: []Member{member("m1", []dues.Change{approved(jan, at(time.January, 1, 0, 1))}, verified(250, at(time.March, 5, 9, 0)))},
		Rates:   []RateRecord{rate(mar, 120, at(time.February, 20, 9, 0))},
	}
	row := only(t, current(t, snapshot, mar, at(time.April, 10, 9, 0)))
	want := Row{MemberID: "m1", Name: "Member m1", Period: mar, Charge: rp(120), Status: SettlementUnknown}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row = %+v", row)
	}
	snapshot.Rates = append(snapshot.Rates, rate(jan, 100, at(time.April, 9, 9, 0)))
	row = only(t, current(t, snapshot, mar, at(time.April, 10, 9, 0)))
	if row.Status != Partial || *row.Outstanding != 70 || *row.Settled != 50 {
		t.Fatalf("after the gap is filled: %+v", row)
	}
}

func TestARateRecordedAfterTheCutoffIsNotKnownToAnEarlierStatement(t *testing.T) {
	snapshot := Snapshot{
		Members: []Member{member("m1", []dues.Change{approved(jan, at(time.January, 1, 0, 1))})},
		Rates:   []RateRecord{rate(jan, 100, at(time.February, 10, 9, 0))},
	}
	if row := only(t, current(t, snapshot, jan, at(time.February, 1, 0, 0))); row.Status != RateMissing {
		t.Fatalf("row = %+v", row)
	}
	if row := only(t, current(t, snapshot, jan, at(time.February, 11, 0, 0))); row.Status != Unpaid {
		t.Fatalf("row = %+v", row)
	}
}

func TestAReplacedFutureRateUsesTheEntryRecordedBeforeTheCutoff(t *testing.T) {
	snapshot := Snapshot{
		Members: []Member{member("m1", []dues.Change{approved(jan, at(time.January, 1, 0, 1))})},
		Rates: []RateRecord{
			rate(jan, 100, at(time.January, 1, 9, 0)),
			rate(jun(), 150, at(time.January, 5, 9, 0)),
			rate(jun(), 160, at(time.March, 5, 9, 0)),
		},
	}
	june := jun()
	if row := only(t, current(t, snapshot, june, at(time.June, 20, 9, 0))); *row.Charge != 160 {
		t.Fatalf("current charge = %d", *row.Charge)
	}
	asOf, _ := dues.ParseDay("2026-03-01")
	if row := only(t, mustCompute(t, snapshot, jan, dues.DayCutoff(asOf), asOf)); *row.Charge != 100 {
		t.Fatalf("january = %+v", row)
	}
}

func jun() dues.Period { return dues.Period{Year: 2026, Month: time.June} }

func TestHistoricalCorrectionLeavesTheReopenedStatementUnchanged(t *testing.T) {
	changes := []dues.Change{
		approved(feb, at(time.February, 1, 9, 0)),
		{Kind: dues.ChangeJoinedCorrected, At: at(time.March, 5, 9, 0), Joined: jan},
	}
	snapshot := Snapshot{
		Members: []Member{member("m1", changes, verified(200000, at(time.February, 10, 9, 0)))},
		Rates:   []RateRecord{rate(jan, 200000, at(time.January, 1, 8, 0))},
	}
	asOf, _ := dues.ParseDay("2026-02-28")
	feb28 := only(t, mustCompute(t, snapshot, feb, dues.DayCutoff(asOf), asOf))
	if feb28.Status != Paid || *feb28.Outstanding != 0 {
		t.Fatalf("February 28 statement = %+v", feb28)
	}
	now := only(t, current(t, snapshot, feb, at(time.March, 6, 9, 0)))
	if now.Status != Unpaid || *now.Outstanding != 200000 {
		t.Fatalf("current statement = %+v", now)
	}
}

func TestMembersAreOrderedByIDAndOmittedBeforeApprovalOrJoiningMonth(t *testing.T) {
	snapshot := Snapshot{
		Members: []Member{
			member("m3", []dues.Change{approved(apr, at(time.April, 1, 0, 1))}),
			member("m2", []dues.Change{approved(may, at(time.April, 28, 9, 0))}),
			member("m1", []dues.Change{approved(jan, at(time.April, 5, 9, 0))}),
			member("m0", []dues.Change{approved(jan, at(time.May, 2, 9, 0))}),
			member("m4", nil),
		},
		Rates: []RateRecord{rate(jan, 100, at(time.January, 1, 8, 0))},
	}
	rows := current(t, snapshot, apr, at(time.April, 30, 12, 0))
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.MemberID)
	}
	if want := []string{"m1", "m3"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestAMemberIsOmittedFromEachCompleteMonthAway(t *testing.T) {
	changes := []dues.Change{
		approved(jan, at(time.January, 1, 0, 1)),
		{Kind: dues.ChangeDeactivated, At: at(time.February, 10, 9, 0)},
		{Kind: dues.ChangeReactivated, At: at(time.April, 12, 9, 0)},
	}
	snapshot := Snapshot{
		Members: []Member{member("m1", changes, verified(300, at(time.January, 5, 9, 0)))},
		Rates:   []RateRecord{rate(jan, 100, at(time.January, 1, 8, 0))},
	}
	now := at(time.May, 20, 9, 0)
	if rows := current(t, snapshot, mar, now); len(rows) != 0 {
		t.Fatalf("complete month away = %+v", rows)
	}
	for name, period := range map[string]dues.Period{"departure month": feb, "return month": apr} {
		if row := only(t, current(t, snapshot, period, now)); *row.Charge != 100 {
			t.Fatalf("%s = %+v", name, row)
		}
	}
}

func TestAMemberWhoLeftStaysOutOfEveryLaterMonth(t *testing.T) {
	changes := []dues.Change{
		approved(jan, at(time.January, 1, 0, 1)),
		{Kind: dues.ChangeDeactivated, At: at(time.February, 10, 9, 0)},
	}
	snapshot := Snapshot{
		Members: []Member{member("m1", changes)},
		Rates:   []RateRecord{rate(jan, 100, at(time.January, 1, 8, 0))},
	}
	if rows := current(t, snapshot, apr, at(time.April, 28, 9, 0)); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAnInactiveMembersArrearsStayVisible(t *testing.T) {
	changes := []dues.Change{
		approved(jan, at(time.January, 1, 0, 1)),
		{Kind: dues.ChangeDeactivated, At: at(time.February, 10, 9, 0)},
	}
	snapshot := Snapshot{
		Members: []Member{member("m1", changes, verified(100, at(time.January, 5, 9, 0)))},
		Rates:   []RateRecord{rate(jan, 100, at(time.January, 1, 8, 0))},
	}
	row := only(t, current(t, snapshot, feb, at(time.April, 28, 9, 0)))
	if row.Status != Unpaid || *row.Outstanding != 100 || !*row.Reminder {
		t.Fatalf("row = %+v", row)
	}
}

func TestLegacyMemberBeforeTheBaselineHasNoHistory(t *testing.T) {
	baseline := dues.Change{Kind: dues.ChangeBaseline, At: at(time.April, 1, 9, 0), Joined: jan}
	snapshot := Snapshot{Members: []Member{member("m1", []dues.Change{baseline})}, Rates: []RateRecord{rate(jan, 100, at(time.January, 1, 8, 0))}}
	row := only(t, current(t, snapshot, feb, at(time.March, 10, 9, 0)))
	want := Row{MemberID: "m1", Name: "Member m1", Period: feb, Status: HistoryUnavailable}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row = %+v", row)
	}
	if row := only(t, current(t, snapshot, feb, at(time.April, 10, 9, 0))); row.Status == HistoryUnavailable {
		t.Fatalf("after the baseline: %+v", row)
	}
}

func TestInvalidFinancialInputIsAnErrorNotAHiddenRow(t *testing.T) {
	snapshot := aprilMember(dues.Deposit{Amount: 0, Status: dues.DepositVerified, VerifiedAt: at(time.April, 2, 9, 0)})
	if _, err := Compute(snapshot, apr, at(time.April, 30, 9, 0), at(time.April, 30, 9, 0)); !errors.Is(err, dues.ErrInvalidInput) {
		t.Fatalf("error = %v", err)
	}
}
