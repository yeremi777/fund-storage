package outflows

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/dues"
	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/proof"
)

const (
	maxExpenseAmount = 1_000_000_000
	maxTextLength    = 200
)

var amountPattern = regexp.MustCompile(`^[0-9]{1,15}$`)

type ExpenseInput struct {
	VerificationNote *string
	Amount           int64
	Category         string
	Recipient        string
	Description      string
	Date             time.Time
	Proof            *proof.File
}

type RefundInput struct {
	VerificationNote *string
	Proof            *proof.File
	MemberID         string
	Amount           int64
	Date             time.Time
}

type refundRequest struct {
	VerificationNote *string         `json:"verification_note"`
	MemberID         *string         `json:"member_id"`
	Amount           json.RawMessage `json:"amount"`
	RefundDate       *string         `json:"refund_date"`
}

// A digest of the normalized fields and the proof content.
func (e ExpenseInput) digest() [sha256.Size]byte {
	evidence := "none"
	if e.Proof != nil {
		evidence = fmt.Sprintf("file:%x", e.Proof.Digest)
	}
	if e.VerificationNote != nil {
		evidence += fmt.Sprintf("\nnote:%q", *e.VerificationNote)
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%d\n%q\n%q\n%q\n%s\n%s", e.Amount, e.Category, e.Recipient, e.Description, e.Date.Format(time.DateOnly), evidence)))
}

func (r RefundInput) digest() [sha256.Size]byte {
	value := fmt.Sprintf("%s\n%d\n%s", r.MemberID, r.Amount, r.Date.Format(time.DateOnly))
	if r.Proof != nil {
		value += fmt.Sprintf("\nfile:%x", r.Proof.Digest)
	}
	if r.VerificationNote != nil {
		value += fmt.Sprintf("\nnote:%q", *r.VerificationNote)
	}
	return sha256.Sum256([]byte(value))
}

func parseExpense(form *multipart.Form) (ExpenseInput, error) {
	if err := formdata.OnlyFields(form, "amount", "category", "recipient", "description", "expense_date", "verification_note"); err != nil {
		return ExpenseInput{}, err
	}
	var e ExpenseInput
	amount, err := formdata.Field(form, "amount")
	if err != nil {
		return ExpenseInput{}, err
	}
	if e.Amount, err = parseAmount(amount, maxExpenseAmount); err != nil {
		return ExpenseInput{}, err
	}
	if e.Category, err = formdata.Field(form, "category"); err != nil {
		return ExpenseInput{}, err
	}
	if !slices.Contains(Categories, e.Category) {
		return ExpenseInput{}, invalid("category must be " + strings.Join(Categories, ", ") + ".")
	}
	if e.Recipient, err = text(form, "recipient"); err != nil {
		return ExpenseInput{}, err
	}
	if e.Description, err = text(form, "description"); err != nil {
		return ExpenseInput{}, err
	}
	date, err := formdata.Field(form, "expense_date")
	if err != nil {
		return ExpenseInput{}, err
	}
	if e.Date, err = formdata.ParseDay("expense_date", date); err != nil {
		return ExpenseInput{}, err
	}
	e.Proof, err = formdata.ReadProof(form)
	if err != nil {
		return e, err
	}
	e.VerificationNote, err = formdata.VerificationNote(form)
	return e, err
}

func parseRefund(req refundRequest) (RefundInput, error) {
	var r RefundInput
	if req.MemberID == nil || !formdata.IsUUID(*req.MemberID) {
		return RefundInput{}, invalid("member_id must be a UUID.")
	}
	r.MemberID = strings.ToLower(*req.MemberID)
	var err error
	if r.Amount, err = parseAmount(string(req.Amount), 0); err != nil {
		return RefundInput{}, err
	}
	if req.RefundDate == nil {
		return RefundInput{}, invalid("refund_date is required.")
	}
	r.Date, err = formdata.ParseDay("refund_date", *req.RefundDate)
	if err != nil {
		return r, err
	}
	r.VerificationNote, err = formdata.ValidateVerificationNote(req.VerificationNote)
	return r, err
}

// A zero max leaves the amount bounded only by its digit count.
func parseAmount(value string, max int64) (int64, error) {
	if !amountPattern.MatchString(value) {
		return 0, invalid("amount must be a whole number of rupiah.")
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil || amount < 1 || (max > 0 && amount > max) {
		if max > 0 {
			return 0, invalid(fmt.Sprintf("amount must be from 1 through %d rupiah.", max))
		}
		return 0, invalid("amount must be a positive whole number of rupiah.")
	}
	return amount, nil
}

func text(form *multipart.Form, name string) (string, error) {
	value, err := formdata.Field(form, name)
	if err != nil {
		return "", err
	}
	if n := utf8.RuneCountInString(value); n < 1 || n > maxTextLength || !formdata.ValidText(value) {
		return "", invalid(name + " must be 1 to 200 characters of valid text.")
	}
	return value, nil
}

// A date is allowed through tomorrow in Asia/Jakarta.
func checkDate(date, now time.Time) error {
	year, month, day := dues.DayCutoff(now).Date()
	if date.After(time.Date(year, month, day, 0, 0, 0, 0, time.UTC)) {
		return invalid("date must not be after tomorrow.")
	}
	return nil
}
