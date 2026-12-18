package outflows

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/proof"
)

func TestParseExpenseAccepts(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]string
		files  []upload
		check  func(*testing.T, ExpenseInput)
	}{
		"plain": {expenseFields(nil), nil, func(t *testing.T, e ExpenseInput) {
			if e.Amount != 70000 || e.Category != CategoryFood || e.Recipient != "Warung Bu Sari" || e.Description != "Lunch for the trip" ||
				e.Date.Format(time.DateOnly) != "2026-12-16" || e.Proof != nil {
				t.Fatalf("%+v", e)
			}
		}},
		"smallest amount": {expenseFields(map[string]string{"amount": "1"}), nil, func(t *testing.T, e ExpenseInput) { wantAmount(t, e, 1) }},
		"largest amount":  {expenseFields(map[string]string{"amount": "1000000000"}), nil, func(t *testing.T, e ExpenseInput) { wantAmount(t, e, 1_000_000_000) }},
		"trimmed text": {expenseFields(map[string]string{"recipient": "  Pak Budi \n", "description": "\tfuel "}), nil, func(t *testing.T, e ExpenseInput) {
			if e.Recipient != "Pak Budi" || e.Description != "fuel" {
				t.Fatalf("%q %q", e.Recipient, e.Description)
			}
		}},
		"200 characters": {expenseFields(map[string]string{"recipient": strings.Repeat("é", 200), "description": strings.Repeat("x", 200)}), nil, func(*testing.T, ExpenseInput) {}},
		"with a png proof": {expenseFields(nil), []upload{pngUpload(t)}, func(t *testing.T, e ExpenseInput) {
			if e.Proof == nil || e.Proof.MIME != "image/png" {
				t.Fatalf("%+v", e.Proof)
			}
		}},
		"with a pdf proof": {expenseFields(nil), []upload{{"proof", "application/pdf", samplePDF()}}, func(t *testing.T, e ExpenseInput) {
			if e.Proof == nil || e.Proof.MIME != "application/pdf" {
				t.Fatalf("%+v", e.Proof)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e, err := parseExpense(parsedForm(t, tc.fields, tc.files...))
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, e)
		})
	}
	for _, category := range Categories {
		if _, err := parseExpense(parsedForm(t, expenseFields(map[string]string{"category": category}))); err != nil {
			t.Errorf("category %s: %v", category, err)
		}
	}
}

func wantAmount(t *testing.T, e ExpenseInput, want int64) {
	t.Helper()
	if e.Amount != want {
		t.Fatalf("amount %d, want %d", e.Amount, want)
	}
}

func TestParseExpenseRejects(t *testing.T) {
	missing := func(name string) map[string]string {
		f := expenseFields(nil)
		delete(f, name)
		return f
	}
	for name, tc := range map[string]struct {
		fields map[string]string
		files  []upload
	}{
		"zero amount":           {expenseFields(map[string]string{"amount": "0"}), nil},
		"amount above maximum":  {expenseFields(map[string]string{"amount": "1000000001"}), nil},
		"fractional amount":     {expenseFields(map[string]string{"amount": "10500.50"}), nil},
		"negative amount":       {expenseFields(map[string]string{"amount": "-5"}), nil},
		"amount with separator": {expenseFields(map[string]string{"amount": "10,000"}), nil},
		"missing amount":        {missing("amount"), nil},
		"unknown category":      {expenseFields(map[string]string{"category": "snacks"}), nil},
		"category in caps":      {expenseFields(map[string]string{"category": "Food"}), nil},
		"missing category":      {missing("category"), nil},
		"blank recipient":       {expenseFields(map[string]string{"recipient": "  "}), nil},
		"long recipient":        {expenseFields(map[string]string{"recipient": strings.Repeat("a", 201)}), nil},
		"blank description":     {expenseFields(map[string]string{"description": ""}), nil},
		"long description":      {expenseFields(map[string]string{"description": strings.Repeat("é", 201)}), nil},
		"NUL in description":    {expenseFields(map[string]string{"description": "a\x00b"}), nil},
		"bad date":              {expenseFields(map[string]string{"expense_date": "16-12-2026"}), nil},
		"impossible date":       {expenseFields(map[string]string{"expense_date": "2026-02-30"}), nil},
		"missing date":          {missing("expense_date"), nil},
		"member id":             {expenseFields(map[string]string{"member_id": aliceID}), nil},
		"text file as proof":    {expenseFields(nil), []upload{{"proof", "image/png", []byte("not an image")}}},
		"declared type differs": {expenseFields(nil), []upload{{"proof", "application/pdf", samplePNG(t)}}},
		"two proofs":            {expenseFields(nil), []upload{pngUpload(t), pngUpload(t)}},
		"other file field":      {expenseFields(nil), []upload{{"receipt", "image/png", samplePNG(t)}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseExpense(parsedForm(t, tc.fields, tc.files...))
			if _, ok := errors.AsType[*InvalidError](err); !ok {
				t.Fatalf("got %v, want InvalidError", err)
			}
		})
	}
}

