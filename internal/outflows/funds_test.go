package outflows

import (
	"errors"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/dues"
)

var december = dues.Period{Year: 2026, Month: time.December}

// A Member who joined in December with Rp180,000 verified against Rp100,000 Dues holds Rp80,000 Credit.
func creditEighty() dues.Input {
	return dues.Input{
		Joined:   &december,
		Rates:    dues.Rates{{From: december, Amount: 100_000}},
		Deposits: []dues.Deposit{{Amount: 180_000, Status: dues.DepositVerified, VerifiedAt: testNow.Add(-time.Hour)}},
	}
}

func TestAuthorizeRefund(t *testing.T) {
	withoutRates := creditEighty()
	withoutRates.Rates = nil
	gapBeforeFirstRate := creditEighty()
	gapBeforeFirstRate.Rates = dues.Rates{{From: dues.Period{Year: 2027, Month: time.January}, Amount: 100_000}}
	refunded := creditEighty()
	refunded.Refunds = []dues.Refund{{Amount: 30_000, ConfirmedAt: testNow.Add(-time.Minute)}}
	pendingOnly := creditEighty()
	pendingOnly.Deposits = []dues.Deposit{{Amount: 180_000, Status: dues.DepositPending}}

	for name, tc := range map[string]struct {
		in      dues.Input
		balance int64
		amount  int64
		want    error
	}{
		"within credit and balance":        {creditEighty(), 100_000, 60_000, nil},
		"the whole credit":                 {creditEighty(), 100_000, 80_000, nil},
		"one rupiah over the credit":       {creditEighty(), 100_000, 80_001, ErrInsufficientCredit},
		"balance equals the amount":        {creditEighty(), 60_000, 60_000, nil},
		"balance one short":                {creditEighty(), 59_999, 60_000, ErrInsufficientBalance},
		"credit is checked before balance": {creditEighty(), 10, 90_000, ErrInsufficientCredit},
		"missing rate withholds credit":    {withoutRates, 1_000_000, 1, ErrCreditUnavailable},
		"gap before the first rate":        {gapBeforeFirstRate, 1_000_000, 1, ErrCreditUnavailable},
		"earlier refund lowers credit":     {refunded, 100_000, 50_001, ErrInsufficientCredit},
		"earlier refund leaves the rest":   {refunded, 100_000, 50_000, nil},
		"pending deposit is no credit":     {pendingOnly, 100_000, 1, ErrInsufficientCredit},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := dues.Calculate(tc.in, dues.PeriodOf(testNow), testNow)
			if err != nil {
				t.Fatal(err)
			}
			if got := authorizeRefund(st, tc.balance, tc.amount); !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckBalanceAllowsEquality(t *testing.T) {
	for name, tc := range map[string]struct {
		balance, amount int64
		want            error
	}{
		"ample":      {100_000, 70_000, nil},
		"equal":      {70_000, 70_000, nil},
		"one short":  {69_999, 70_000, ErrInsufficientBalance},
		"empty fund": {0, 1, ErrInsufficientBalance},
	} {
		t.Run(name, func(t *testing.T) {
			if got := checkBalance(tc.balance, tc.amount); !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
