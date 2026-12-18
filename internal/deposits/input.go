package deposits

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"mime/multipart"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/proof"
)

const (
	minAmount     = 1_000
	maxAmount     = 100_000_000
	maxNote       = 500
	maxBackdating = 400
	proofField    = "proof"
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
	if err := onlyFields(form, "amount", "method", "payment_date", "note", "proof_sent_directly"); err != nil {
		return Submission{}, err
	}
	var s Submission
	amount, err := field(form, "amount")
	if err != nil {
		return Submission{}, err
	}
	if !amountPattern.MatchString(amount) {
		return Submission{}, invalid("amount must be a whole number of rupiah.")
	}
	if s.Amount, err = strconv.ParseInt(amount, 10, 64); err != nil || s.Amount < minAmount || s.Amount > maxAmount {
		return Submission{}, invalid("amount must be from 1,000 through 100,000,000 rupiah.")
	}
	if s.Method, err = field(form, "method"); err != nil {
		return Submission{}, err
	}
	if !slices.Contains([]string{MethodBankTransfer, MethodCash, MethodEWallet}, s.Method) {
		return Submission{}, invalid("method must be bank_transfer, cash or e_wallet.")
	}
	date, err := field(form, "payment_date")
	if err != nil {
		return Submission{}, err
	}
	if s.PaymentDate, err = parseDay(date); err != nil {
		return Submission{}, err
	}
	note, err := optionalField(form, "note")
	if err != nil {
		return Submission{}, err
	}
	if note = strings.TrimSpace(note); note != "" {
		if !validText(note) || utf8.RuneCountInString(note) > maxNote {
			return Submission{}, invalid("note must be at most 500 characters of valid text.")
		}
		s.Note = &note
	}
	direct, err := optionalField(form, "proof_sent_directly")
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
	if s.Proof, err = readProof(form); err != nil {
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
	if err := onlyFields(form, "payment_date"); err != nil {
		return Approval{}, err
	}
	value, err := field(form, "payment_date")
	if err != nil {
		return Approval{}, err
	}
	a := Approval{}
	if a.PaymentDate, err = parseDay(value); err != nil {
		return Approval{}, err
	}
	a.Proof, err = readProof(form)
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

func parseDay(value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return time.Time{}, invalid("payment_date must be a date as YYYY-MM-DD.")
	}
	return date, nil
}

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
	if n := utf8.RuneCountInString(reason); n < 3 || n > 500 || !validText(reason) {
		return "", invalid("reason must be 3 to 500 characters of valid text.")
	}
	return reason, nil
}

// Text must be valid UTF-8 without NUL, which PostgreSQL cannot store.
func validText(text string) bool { return utf8.ValidString(text) && !strings.ContainsRune(text, 0) }

func onlyFields(form *multipart.Form, allowed ...string) error {
	allowedAll := append([]string{proofField}, allowed...)
	for name := range form.Value {
		if !slices.Contains(allowedAll, name) {
			return invalid(fmt.Sprintf("%s is not accepted.", name))
		}
	}
	for name := range form.File {
		if name != proofField {
			return invalid(fmt.Sprintf("%s is not accepted.", name))
		}
	}
	return nil
}

func field(form *multipart.Form, name string) (string, error) {
	values := form.Value[name]
	if len(values) != 1 {
		return "", invalid(name + " is required exactly once.")
	}
	return strings.TrimSpace(values[0]), nil
}

func optionalField(form *multipart.Form, name string) (string, error) {
	values := form.Value[name]
	if len(values) > 1 {
		return "", invalid(name + " is accepted at most once.")
	}
	if len(values) == 0 {
		return "", nil
	}
	return values[0], nil
}

func readProof(form *multipart.Form) (*proof.File, error) {
	headers := form.File[proofField]
	if len(headers) == 0 {
		return nil, nil
	}
	if len(headers) > 1 {
		return nil, invalid("only one proof file is accepted.")
	}
	opened, err := headers[0].Open()
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	file, err := proof.Read(opened, headers[0].Header.Get("Content-Type"))
	if errors.Is(err, proof.ErrInvalid) {
		return nil, invalid("proof must be a non-empty JPEG, PNG or PDF file matching its declared type.")
	}
	if err != nil {
		return nil, err
	}
	return &file, nil
}
