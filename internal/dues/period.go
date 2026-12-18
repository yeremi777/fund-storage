package dues

import (
	"fmt"
	"time"
)

var wib = time.FixedZone("WIB", 7*60*60)

type Period struct {
	Year  int
	Month time.Month
}

func PeriodOf(t time.Time) Period {
	t = t.In(wib)
	return Period{t.Year(), t.Month()}
}

func (p Period) Next() Period {
	if p.Month == time.December {
		return Period{p.Year + 1, time.January}
	}
	return Period{p.Year, p.Month + 1}
}

func (p Period) Prev() Period {
	if p.Month == time.January {
		return Period{p.Year - 1, time.December}
	}
	return Period{p.Year, p.Month - 1}
}

func (p Period) Before(q Period) bool { return p.index() < q.index() }

func (p Period) index() int { return p.Year*12 + int(p.Month) }

func DayCutoff(t time.Time) time.Time {
	t = t.In(wib)
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, wib)
}

func ParsePeriod(s string) (Period, error) {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return Period{}, err
	}
	return Period{t.Year(), t.Month()}, nil
}

func (p Period) String() string { return fmt.Sprintf("%04d-%02d", p.Year, int(p.Month)) }

// The first day of the month at UTC midnight, as a date value.
func (p Period) Date() time.Time { return time.Date(p.Year, p.Month, 1, 0, 0, 0, 0, time.UTC) }

// The WIB midnight that starts the given calendar day.
func ParseDay(s string) (time.Time, error) {
	return time.ParseInLocation(time.DateOnly, s, wib)
}

func DayOfMonth(t time.Time) int { return t.In(wib).Day() }
