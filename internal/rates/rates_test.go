package rates

import (
	"errors"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/dues"
)

var (
	jan = dues.Period{Year: 2026, Month: time.January}
	feb = dues.Period{Year: 2026, Month: time.February}
	mar = dues.Period{Year: 2026, Month: time.March}
	jun = dues.Period{Year: 2026, Month: time.June}
)

func TestDecideTreatsTheSameValueForTheSameMonthAsAReplay(t *testing.T) {
	schedule := []Entry{{Seq: 1, From: jan, Amount: 100}}
	for name, current := range map[string]dues.Period{"past month": mar, "current month": jan} {
		t.Run(name, func(t *testing.T) {
			d, err := decide(schedule, jan, 100, current)
			if err != nil || d.write || d.existing == nil || d.existing.Seq != 1 {
				t.Fatalf("decision = %+v, error = %v", d, err)
			}
		})
	}
}

func TestDecideRefusesToChangeAMonthAlreadyCovered(t *testing.T) {
	schedule := []Entry{{From: jan, Amount: 100}}
	for name, from := range map[string]dues.Period{"entry month": jan, "month inside the rate": feb, "current month": mar} {
		t.Run(name, func(t *testing.T) {
			if _, err := decide(schedule, from, 120, mar); !errors.Is(err, dues.ErrRateLocked) {
				t.Fatalf("error = %v, want ErrRateLocked", err)
			}
		})
	}
}

func TestDecideAllowsFillingMonthsWithoutARate(t *testing.T) {
	schedule := []Entry{{From: mar, Amount: 120}}
	d, err := decide(schedule, jan, 100, mar)
	if err != nil || !d.write || d.existing != nil {
		t.Fatalf("decision = %+v, error = %v", d, err)
	}
	if d, err = decide(nil, jan, 100, mar); err != nil || !d.write {
		t.Fatalf("empty schedule: decision = %+v, error = %v", d, err)
	}
}

func TestDecideAllowsSchedulingAndReplacingAFutureRate(t *testing.T) {
	schedule := []Entry{{From: jan, Amount: 100}, {Seq: 2, From: jun, Amount: 150}}
	d, err := decide(schedule, jun, 160, mar)
	if err != nil || !d.write || d.existing == nil || d.existing.Amount != 150 {
		t.Fatalf("replace: decision = %+v, error = %v", d, err)
	}
	d, err = decide(schedule, dues.Period{Year: 2026, Month: time.September}, 170, mar)
	if err != nil || !d.write || d.existing != nil {
		t.Fatalf("schedule: decision = %+v, error = %v", d, err)
	}
}

func TestDecideRejectsAnAmountThatIsNotPositive(t *testing.T) {
	if _, err := decide(nil, jun, 0, mar); !errors.Is(err, dues.ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}
