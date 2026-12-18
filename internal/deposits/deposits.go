package deposits

import (
	"errors"
	"time"

	"github.com/yeremi777/fund-storage/internal/formdata"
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

type InvalidError = formdata.InvalidError

var invalid = formdata.Invalid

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
