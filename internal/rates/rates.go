package rates

import (
	"time"

	"github.com/yeremi777/fund-storage/internal/dues"
)

// The rate in force from a month until the next entry, as recorded.
type Entry struct {
	Seq        int64
	From       dues.Period
	Amount     int64
	RecordedAt time.Time
}

type decision struct {
	write    bool
	existing *Entry
}

// A write is skipped when the month already holds the same amount; existing is the entry the write replaces.
func decide(schedule []Entry, from dues.Period, amount int64, current dues.Period) (decision, error) {
	rates := make(dues.Rates, 0, len(schedule))
	var existing *Entry
	for i, e := range schedule {
		rates = append(rates, dues.Rate{From: e.From, Amount: e.Amount})
		if e.From == from {
			existing = &schedule[i]
		}
	}
	if existing != nil && existing.Amount == amount {
		return decision{existing: existing}, nil
	}
	if _, err := rates.Set(from, amount, current); err != nil {
		return decision{}, err
	}
	return decision{write: true, existing: existing}, nil
}
