package deposits

import (
	"errors"
	"time"
)

const (
	MethodBankTransfer = "bank_transfer"
	MethodCash         = "cash"
	MethodEWallet      = "e_wallet"

	StatusPending  = "pending"
	StatusVerified = "verified"
	StatusRejected = "rejected"

	ProofNone     = "none"
	ProofAttached = "attached"
	ProofAwaiting = "awaiting_attachment"
)

var (
	ErrNotFound            = errors.New("deposit not found")
	ErrAlreadyReviewed     = errors.New("deposit is already reviewed")
	ErrIdempotencyConflict = errors.New("idempotency key was used with different input")
)

// A request value that failed validation.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

func invalid(message string) error { return &InvalidError{Message: message} }

type Deposit struct {
	ID                   string
	MemberID             string
	Amount               int64
	Method               string
	PaymentDate          time.Time
	Note                 *string
	Status               string
	ProofStatus          string
	SubmittedAt          time.Time
	ConfirmedPaymentDate *time.Time
	ReviewerID           *string
	ReviewedAt           *time.Time
	RejectionReason      *string
}
