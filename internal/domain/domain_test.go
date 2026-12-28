package domain

import (
	"cmp"
	"strings"
	"testing"
	"time"
)

func TestParseDate(t *testing.T) {
	t.Parallel()

	got, err := ParseDate("2026-02-03")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Date{Year: 2026, Month: time.February, Day: 3}); got != want {
		t.Errorf("ParseDate() = %v, want %v", got, want)
	}
	if got.String() != "2026-02-03" {
		t.Errorf("String() = %q, want the same text back", got.String())
	}

	for _, s := range []string{"", "2026-02-31", "2025-02-29", "2026-2-3", "03.02.2026", "2026-02-03T00:00:00Z"} {
		if got, err := ParseDate(s); err == nil {
			t.Errorf("ParseDate(%q) = %v, want an error", s, got)
		}
	}
}

func TestDateArithmetic(t *testing.T) {
	t.Parallel()

	newYear := Date{2027, time.January, 1}
	if got, want := newYear.AddDays(-1), (Date{2026, time.December, 31}); got != want {
		t.Errorf("AddDays(-1) = %s, want %s", got, want)
	}
	if got, want := (Date{2028, time.February, 28}).AddDays(2), (Date{2028, time.March, 1}); got != want {
		t.Errorf("AddDays(2) in a leap year = %s, want %s", got, want)
	}

	// Каждая следующая дата позже предыдущей, хотя месяц или день у неё меньше.
	ordered := []Date{{2025, time.December, 31}, {2026, time.January, 30}, {2026, time.February, 1}, {2026, time.February, 2}}
	for i, a := range ordered {
		for j, b := range ordered {
			if got, want := a.Compare(b), cmp.Compare(i, j); got != want {
				t.Errorf("%s.Compare(%s) = %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestDateOfDependsOnTimeZone(t *testing.T) {
	t.Parallel()

	evening := time.Date(2026, time.December, 28, 19, 30, 0, 0, time.UTC)
	almaty := time.FixedZone("+05", 5*60*60)
	if got, want := DateOf(evening), (Date{2026, time.December, 28}); got != want {
		t.Errorf("in UTC = %s, want %s", got, want)
	}
	if got, want := DateOf(evening.In(almaty)), (Date{2026, time.December, 29}); got != want {
		t.Errorf("in Almaty = %s, want %s", got, want)
	}
}

func TestRateDecimal(t *testing.T) {
	t.Parallel()

	for scaled, want := range map[int64]string{
		4567300: "456.73", 654000: "65.40", 4290000: "429.00", 22500: "2.25", 1: "0.0001", 12340: "1.234", 100: "0.01",
	} {
		if got := (Rate{Scaled: scaled}).Decimal(); got != want {
			t.Errorf("Decimal() of %d = %s, want %s", scaled, got, want)
		}
	}
}

func TestParseScaledRate(t *testing.T) {
	t.Parallel()

	valid := map[string]int64{
		"456.73":          4567300,
		"65.4":            654000,
		"429":             4290000,
		"0.0001":          1,
		"2.25":            22500,
		"922337203685477": 9223372036854770000,
	}
	for s, want := range valid {
		if got, err := ParseScaledRate(s); err != nil || got != want {
			t.Errorf("ParseScaledRate(%q) = %d, %v, want %d", s, got, err, want)
		}
	}

	invalid := []string{
		"", ".", "1.", ".5", "1,5", "1.2.3", "-1", "+1", "1e3", " 1", "12O.5", "NaN", "0x10",
		"1.00001",          // лишний знак молча не отбрасываем
		"1000000000000000", // после умножения не влезает в int64
	}
	for _, s := range invalid {
		if got, err := ParseScaledRate(s); err == nil {
			t.Errorf("ParseScaledRate(%q) = %d, want an error", s, got)
		}
	}
}

func TestNewSheet(t *testing.T) {
	t.Parallel()

	usd := Rate{Currency: "USD", Name: "ДОЛЛАР США", Scaled: 4567300, Quant: 1}
	tests := []struct {
		name    string
		rates   []Rate
		wantErr string
	}{
		{"верный набор", []Rate{usd, {Currency: "VND", Scaled: 176400, Quant: 1000}}, ""},
		{"пустой набор", nil, "no rates"},
		{"повтор валюты", []Rate{usd, usd}, "duplicate"},
		{"строчные буквы в коде", []Rate{{Currency: "usd", Scaled: 1, Quant: 1}}, "currency code"},
		{"пустой код", []Rate{{Scaled: 1, Quant: 1}}, "currency code"},
		{"нулевой курс", []Rate{usd, {Currency: "EUR", Quant: 1}}, "EUR: rate"},
		{"нулевое количество", []Rate{usd, {Currency: "EUR", Scaled: 1}}, "EUR: quant"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewSheet(Date{2026, time.December, 28}, tt.rates)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("NewSheet() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("NewSheet() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestSheetCannotBeChangedFromOutside(t *testing.T) {
	t.Parallel()

	input := []Rate{{Currency: "USD", Scaled: 4567300, Quant: 1}}
	sheet, err := NewSheet(Date{2026, time.December, 28}, input)
	if err != nil {
		t.Fatal(err)
	}

	input[0].Scaled = 1
	sheet.Rates()[0].Scaled = 2

	if got := sheet.Rates()[0].Scaled; got != 4567300 {
		t.Errorf("Rates()[0].Scaled = %d, want 4567300", got)
	}
	if got, ok := sheet.Rate("USD"); !ok || got.Scaled != 4567300 {
		t.Errorf("Rate(USD) = %+v, %v, want 4567300", got, ok)
	}
	if _, ok := sheet.Rate("EUR"); ok {
		t.Error("Rate(EUR) found, want nothing")
	}
}
