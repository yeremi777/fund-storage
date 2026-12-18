package outflows

import "github.com/yeremi777/fund-storage/internal/dues"

// A Refund needs known Credit that covers it, then a Balance that covers it.
func authorizeRefund(st dues.Statement, balance, amount int64) error {
	switch {
	case st.Credit == nil:
		return ErrCreditUnavailable
	case amount > *st.Credit:
		return ErrInsufficientCredit
	}
	return checkBalance(balance, amount)
}

func checkBalance(balance, amount int64) error {
	if amount > balance {
		return ErrInsufficientBalance
	}
	return nil
}
