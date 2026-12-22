package dues

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

type DepositStatus string

const (
	DepositPending  DepositStatus = "pending"
	DepositVerified DepositStatus = "verified"
	DepositRejected DepositStatus = "rejected"
)

var ErrInvalidInput = errors.New("invalid dues input")
var ErrFinancialRange = errors.New("financial result exceeds int64 range")

func AddMoney(a, b int64) (int64, error) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, ErrFinancialRange
	}
	return a + b, nil
}

type Deposit struct {
	Amount     int64
	Status     DepositStatus
	VerifiedAt time.Time
}

type Refund struct {
	Amount      int64
	ConfirmedAt time.Time
}

type Input struct {
	Joined   *Period
	Away     []Span
	Rates    Rates
	Deposits []Deposit
	Refunds  []Refund
}

type Month struct {
	Period      Period
	Charge      *int64
	Settled     *int64
	Outstanding *int64
}

type Statement struct {
	Months []Month
	Owed   *int64
	Credit *int64
}

func Calculate(in Input, month Period, cutoff time.Time) (Statement, error) {
	if err := in.Rates.validate(); err != nil {
		return Statement{}, err
	}
	funds, err := in.fundsBefore(cutoff)
	if err != nil {
		return Statement{}, err
	}
	var st Statement
	var owed int64
	rateMissing := false
	if in.Joined != nil {
		for p := *in.Joined; !month.Before(p); p = p.Next() {
			m := Month{Period: p}
			charge, ok := in.Rates.For(p)
			if in.away(p) {
				charge, ok = 0, true
			}
			if ok {
				m.Charge = &charge
			} else {
				rateMissing = true
			}
			if !rateMissing {
				settled := min(funds, charge)
				funds -= settled
				outstanding := charge - settled
				m.Settled, m.Outstanding = &settled, &outstanding
				owed, err = AddMoney(owed, outstanding)
				if err != nil {
					return Statement{}, err
				}
			}
			st.Months = append(st.Months, m)
		}
	}
	if !rateMissing {
		st.Owed, st.Credit = &owed, &funds
	}
	return st, nil
}

func (in Input) away(p Period) bool {
	return slices.ContainsFunc(in.Away, func(s Span) bool { return s.contains(p) })
}

func (m Month) RateMissing() bool { return m.Charge == nil }

func (in Input) fundsBefore(cutoff time.Time) (int64, error) {
	var funds int64
	for _, d := range in.Deposits {
		if d.Amount <= 0 {
			return 0, fmt.Errorf("%w: deposit amount %d", ErrInvalidInput, d.Amount)
		}
		switch d.Status {
		case DepositVerified:
			if d.VerifiedAt.IsZero() {
				return 0, fmt.Errorf("%w: verified deposit has no verification time", ErrInvalidInput)
			}
			if d.VerifiedAt.Before(cutoff) {
				var err error
				funds, err = AddMoney(funds, d.Amount)
				if err != nil {
					return 0, err
				}
			}
		case DepositPending, DepositRejected:
		default:
			return 0, fmt.Errorf("%w: deposit status %q", ErrInvalidInput, d.Status)
		}
	}
	for _, r := range in.Refunds {
		if r.Amount <= 0 {
			return 0, fmt.Errorf("%w: refund amount %d", ErrInvalidInput, r.Amount)
		}
		if r.ConfirmedAt.IsZero() {
			return 0, fmt.Errorf("%w: refund has no confirmation time", ErrInvalidInput)
		}
		if r.ConfirmedAt.Before(cutoff) {
			funds -= r.Amount
		}
	}
	if funds < 0 {
		return 0, fmt.Errorf("%w: refunds exceed verified deposits", ErrInvalidInput)
	}
	return funds, nil
}
