package deposits

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/internal/proof"
)

func validFields(overrides map[string]string) map[string]string {
	fields := map[string]string{"amount": "250000", "method": "cash", "payment_date": "2026-12-16"}
	maps.Copy(fields, overrides)
	return fields
}

func TestParseSubmissionAccepts(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]string
		files  []upload
		check  func(*testing.T, Submission)
	}{
		"cash without proof": {validFields(nil), nil, func(t *testing.T, s Submission) {
			if s.Amount != 250000 || s.Method != MethodCash || s.PaymentDate.Format("2006-01-02") != "2026-12-16" || s.Note != nil || s.Proof != nil || s.ProofDirect {
				t.Fatalf("%+v", s)
			}
		}},
		"minimum and maximum amount": {validFields(map[string]string{"amount": "1000"}), nil, func(t *testing.T, s Submission) {
			if s.Amount != 1000 {
				t.Fatal(s.Amount)
			}
		}},
		"maximum amount": {validFields(map[string]string{"amount": "100000000"}), nil, func(t *testing.T, s Submission) {
			if s.Amount != 100000000 {
				t.Fatal(s.Amount)
			}
		}},
		"trimmed note": {validFields(map[string]string{"note": "  paid at the office \n"}), nil, func(t *testing.T, s Submission) {
			if s.Note == nil || *s.Note != "paid at the office" {
				t.Fatalf("%v", s.Note)
			}
		}},
		"blank note is absent": {validFields(map[string]string{"note": "   "}), nil, func(t *testing.T, s Submission) {
			if s.Note != nil {
				t.Fatalf("%q", *s.Note)
			}
		}},
		"note of 500 characters": {validFields(map[string]string{"note": strings.Repeat("é", 500)}), nil, func(*testing.T, Submission) {}},
		"bank transfer with file": {validFields(map[string]string{"method": "bank_transfer"}), []upload{pngUpload(t)}, func(t *testing.T, s Submission) {
			if s.Proof == nil || s.Proof.MIME != "image/png" || s.ProofDirect {
				t.Fatalf("%+v", s)
			}
		}},
		"e-wallet sent directly": {validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}), nil, func(t *testing.T, s Submission) {
			if s.Proof != nil || !s.ProofDirect {
				t.Fatalf("%+v", s)
			}
		}},
		"cash with optional file": {validFields(nil), []upload{pngUpload(t)}, func(t *testing.T, s Submission) {
			if s.Proof == nil {
				t.Fatal("proof dropped")
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := parseSubmission(parsedForm(t, tc.fields, tc.files...))
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, s)
		})
	}
}

func TestParseSubmissionRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		fields map[string]string
		files  []upload
	}{
		"missing amount":           {map[string]string{"method": "cash", "payment_date": "2026-12-16"}, nil},
		"amount below minimum":     {validFields(map[string]string{"amount": "999"}), nil},
		"amount above maximum":     {validFields(map[string]string{"amount": "100000001"}), nil},
		"fractional amount":        {validFields(map[string]string{"amount": "1000.5"}), nil},
		"signed amount":            {validFields(map[string]string{"amount": "+5000"}), nil},
		"amount with separator":    {validFields(map[string]string{"amount": "250,000"}), nil},
		"amount beyond int64":      {validFields(map[string]string{"amount": "99999999999999999999"}), nil},
		"missing method":           {map[string]string{"amount": "5000", "payment_date": "2026-12-16"}, nil},
		"unknown method":           {validFields(map[string]string{"method": "cheque"}), nil},
		"missing payment date":     {map[string]string{"amount": "5000", "method": "cash"}, nil},
		"malformed payment date":   {validFields(map[string]string{"payment_date": "16-12-2026"}), nil},
		"impossible payment date":  {validFields(map[string]string{"payment_date": "2026-02-30"}), nil},
		"note over 500 characters": {validFields(map[string]string{"note": strings.Repeat("é", 501)}), nil},
		"note with a NUL byte":     {validFields(map[string]string{"note": "a\x00b"}), nil},
		"note with invalid UTF-8":  {validFields(map[string]string{"note": "a\xffb"}), nil},
		"month supplied":           {validFields(map[string]string{"month": "2026-12"}), nil},
		"member id supplied":       {validFields(map[string]string{"member_id": "00000000-0000-4000-8000-000000000001"}), nil},
		"repeated field":           {validFields(nil), nil},
		"repeated optional field":  {validFields(nil), nil},
		"electronic without proof": {validFields(map[string]string{"method": "bank_transfer"}), nil},
		"direct and file together": {validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"}), []upload{pngUpload(t)}},
		"direct for cash":          {validFields(map[string]string{"proof_sent_directly": "true"}), nil},
		"direct flag not true":     {validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "yes"}), nil},
		"file under another field": {validFields(nil), []upload{{field: "receipt", contentType: "image/png", content: samplePNG(t)}}},
		"two files":                {validFields(nil), []upload{pngUpload(t), pngUpload(t)}},
		"empty file":               {validFields(nil), []upload{{field: "proof", contentType: "image/png"}}},
		"mismatched file":          {validFields(nil), []upload{{field: "proof", contentType: "application/pdf", content: samplePNG(t)}}},
	} {
		t.Run(name, func(t *testing.T) {
			if repeated, ok := map[string]string{"repeated field": "amount", "repeated optional field": "note"}[name]; ok {
				form := parsedForm(t, validFields(nil))
				form.Value[repeated] = []string{"5000", "6000"}
				_, err := parseSubmission(form)
				assertInvalid(t, err)
				return
			}
			_, err := parseSubmission(parsedForm(t, tc.fields, tc.files...))
			assertInvalid(t, err)
		})
	}
}

