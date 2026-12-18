package dues

import (
	"testing"
	"time"
)

func TestParsePeriodAcceptsOnlyFourDigitYearAndTwoDigitMonth(t *testing.T) {
	got, err := ParsePeriod("2026-03")
	if err != nil || got != (Period{2026, time.March}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, raw := range []string{"", "2026-3", "2026-13", "2026-00", "26-03", "2026-03-01", "march", " 2026-03"} {
		if _, err := ParsePeriod(raw); err == nil {
			t.Errorf("ParsePeriod(%q) accepted an invalid month", raw)
		}
	}
}

func TestPeriodStringAndDateRoundTrip(t *testing.T) {
	p := Period{2026, time.March}
	if p.String() != "2026-03" {
		t.Fatalf("String = %q", p.String())
	}
	if want := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC); !p.Date().Equal(want) {
		t.Fatalf("Date = %v", p.Date())
	}
}

func TestParseDayReturnsWIBMidnightAndRejectsOtherShapes(t *testing.T) {
	got, err := ParseDay("2026-04-30")
	if err != nil || !got.Equal(wibTime(time.April, 30, 0, 0, 0)) {
		t.Fatalf("got %v, %v", got, err)
	}
	if next := DayCutoff(got); !next.Equal(wibTime(time.May, 1, 0, 0, 0)) {
		t.Fatalf("cutoff = %v", next)
	}
	for _, raw := range []string{"", "2026-04", "2026-4-30", "2026-04-31", "30-04-2026", "2026-04-30T00:00:00Z"} {
		if _, err := ParseDay(raw); err == nil {
			t.Errorf("ParseDay(%q) accepted an invalid day", raw)
		}
	}
}

func TestDayOfMonthFollowsWIB(t *testing.T) {
	if got := DayOfMonth(time.Date(2026, time.April, 24, 17, 0, 0, 0, time.UTC)); got != 25 {
		t.Fatalf("day = %d, want 25", got)
	}
}
