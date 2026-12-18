package dues

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

var ErrRateLocked = errors.New("a rate in force can only change from a future month")

type Rate struct {
	From   Period
	Amount int64
}

type Rates []Rate

func (r Rates) For(p Period) (int64, bool) {
	var in *Rate
	for i := range r {
		if !p.Before(r[i].From) && (in == nil || in.From.Before(r[i].From)) {
			in = &r[i]
		}
	}
	if in == nil {
		return 0, false
	}
	return in.Amount, true
}

func (r Rates) validate() error {
	seen := make(map[Period]bool, len(r))
	for _, e := range r {
		if e.Amount <= 0 {
			return fmt.Errorf("%w: rate amount %d", ErrInvalidInput, e.Amount)
		}
		if seen[e.From] {
			return fmt.Errorf("%w: two rates from %d-%02d", ErrInvalidInput, e.From.Year, e.From.Month)
		}
		seen[e.From] = true
	}
	return nil
}

func (r Rates) Set(from Period, amount int64, current Period) (Rates, error) {
	if amount <= 0 {
		return nil, fmt.Errorf("%w: rate amount %d", ErrInvalidInput, amount)
	}
	if _, inForce := r.For(from); inForce && !current.Before(from) {
		return nil, ErrRateLocked
	}
	next := slices.DeleteFunc(slices.Clone(r), func(e Rate) bool { return e.From == from })
	next = append(next, Rate{from, amount})
	slices.SortFunc(next, func(a, b Rate) int { return cmp.Compare(a.From.index(), b.From.index()) })
	return next, nil
}
