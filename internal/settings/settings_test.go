package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

func str(s string) *string { return &s }

func decodePatch(t *testing.T, raw string) Patch {
	t.Helper()
	var p Patch
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func bank() Settings {
	return Settings{AppName: "Fund Storage", ReminderDay: 1, BankName: str("BCA"), AccountHolder: str("Yeremi"), AccountNumber: str("0012345678")}
}

func TestApplyTrimsAndMergesTheSubset(t *testing.T) {
	got, changed, err := Apply(Defaults, decodePatch(t, `{"app_name":"  Dana Bersama  ","reminder_day":25}`))
	if err != nil || !changed {
		t.Fatalf("error %v, changed %v", err, changed)
	}
	if got.AppName != "Dana Bersama" || got.ReminderDay != 25 || got.BankName != nil {
		t.Fatalf("settings = %+v", got)
	}
}

func TestApplyKeepsLeadingZerosInTheAccountNumber(t *testing.T) {
	got, _, err := Apply(Defaults, decodePatch(t, `{"bank_name":"BCA","account_holder":"Yeremi","account_number":"0012345678"}`))
	if err != nil || *got.AccountNumber != "0012345678" {
		t.Fatalf("settings = %+v, error %v", got, err)
	}
}

func TestApplyReportsNoChangeForTheCurrentValues(t *testing.T) {
	_, changed, err := Apply(bank(), decodePatch(t, `{"app_name":" Fund Storage ","reminder_day":1,"bank_name":"BCA"}`))
	if err != nil || changed {
		t.Fatalf("error %v, changed %v", err, changed)
	}
}

func TestApplyClearsAllBankFieldsTogether(t *testing.T) {
	got, changed, err := Apply(bank(), decodePatch(t, `{"bank_name":null,"account_holder":null,"account_number":null}`))
	if err != nil || !changed || got.BankName != nil || got.AccountHolder != nil || got.AccountNumber != nil {
		t.Fatalf("settings = %+v, changed %v, error %v", got, changed, err)
	}
}

func TestApplyRefusesInvalidPatches(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	for name, raw := range map[string]string{
		"empty patch":                 `{}`,
		"blank app name":              `{"app_name":"   "}`,
		"null app name":               `{"app_name":null}`,
		"app name of 81":              `{"app_name":"` + long(81) + `"}`,
		"control character":           `{"app_name":"a\u0007b"}`,
		"reminder day 0":              `{"reminder_day":0}`,
		"reminder day 29":             `{"reminder_day":29}`,
		"reminder day fraction":       `{"reminder_day":1.5}`,
		"null reminder day":           `{"reminder_day":null}`,
		"bank with no holder":         `{"bank_name":"BCA"}`,
		"bank name of 101":            `{"bank_name":"` + long(101) + `","account_holder":"Y","account_number":"1"}`,
		"holder blank":                `{"bank_name":"BCA","account_holder":" ","account_number":"1"}`,
		"account number with letters": `{"bank_name":"BCA","account_holder":"Y","account_number":"12a4"}`,
		"account number with spaces":  `{"bank_name":"BCA","account_holder":"Y","account_number":"12 34"}`,
		"account number of 41":        `{"bank_name":"BCA","account_holder":"Y","account_number":"` + strings.Repeat("1", 41) + `"}`,
		"empty account number":        `{"bank_name":"BCA","account_holder":"Y","account_number":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Apply(Defaults, decodePatch(t, raw)); err == nil {
				t.Fatal("patch was accepted")
			}
		})
	}
}

func TestApplyRefusesToClearOnlyPartOfTheBankFields(t *testing.T) {
	if _, _, err := Apply(bank(), decodePatch(t, `{"bank_name":null}`)); err == nil {
		t.Fatal("partial clear was accepted")
	}
}

func TestApplyAcceptsTheLengthBounds(t *testing.T) {
	raw := `{"app_name":"` + strings.Repeat("a", 80) + `","reminder_day":28,"bank_name":"` + strings.Repeat("b", 100) + `","account_holder":"` + strings.Repeat("c", 100) + `","account_number":"` + strings.Repeat("9", 40) + `"}`
	if _, _, err := Apply(Defaults, decodePatch(t, raw)); err != nil {
		t.Fatal(err)
	}
}

func TestChangesRecordsBeforeAndAfterWithTheAccountNumberMasked(t *testing.T) {
	after := bank()
	after.ReminderDay = 25
	after.AccountNumber = str("9876543210")
	got := changes(bank(), after)
	want := `{"account_number":{"after":"****3210","before":"****5678"},"reminder_day":{"after":25,"before":1}}`
	encoded, err := json.Marshal(got)
	if err != nil || string(encoded) != want {
		t.Fatalf("changes = %s, want %s (error %v)", encoded, want, err)
	}
}

func TestChangesMasksANewlySetAndAClearedAccountNumber(t *testing.T) {
	set, _ := json.Marshal(changes(Defaults, bank()))
	if !strings.Contains(string(set), `"account_number":{"after":"****5678","before":null}`) || strings.Contains(string(set), "0012345678") {
		t.Fatalf("set = %s", set)
	}
	cleared, _ := json.Marshal(changes(bank(), Defaults))
	if !strings.Contains(string(cleared), `"account_number":{"after":null,"before":"****5678"}`) {
		t.Fatalf("cleared = %s", cleared)
	}
}

func TestChangesNeverRecordAShortAccountNumberInFull(t *testing.T) {
	for _, number := range []string{"123", "1234"} {
		after := bank()
		after.AccountNumber = str(number)
		encoded, _ := json.Marshal(changes(bank(), after))
		want := `{"account_number":{"after":"****","before":"****5678"}}`
		if string(encoded) != want {
			t.Fatalf("number %s: changes = %s, want %s", number, encoded, want)
		}
	}
}

func TestChangesRecordsAnAccountNumberChangeWhoseMasksAreEqual(t *testing.T) {
	cases := []struct{ before, after, mask string }{
		{"0012345678", "9990005678", "****5678"},
		{"1234", "5678", "****"},
		{"123", "9999", "****"},
	}
	for _, c := range cases {
		before, after := bank(), bank()
		before.AccountNumber, after.AccountNumber = str(c.before), str(c.after)
		encoded, _ := json.Marshal(changes(before, after))
		want := `{"account_number":{"after":"` + c.mask + `","before":"` + c.mask + `"}}`
		if string(encoded) != want {
			t.Fatalf("%s to %s: changes = %s, want %s", c.before, c.after, encoded, want)
		}
		for _, raw := range []string{c.before, c.after} {
			if strings.Contains(string(encoded), raw) {
				t.Fatalf("%s to %s: raw number %s in %s", c.before, c.after, raw, encoded)
			}
		}
	}
}
