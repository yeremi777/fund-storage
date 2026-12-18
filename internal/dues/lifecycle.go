package dues

import (
	"errors"
	"slices"
	"time"
)

type ChangeKind string

const (
	ChangeApproved        ChangeKind = "approved"
	ChangeJoinedCorrected ChangeKind = "joined_corrected"
	ChangeDeactivated     ChangeKind = "deactivated"
	ChangeReactivated     ChangeKind = "reactivated"
	ChangeBaseline        ChangeKind = "baseline"
)

var (
	ErrNotApproved        = errors.New("no approved member at the cutoff")
	ErrHistoryUnavailable = errors.New("lifecycle history is unavailable before the baseline")
)

// A recorded membership change; Joined is set for approvals, corrections and baselines, Inactive for baselines of an inactive Member.
type Change struct {
	Kind     ChangeKind
	At       time.Time
	Joined   Period
	Inactive bool
}

// A run of full months without Dues; a nil To is open-ended.
type Span struct {
	From Period
	To   *Period
}

func (s Span) contains(p Period) bool {
	return !p.Before(s.From) && (s.To == nil || !s.To.Before(p))
}

type Membership struct {
	Joined Period
	Away   []Span
}

// A month is chargeable unless it is before joining or a full month away.
func (m Membership) Chargeable(p Period) bool {
	return !p.Before(m.Joined) && !slices.ContainsFunc(m.Away, func(s Span) bool { return s.contains(p) })
}

// The membership known at cutoff, replayed from the changes in sequence order.
func Known(changes []Change, cutoff time.Time) (Membership, error) {
	var m Membership
	var departed *Period
	approved := false
	for _, c := range changes {
		if !c.At.Before(cutoff) {
			continue
		}
		switch c.Kind {
		case ChangeApproved, ChangeBaseline:
			m.Joined, approved = c.Joined, true
			if c.Kind == ChangeBaseline && c.Inactive {
				p := PeriodOf(c.At)
				departed = &p
			}
		case ChangeJoinedCorrected:
			m.Joined = c.Joined
		case ChangeDeactivated:
			if departed == nil {
				p := PeriodOf(c.At)
				departed = &p
			}
		case ChangeReactivated:
			if departed != nil {
				m.Away = appendAway(m.Away, *departed, PeriodOf(c.At))
				departed = nil
			}
		}
	}
	if !approved {
		if len(changes) > 0 && changes[0].Kind == ChangeBaseline {
			return Membership{}, ErrHistoryUnavailable
		}
		return Membership{}, ErrNotApproved
	}
	if departed != nil {
		m.Away = append(m.Away, Span{From: departed.Next()})
	}
	return m, nil
}

func appendAway(away []Span, departed, returned Period) []Span {
	from, to := departed.Next(), returned.Prev()
	if to.Before(from) {
		return away
	}
	return append(away, Span{From: from, To: &to})
}

// The month the first active period closed in, when it has closed.
func FirstDeparture(changes []Change) (Period, bool) {
	for _, c := range changes {
		if c.Kind == ChangeDeactivated || (c.Kind == ChangeBaseline && c.Inactive) {
			return PeriodOf(c.At), true
		}
	}
	return Period{}, false
}
