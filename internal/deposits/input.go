package deposits

import (
	"crypto/sha256"
	"fmt"
	"mime/multipart"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/proof"
)

const (
	minAmount     = 1_000
	maxAmount     = 100_000_000
	maxNote       = 500
	maxBackdating = 400
)

var (
	jakarta       = time.FixedZone("WIB", 7*60*60)
	amountPattern = regexp.MustCompile(`^[0-9]{1,15}$`)
)

type Submission struct {
	Amount      int64
	Method      string
	PaymentDate time.Time
	Note        *string
	Proof       *proof.File
	ProofDirect bool
}

type Approval struct {
	PaymentDate time.Time
	Proof       *proof.File
}

// A digest of the normalized fields and the proof content.
func (s Submission) digest() [sha256.Size]byte {
	note := ""
	if s.Note != nil {
		note = "1:" + *s.Note
	}
	evidence := "none"
	switch {
	case s.Proof != nil:
		evidence = fmt.Sprintf("file:%x", s.Proof.Digest)
	case s.ProofDirect:
		evidence = "direct"
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%d\n%s\n%s\n%s\n%s", s.Amount, s.Method, s.PaymentDate.Format(time.DateOnly), note, evidence)))
}

func isElectronic(method string) bool { return method == MethodBankTransfer || method == MethodEWallet }

func parseSubmission(form *multipart.Form) (Submission, error) {
	if err := formdata.OnlyFields(form, "amount", "method", "payment_date", "note", "proof_sent_directly"); err != nil {
		return Submission{}, err
	}
	var s Submission
	amount, err := formdata.Field(form, "amount")
	if err != nil {
		return Submission{}, err
	}
	if !amountPattern.MatchString(amount) {
		return Submission{}, invalid("amount must be a whole number of rupiah.")
	}
	if s.Amount, err = strconv.ParseInt(amount, 10, 64); err != nil || s.Amount < minAmount || s.Amount > maxAmount {
		return Submission{}, invalid("amount must be from 1,000 through 100,000,000 rupiah.")
	}
	if s.Method, err = formdata.Field(form, "method"); err != nil {
		return Submission{}, err
	}
	if !slices.Contains([]string{MethodBankTransfer, MethodCash, MethodEWallet}, s.Method) {
		return Submission{}, invalid("method must be bank_transfer, cash or e_wallet.")
	}
	date, err := formdata.Field(form, "payment_date")
	if err != nil {
		return Submission{}, err
	}
	if s.PaymentDate, err = parseDay(date); err != nil {
		return Submission{}, err
	}
	note, err := formdata.OptionalField(form, "note")
	if err != nil {
		return Submission{}, err
	}
	if note = strings.TrimSpace(note); note != "" {
		if !formdata.ValidText(note) || utf8.RuneCountInString(note) > maxNote {
			return Submission{}, invalid("note must be at most 500 characters of valid text.")
		}
		s.Note = &note
	}
	direct, err := formdata.OptionalField(form, "proof_sent_directly")
	if err != nil {
		return Submission{}, err
	}
	switch direct {
	case "":
	case "true":
		s.ProofDirect = true
	default:
		return Submission{}, invalid("proof_sent_directly must be true when present.")
	}
	if s.Proof, err = formdata.ReadProof(form); err != nil {
		return Submission{}, err
	}
	switch {
	case s.ProofDirect && s.Proof != nil:
		return Submission{}, invalid("proof must be either a file or sent directly, not both.")
	case s.ProofDirect && !isElectronic(s.Method):
		return Submission{}, invalid("proof_sent_directly applies to bank_transfer and e_wallet only.")
	case isElectronic(s.Method) && s.Proof == nil && !s.ProofDirect:
		return Submission{}, invalid("proof or proof_sent_directly is required for an electronic method.")
	}
	return s, nil
}

func parseApproval(form *multipart.Form) (Approval, error) {
	if err := formdata.OnlyFields(form, "payment_date"); err != nil {
		return Approval{}, err
	}
	value, err := formdata.Field(form, "payment_date")
	if err != nil {
		return Approval{}, err
	}
	a := Approval{}
	if a.PaymentDate, err = parseDay(value); err != nil {
		return Approval{}, err
	}
	a.Proof, err = formdata.ReadProof(form)
	return a, err
}

// The confirmed date and proof are checked against the stored Deposit.
func (d Deposit) checkApproval(a Approval) error {
	if err := checkDateWindow(a.PaymentDate, d.SubmittedAt); err != nil {
		return err
	}
	switch {
	case a.Proof != nil && d.ProofStatus == ProofAttached:
		return invalid("proof is already attached and cannot be replaced.")
	case a.Proof == nil && isElectronic(d.Method) && d.ProofStatus != ProofAttached:
		return invalid("proof must be attached before an electronic deposit is verified.")
	}
	return nil
}

func parseDay(value string) (time.Time, error) { return formdata.ParseDay("payment_date", value) }

func (s Submission) checkWindow(now time.Time) error { return checkDateWindow(s.PaymentDate, now) }

// A date is allowed from 400 days before to 1 day after the WIB day of the anchor.
func checkDateWindow(date, anchor time.Time) error {
	local := anchor.In(jakarta)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if date.Before(today.AddDate(0, 0, -maxBackdating)) || date.After(today.AddDate(0, 0, 1)) {
		return invalid("payment_date must be from 400 days before to 1 day after the reference day.")
	}
	return nil
}

func parseReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if n := utf8.RuneCountInString(reason); n < 3 || n > 500 || !formdata.ValidText(reason) {
		return "", invalid("reason must be 3 to 500 characters of valid text.")
	}
	return reason, nil
}