func TestParseSubmissionReportsOversizedFile(t *testing.T) {
	big := append([]byte("%PDF-"), make([]byte, 4194304)...)
	_, err := parseSubmission(parsedForm(t, validFields(nil), upload{field: "proof", contentType: "application/pdf", content: big}))
	if !errors.Is(err, proof.ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestSubmissionWindow(t *testing.T) {
	afterMidnight := time.Date(2026, 12, 17, 17, 30, 0, 0, time.UTC) // 00:30 WIB on 2026-12-18
	for name, tc := range map[string]struct {
		date  string
		now   time.Time
		valid bool
	}{
		"earliest date":                    {"2025-11-12", testNow, true},
		"one day before the earliest":      {"2025-11-11", testNow, false},
		"tomorrow":                         {"2026-12-18", testNow, true},
		"two days ahead":                   {"2026-12-19", testNow, false},
		"tomorrow after WIB midnight":      {"2026-12-19", afterMidnight, true},
		"earliest date after WIB midnight": {"2025-11-12", afterMidnight, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := parseSubmission(parsedForm(t, validFields(map[string]string{"payment_date": tc.date})))
			if err != nil {
				t.Fatal(err)
			}
			err = s.checkWindow(tc.now)
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid {
				assertInvalid(t, err)
			}
		})
	}
}

func TestSubmissionDigest(t *testing.T) {
	parse := func(fields map[string]string, files ...upload) Submission {
		s, err := parseSubmission(parsedForm(t, fields, files...))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := parse(validFields(map[string]string{"note": "hello"}))
	if base.digest() != parse(validFields(map[string]string{"note": "  hello "})).digest() {
		t.Fatal("normalized equal input must share a digest")
	}
	withProof := parse(validFields(nil), pngUpload(t))
	other := samplePNG(t)
	other[len(other)-20] ^= 0xff
	for name, changed := range map[string]Submission{
		"amount":       parse(validFields(map[string]string{"amount": "250001", "note": "hello"})),
		"method":       parse(validFields(map[string]string{"method": "bank_transfer", "note": "hello", "proof_sent_directly": "true"})),
		"payment date": parse(validFields(map[string]string{"payment_date": "2026-12-15", "note": "hello"})),
		"note":         parse(validFields(map[string]string{"note": "hello!"})),
		"no note":      parse(validFields(nil)),
		"file":         parse(validFields(nil), pngUpload(t)),
		"other file":   parse(validFields(nil), upload{field: "proof", contentType: "image/png", content: other}),
	} {
		if changed.digest() == base.digest() {
			t.Errorf("changing the %s must change the digest", name)
		}
	}
	if withProof.digest() == parse(validFields(map[string]string{"method": "e_wallet", "proof_sent_directly": "true"})).digest() {
		t.Error("a file and a direct-proof claim must differ")
	}
}

func assertInvalid(t *testing.T, err error) {
	t.Helper()
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("got %v, want InvalidError", err)
	}
}

func TestParseApproval(t *testing.T) {
	a, err := parseApproval(parsedForm(t, map[string]string{"payment_date": "2026-12-16"}, pngUpload(t)))
	if err != nil || a.PaymentDate.Format("2006-01-02") != "2026-12-16" || a.Proof == nil {
		t.Fatalf("%+v %v", a, err)
	}
	for name, fields := range map[string]map[string]string{
		"missing date":        {},
		"malformed date":      {"payment_date": "yesterday"},
		"amount not accepted": {"payment_date": "2026-12-16", "amount": "5000"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseApproval(parsedForm(t, fields))
			assertInvalid(t, err)
		})
	}
}

func TestCheckApproval(t *testing.T) {
	submitted := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	day := func(date string) time.Time {
		d, err := time.Parse("2006-01-02", date)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	file := &proof.File{MIME: "image/png"}
	for name, tc := range map[string]struct {
		deposit  Deposit
		approval Approval
		valid    bool
	}{
		"cash without proof":                {Deposit{Method: MethodCash, ProofStatus: ProofNone, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-10")}, true},
		"earliest date":                     {Deposit{Method: MethodCash, ProofStatus: ProofNone, SubmittedAt: submitted}, Approval{PaymentDate: day("2025-11-05")}, true},
		"day after submission":              {Deposit{Method: MethodCash, ProofStatus: ProofNone, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-11")}, true},
		"too early":                         {Deposit{Method: MethodCash, ProofStatus: ProofNone, SubmittedAt: submitted}, Approval{PaymentDate: day("2025-11-04")}, false},
		"two days after submission":         {Deposit{Method: MethodCash, ProofStatus: ProofNone, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-12")}, false},
		"electronic with attached proof":    {Deposit{Method: MethodEWallet, ProofStatus: ProofAttached, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-10")}, true},
		"awaiting proof attached now":       {Deposit{Method: MethodBankTransfer, ProofStatus: ProofAwaiting, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-10"), Proof: file}, true},
		"awaiting proof missing":            {Deposit{Method: MethodBankTransfer, ProofStatus: ProofAwaiting, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-10")}, false},
		"attached proof cannot be replaced": {Deposit{Method: MethodBankTransfer, ProofStatus: ProofAttached, SubmittedAt: submitted}, Approval{PaymentDate: day("2026-12-10"), Proof: file}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.deposit.checkApproval(tc.approval)
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid {
				assertInvalid(t, err)
			}
		})
	}
}
