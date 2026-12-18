package dues

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestSetRefusesChangeToAMonthWithARateInForce(t *testing.T) {
	rates := Rates{{jan, 100}}
	deposit := verified(100, wibTime(time.January, 15, 9, 0, 0))

	for name, from := range map[string]Period{"past month": jan, "current month": mar} {
		t.Run(name, func(t *testing.T) {
			got, err := rates.Set(from, 120, mar)
			if !errors.Is(err, ErrRateLocked) || got != nil {
				t.Fatalf("rates = %v, error = %v", got, err)
			}
		})
	}

	in := Input{Joined: &jan, Rates: rates, Deposits: []Deposit{deposit}}
	st := calculate(t, in, jan, wibTime(time.March, 1, 0, 0, 0))
	if *st.Months[0].Charge != 100 || *st.Months[0].Outstanding != 0 {
		t.Fatalf("january = %+v", st.Months[0])
	}
}

func TestSetAcceptsFutureMonthsAndFillsMonthsWithoutARate(t *testing.T) {
	t.Run("future month", func(t *testing.T) {
		rates := Rates{{jan, 100}}
		got, err := rates.Set(apr, 120, mar)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Rates{{jan, 100}, {apr, 120}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("rates = %v", got)
		}
		if !reflect.DeepEqual(rates, Rates{{jan, 100}}) {
			t.Fatalf("input rates changed: %v", rates)
		}
	})
	t.Run("scheduled change is replaced", func(t *testing.T) {
		got, err := Rates{{jan, 100}, {apr, 120}}.Set(apr, 130, mar)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Rates{{jan, 100}, {apr, 130}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("rates = %v", got)
		}
	})
	t.Run("month without a rate", func(t *testing.T) {
		got, err := Rates{{mar, 120}}.Set(jan, 100, mar)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []Period{jan, feb} {
			if amount, ok := got.For(p); !ok || amount != 100 {
				t.Fatalf("rate for %v = %d, %v", p, amount, ok)
			}
		}
		if amount, _ := got.For(mar); amount != 120 {
			t.Fatalf("rate for march = %d", amount)
		}
	})
}

func TestSetRefusesNonPositiveAmounts(t *testing.T) {
	for _, amount := range []int64{0, -100} {
		if _, err := (Rates{}).Set(jan, amount, jan); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("amount %d: error = %v", amount, err)
		}
	}
}

func TestDuesAccrueOnTheFirstRegardlessOfPaymentDate(t *testing.T) {
	in := Input{Joined: &apr, Rates: Rates{{apr, 200000}}, Deposits: []Deposit{verified(50000, wibTime(time.April, 20, 9, 0, 0))}}
	st := calculate(t, in, apr, wibTime(time.April, 25, 0, 0, 0))
	if got := *st.Months[0].Outstanding; got != 150000 {
		t.Fatalf("april outstanding = %d", got)
	}
	if early := calculate(t, in, apr, wibTime(time.April, 1, 0, 0, 0)); *early.Months[0].Charge != 200000 || *early.Months[0].Outstanding != 200000 {
		t.Fatalf("april on the first = %+v", early.Months[0])
	}
}
