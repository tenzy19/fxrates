package domain

import (
	"errors"
	"testing"
	"time"
)

// Настоящие курсы на 28.12.2026.
func newTestSheet(t *testing.T) Sheet {
	t.Helper()

	sheet, err := NewSheet(Date{2026, time.December, 28}, []Rate{
		{Currency: "USD", Scaled: 4567300, Quant: 1},
		{Currency: "EUR", Scaled: 4885200, Quant: 1},
		{Currency: "JPY", Scaled: 28200, Quant: 1},
		{Currency: "KWD", Scaled: 14730800, Quant: 1},
		{Currency: "OMR", Scaled: 11867100, Quant: 1},
		{Currency: "KRW", Scaled: 342400, Quant: 100},
		{Currency: "VND", Scaled: 176400, Quant: 1000},
		{Currency: "IRR", Scaled: 22500, Quant: 10000},
		{Currency: "XDR", Scaled: 6068500, Quant: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	return sheet
}

func TestConvert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		amount   int64
		from, to string
		want     int64
	}{
		{"ровно половина округляется вверх", 10050, "USD", "KZT", 4590137},
		{"у иены нет копеек", 1000, "JPY", "KZT", 282000},
		{"у динара три знака", 1000, "KWD", "KZT", 147308},
		{"у оманского риала тоже", 1000, "OMR", "KZT", 118671},
		{"у воны нет копеек, курс за 100", 1000, "KRW", "KZT", 34240},
		{"курс за 1000 единиц", 100000, "KZT", "VND", 56689},
		{"через тенге", 10000, "USD", "EUR", 9349},
		{"два округления дали бы 137", 146, "USD", "EUR", 136},
		{"чуть меньше половины", 228, "KZT", "USD", 0},
		{"чуть больше половины", 229, "KZT", "USD", 1},
		{"та же валюта", 12345, "EUR", "EUR", 12345},
		{"тенге в тенге", 12345, "KZT", "KZT", 12345},
		{"ноль", 0, "USD", "KZT", 0},
		{"самая большая сумма", MaxAmount, "USD", "EUR", 934925898632605},
		{"самый большой результат", 2189477371751, "USD", "KZT", 999999999999834},
	}

	sheet := newTestSheet(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := sheet.Convert(Money{Minor: tt.amount, Currency: tt.from}, tt.to)
			if want := (Money{Minor: tt.want, Currency: tt.to}); err != nil || got != want {
				t.Errorf("Convert() = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

// На 04.01.2020 курс евро пришёл как 429, без дробной части.
func TestConvertRateWithoutFraction(t *testing.T) {
	t.Parallel()

	scaled, err := ParseScaledRate("429")
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := NewSheet(Date{2020, time.January, 4}, []Rate{{Currency: "EUR", Scaled: scaled, Quant: 1}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := sheet.Convert(Money{Minor: 10050, Currency: "EUR"}, "KZT")
	if err != nil || got.Minor != 4311450 {
		t.Errorf("Convert() = %+v, %v, want 4311450", got, err)
	}
}

func TestConvertErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		amount   int64
		from, to string
		want     error
	}{
		{"отрицательная сумма", -1, "USD", "KZT", ErrAmountOutOfRange},
		{"сумма больше предела", MaxAmount + 1, "USD", "KZT", ErrAmountOutOfRange},
		{"результат на цент больше предела", 2189477371752, "USD", "KZT", ErrAmountOutOfRange},
		// Без проверки переполнения вышло бы 2000784 — похоже на правду.
		{"результат не помещается в int64", 9087463964673, "USD", "IRR", ErrAmountOutOfRange},
		{"неизвестная исходная валюта", 1, "ABC", "KZT", ErrUnknownCurrency},
		{"неизвестная целевая валюта", 1, "KZT", "ABC", ErrUnknownCurrency},
		{"у XDR нет минимальной единицы", 1, "XDR", "KZT", ErrCurrencyNotSupported},
		{"и в обратную сторону", 1, "KZT", "XDR", ErrCurrencyNotSupported},
	}

	sheet := newTestSheet(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := sheet.Convert(Money{Minor: tt.amount, Currency: tt.from}, tt.to)
			if !errors.Is(err, tt.want) || got != (Money{}) {
				t.Errorf("Convert() = %+v, %v, want error %v and no money", got, err, tt.want)
			}
		})
	}
}
