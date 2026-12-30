package formdata

import (
	"errors"
	"fmt"
	"mime/multipart"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yeremi777/fund-storage/internal/proof"
)

const ProofField = "proof"

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// A request value that failed validation.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

func Invalid(message string) error { return &InvalidError{Message: message} }

func IsUUID(value string) bool { return uuidPattern.MatchString(value) }

// Text must be valid UTF-8 without NUL, which PostgreSQL cannot store.
func ValidText(text string) bool { return utf8.ValidString(text) && !strings.ContainsRune(text, 0) }

func ParseDay(name, value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return time.Time{}, Invalid(name + " must be a date as YYYY-MM-DD.")
	}
	return date, nil
}

// Fields outside allowed, other than the proof file, are refused.
func OnlyFields(form *multipart.Form, allowed ...string) error {
	allowedAll := append([]string{ProofField}, allowed...)
	for name := range form.Value {
		if !slices.Contains(allowedAll, name) {
			return Invalid(fmt.Sprintf("%s is not accepted.", name))
		}
	}
	for name := range form.File {
		if name != ProofField {
			return Invalid(fmt.Sprintf("%s is not accepted.", name))
		}
	}
	return nil
}

func Field(form *multipart.Form, name string) (string, error) {
	values := form.Value[name]
	if len(values) != 1 {
		return "", Invalid(name + " is required exactly once.")
	}
	return strings.TrimSpace(values[0]), nil
}

func OptionalField(form *multipart.Form, name string) (string, error) {
	values := form.Value[name]
	if len(values) > 1 {
		return "", Invalid(name + " is accepted at most once.")
	}
	if len(values) == 0 {
		return "", nil
	}
	return values[0], nil
}

func ReadProof(form *multipart.Form) (*proof.File, error) {
	headers := form.File[ProofField]
	if len(headers) == 0 {
		return nil, nil
	}
	if len(headers) > 1 {
		return nil, Invalid("only one proof file is accepted.")
	}
	opened, err := headers[0].Open()
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	file, err := proof.Read(opened, headers[0].Header.Get("Content-Type"))
	if errors.Is(err, proof.ErrInvalid) {
		return nil, Invalid("proof must be a non-empty JPEG, PNG or PDF file matching its declared type.")
	}
	if err != nil {
		return nil, err
	}
	return &file, nil
}

func VerificationNote(form *multipart.Form) (*string, error) {
	value, err := OptionalField(form, "verification_note")
	if err != nil {
		return nil, err
	}
	if len(form.Value["verification_note"]) == 0 {
		return nil, nil
	}
	return ValidateVerificationNote(&value)
}

func ValidateVerificationNote(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	note := strings.TrimSpace(*value)
	if n := utf8.RuneCountInString(note); n < 1 || n > 500 || !ValidText(note) {
		return nil, Invalid("verification_note must be 1 to 500 characters of valid text.")
	}
	return &note, nil
}
