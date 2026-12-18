package dues

import "time"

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
