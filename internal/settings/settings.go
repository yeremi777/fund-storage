package settings

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var Defaults = Settings{AppName: "Fund Storage", ReminderDay: 1}

type Settings struct {
	AppName       string
	ReminderDay   int
	BankName      *string
	AccountHolder *string
	AccountNumber *string
}

// A request value that failed validation.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

func invalid(message string) error { return &InvalidError{Message: message} }

// A JSON field that is either absent, null or a value.
type optional[T any] struct {
	Set   bool
	Value *T
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		return nil
	}
	o.Value = new(T)
	return json.Unmarshal(data, o.Value)
}

type Patch struct {
	AppName       optional[string]      `json:"app_name"`
	ReminderDay   optional[json.Number] `json:"reminder_day"`
	BankName      optional[string]      `json:"bank_name"`
	AccountHolder optional[string]      `json:"account_holder"`
	AccountNumber optional[string]      `json:"account_number"`
}

// The merged settings and whether they differ from current.
func Apply(current Settings, p Patch) (Settings, bool, error) {
	if !p.AppName.Set && !p.ReminderDay.Set && !p.BankName.Set && !p.AccountHolder.Set && !p.AccountNumber.Set {
		return Settings{}, false, invalid("Send at least one setting to change.")
	}
	next := current
	if p.AppName.Set {
		name, err := text(p.AppName.Value, "app_name", 1, 80)
		if err != nil || name == nil {
			return Settings{}, false, orRequired(err, "app_name")
		}
		next.AppName = *name
	}
	if p.ReminderDay.Set {
		if p.ReminderDay.Value == nil {
			return Settings{}, false, invalid("reminder_day is required.")
		}
		day, err := strconv.Atoi(p.ReminderDay.Value.String())
		if err != nil || day < 1 || day > 28 {
			return Settings{}, false, invalid("reminder_day must be a whole number from 1 to 28.")
		}
		next.ReminderDay = day
	}
	var err error
	if p.BankName.Set {
		if next.BankName, err = text(p.BankName.Value, "bank_name", 1, 100); err != nil {
			return Settings{}, false, err
		}
	}
	if p.AccountHolder.Set {
		if next.AccountHolder, err = text(p.AccountHolder.Value, "account_holder", 1, 100); err != nil {
			return Settings{}, false, err
		}
	}
	if p.AccountNumber.Set {
		if next.AccountNumber, err = accountNumber(p.AccountNumber.Value); err != nil {
			return Settings{}, false, err
		}
	}
	bankFields := 0
	for _, f := range []*string{next.BankName, next.AccountHolder, next.AccountNumber} {
		if f != nil {
			bankFields++
		}
	}
	if bankFields != 0 && bankFields != 3 {
		return Settings{}, false, invalid("bank_name, account_holder and account_number must all be set or all be null.")
	}
	return next, !reflect.DeepEqual(next, current), nil
}

func orRequired(err error, field string) error {
	if err != nil {
		return err
	}
	return invalid(field + " is required.")
}

func text(raw *string, field string, min, max int) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	n := utf8.RuneCountInString(trimmed)
	if n < min || n > max || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return nil, invalid(field + " must be " + strconv.Itoa(min) + " to " + strconv.Itoa(max) + " characters without control characters.")
	}
	return &trimmed, nil
}

func accountNumber(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if n := len(trimmed); n < 1 || n > 40 || strings.ContainsFunc(trimmed, func(r rune) bool { return r < '0' || r > '9' }) {
		return nil, invalid("account_number must be 1 to 40 digits.")
	}
	return &trimmed, nil
}

// The changed fields with their before and after values; the account number is masked.
func changes(before, after Settings) map[string]map[string]any {
	out := map[string]map[string]any{}
	record := func(field string, b, a any) {
		if !reflect.DeepEqual(b, a) {
			out[field] = map[string]any{"before": b, "after": a}
		}
	}
	record("app_name", before.AppName, after.AppName)
	record("reminder_day", before.ReminderDay, after.ReminderDay)
	record("bank_name", derefText(before.BankName), derefText(after.BankName))
	record("account_holder", derefText(before.AccountHolder), derefText(after.AccountHolder))
	if !reflect.DeepEqual(before.AccountNumber, after.AccountNumber) {
		out["account_number"] = map[string]any{"before": masked(before.AccountNumber), "after": masked(after.AccountNumber)}
	}
	return out
}

func derefText(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// A number of four digits or fewer is fully masked; a longer one shows its last four digits.
func masked(number *string) any {
	if number == nil {
		return nil
	}
	if len(*number) <= 4 {
		return "****"
	}
	return "****" + (*number)[len(*number)-4:]
}
