package outflows

import (
	"errors"
	"time"

	"github.com/yeremi777/fund-storage/internal/formdata"
)

const (
	CategoryTransportation = "transportation"
	CategoryAccommodation  = "accommodation"
	CategoryFood           = "food"
	CategoryTickets        = "attraction_tickets"
	CategoryAdministration = "administration"
	CategoryOther          = "other"
)

var Categories = []string{CategoryTransportation, CategoryAccommodation, CategoryFood, CategoryTickets, CategoryAdministration, CategoryOther}

var (
	ErrNotFound            = errors.New("not found")
	ErrNotApproved         = errors.New("registration is not approved")
	ErrCreditUnavailable   = errors.New("credit is unavailable until every dues rate is known")
	ErrInsufficientCredit  = errors.New("refund exceeds the available credit")
	ErrInsufficientBalance = errors.New("amount exceeds the balance")
	ErrIdempotencyConflict = errors.New("idempotency key was used with different input")
)

type InvalidError = formdata.InvalidError

var invalid = formdata.Invalid

type Expense struct {
	ID          string
	Amount      int64
	Category    string
	Recipient   string
	Description string
	ExpenseDate time.Time
	HasProof    bool
	ConfirmedAt time.Time
}

type Refund struct {
	ID          string
	MemberID    string
	Amount      int64
	RefundDate  time.Time
	ConfirmedAt time.Time
}