func TestParseExpenseReportsAnOversizedProofApart(t *testing.T) {
	big := append([]byte("%PDF-1.4\n"), make([]byte, proof.MaxSize)...)
	_, err := parseExpense(parsedForm(t, expenseFields(nil), upload{"proof", "application/pdf", big}))
	if !errors.Is(err, proof.ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestExpenseDateStopsAtTomorrowInJakarta(t *testing.T) {
	at := func(layout string) time.Time {
		v, err := time.Parse(time.RFC3339, layout)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	day := func(s string) time.Time { return mustDay(t, s) }
	for name, tc := range map[string]struct {
		now  time.Time
		date string
		ok   bool
	}{
		"today":                     {at("2026-12-17T03:00:00Z"), "2026-12-17", true},
		"tomorrow":                  {at("2026-12-17T03:00:00Z"), "2026-12-18", true},
		"day after tomorrow":        {at("2026-12-17T03:00:00Z"), "2026-12-19", false},
		"last UTC minute of Dec 17": {at("2026-12-17T16:59:00Z"), "2026-12-18", true},
		"midnight WIB moves on":     {at("2026-12-17T17:00:00Z"), "2026-12-19", true},
		"midnight WIB, one more":    {at("2026-12-17T17:00:00Z"), "2026-12-20", false},
		"long ago":                  {at("2026-12-17T03:00:00Z"), "2024-01-01", true},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkDate(day(tc.date), tc.now)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func refundRequestOf(t *testing.T, body string) refundRequest {
	t.Helper()
	var req refundRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	return req
}

const aliceID = "00000000-0000-4000-8000-000000000001"

func TestParseRefund(t *testing.T) {
	valid := `{"member_id":"` + aliceID + `","amount":60000,"refund_date":"2026-12-17"}`
	r, err := parseRefund(refundRequestOf(t, valid))
	if err != nil || r.MemberID != aliceID || r.Amount != 60000 || r.Date.Format(time.DateOnly) != "2026-12-17" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := parseRefund(refundRequestOf(t, `{"member_id":"`+strings.ToUpper(aliceID)+`","amount":1,"refund_date":"2026-12-17"}`)); err != nil || r.MemberID != aliceID {
		t.Fatalf("a member id in capitals is lowered: %+v %v", r, err)
	}
	for name, body := range map[string]string{
		"zero amount":       `{"member_id":"` + aliceID + `","amount":0,"refund_date":"2026-12-17"}`,
		"negative amount":   `{"member_id":"` + aliceID + `","amount":-1,"refund_date":"2026-12-17"}`,
		"fractional amount": `{"member_id":"` + aliceID + `","amount":10500.50,"refund_date":"2026-12-17"}`,
		"string amount":     `{"member_id":"` + aliceID + `","amount":"60000","refund_date":"2026-12-17"}`,
		"null amount":       `{"member_id":"` + aliceID + `","amount":null,"refund_date":"2026-12-17"}`,
		"amount overflow":   `{"member_id":"` + aliceID + `","amount":99999999999999999999,"refund_date":"2026-12-17"}`,
		"missing amount":    `{"member_id":"` + aliceID + `","refund_date":"2026-12-17"}`,
		"missing member":    `{"amount":1,"refund_date":"2026-12-17"}`,
		"member not a uuid": `{"member_id":"alice","amount":1,"refund_date":"2026-12-17"}`,
		"missing date":      `{"member_id":"` + aliceID + `","amount":1}`,
		"bad date":          `{"member_id":"` + aliceID + `","amount":1,"refund_date":"17/12/2026"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseRefund(refundRequestOf(t, body))
			if _, ok := errors.AsType[*InvalidError](err); !ok {
				t.Fatalf("got %v, want InvalidError", err)
			}
		})
	}
}

func TestDigestsSeparateInputs(t *testing.T) {
	base := expenseFields(nil)
	digest := func(fields map[string]string, files ...upload) [32]byte {
		e, err := parseExpense(parsedForm(t, fields, files...))
		if err != nil {
			t.Fatal(err)
		}
		return e.digest()
	}
	same := digest(base)
	if digest(expenseFields(map[string]string{"recipient": "  Warung Bu Sari "})) != same {
		t.Error("whitespace around a field changed the digest")
	}
	for name, other := range map[string][32]byte{
		"amount":       digest(expenseFields(map[string]string{"amount": "70001"})),
		"category":     digest(expenseFields(map[string]string{"category": "other"})),
		"recipient":    digest(expenseFields(map[string]string{"recipient": "Warung Bu Sari 2"})),
		"description":  digest(expenseFields(map[string]string{"description": "Dinner"})),
		"date":         digest(expenseFields(map[string]string{"expense_date": "2026-12-15"})),
		"proof":        digest(base, pngUpload(t)),
		"shifted text": digest(expenseFields(map[string]string{"recipient": "Warung", "description": "Bu Sari\nLunch for the trip"})),
	} {
		if other == same {
			t.Errorf("a different %s kept the digest", name)
		}
	}
	if digest(base, pngUpload(t)) != digest(base, pngUpload(t)) {
		t.Error("the same proof bytes changed the digest")
	}
	if digest(base, pngUpload(t)) == digest(base, upload{"proof", "application/pdf", samplePDF()}) {
		t.Error("different proof bytes kept the digest")
	}
	a := RefundInput{MemberID: aliceID, Amount: 5, Date: mustDay(t, "2026-12-17")}
	b := a
	b.Amount = 6
	if a.digest() == b.digest() || a.digest() != a.digest() {
		t.Error("refund digest does not follow the amount")
	}
}

func mustDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
