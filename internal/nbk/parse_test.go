package nbk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

var dec28 = domain.Date{Year: 2026, Month: time.December, Day: 28}

// Файлы в testdata — настоящие ответы источника без правок.
func readTestdata(t *testing.T, name string) []byte {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // имя задаёт сам тест
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestParseRealResponses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		file  string
		date  domain.Date
		count int
		rates []domain.Rate
	}{
		{
			file:  "2026-12-28.xml",
			date:  dec28,
			count: 48,
			rates: []domain.Rate{
				{Currency: "USD", Name: "ДОЛЛАР США", Scaled: 4567300, Quant: 1},
				{Currency: "DKK", Name: "ДАТСКАЯ КРОНА", Scaled: 654000, Quant: 1}, // 65.4
				{Currency: "HUF", Name: "ВЕНГЕРСКИХ ФОРИНТОВ", Scaled: 133700, Quant: 10},
				{Currency: "KRW", Name: "ЮЖНО-КОРЕЙСКИХ ВОН", Scaled: 342400, Quant: 100},
				{Currency: "VND", Name: "ВЬЕТНАМСКИЙ ДОНГ", Scaled: 176400, Quant: 1000},
				{Currency: "IRR", Name: "ИРАНСКИЙ РИАЛ", Scaled: 22500, Quant: 10000},
			},
		},
		{
			file:  "2020-01-04.xml",
			date:  domain.Date{Year: 2020, Month: time.January, Day: 4},
			count: 39,
			rates: []domain.Rate{
				{Currency: "EUR", Name: "ЕВРО", Scaled: 4290000, Quant: 1}, // 429 без дробной части
				{Currency: "AMD", Name: "АРМЯНСКИЙ ДРАМ", Scaled: 80000, Quant: 10},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()

			sheet, err := parse(readTestdata(t, tt.file), tt.date)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(sheet.Rates()); got != tt.count {
				t.Errorf("got %d rates, want %d", got, tt.count)
			}
			if sheet.Date() != tt.date {
				t.Errorf("Date() = %s, want %s", sheet.Date(), tt.date)
			}
			for _, want := range tt.rates {
				if got, _ := sheet.Rate(want.Currency); got != want {
					t.Errorf("Rate(%s) = %+v, want %+v", want.Currency, got, want)
				}
			}
		})
	}
}

// Если источник добавит валюту, а в таблице знаков её не окажется, обновлённый
// файл в testdata это покажет.
func TestEveryRealCurrencyIsConvertible(t *testing.T) {
	t.Parallel()

	sheet, err := parse(readTestdata(t, "2026-12-28.xml"), dec28)
	if err != nil {
		t.Fatal(err)
	}
	for _, rate := range sheet.Rates() {
		_, err := sheet.Convert(domain.Money{Minor: 1000, Currency: rate.Currency}, "KZT")
		if rate.Currency == "XDR" { // расчётная единица МВФ, копеек у неё нет
			if !errors.Is(err, domain.ErrCurrencyNotSupported) {
				t.Errorf("XDR: error = %v, want ErrCurrencyNotSupported", err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", rate.Currency, err)
		}
	}
}

func TestParseNoRates(t *testing.T) {
	t.Parallel()

	_, err := parse(readTestdata(t, "no-rates-2027-06-15.xml"), domain.Date{Year: 2027, Month: time.June, Day: 15})
	if !errors.Is(err, domain.ErrNoRates) {
		t.Errorf("parse() error = %v, want ErrNoRates", err)
	}
}

func TestParseRejectsBrokenXML(t *testing.T) {
	t.Parallel()

	const good = `<item><title>USD</title><description>456.73</description><quant>1</quant></item>`
	wrap := func(inside string) string { return "<rates><date>28.12.2026</date>" + inside + "</rates>" }
	full := string(readTestdata(t, "2026-12-28.xml"))

	tests := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"пустой ответ", "", "decode"},
		{"обрезан посередине", full[:len(full)/2], "decode"},
		{"другой документ", "<html></html>", "decode"},
		{"ни курсов, ни пояснения", wrap(""), "neither"},
		{"курсы на другую дату", strings.Replace(wrap(good), "28.12", "27.12", 1), "27.12.2026"},
		{"буква вместо цифры", wrap(good + strings.Replace(good, "456.73", "45O.73", 1)), "decimal"},
		{"пустой курс", wrap(strings.Replace(good, "456.73", "", 1)), "decimal"},
		{"нулевой курс", wrap(strings.Replace(good, "456.73", "0.00", 1)), "positive"},
		{"нет количества", wrap(strings.Replace(good, "<quant>1</quant>", "", 1)), "quant"},
		{"нет кода валюты", wrap(strings.Replace(good, "USD", "", 1)), "currency code"},
		{"валюта дважды", wrap(good + good), "duplicate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := parse([]byte(tt.body), dec28)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("parse() error = %v, want it to contain %q", err, tt.wantErr)
			}
			// Сбой нельзя выдавать за «данных нет»: такой ответ попал бы в кеш.
			if errors.Is(err, domain.ErrNoRates) {
				t.Error("broken response is reported as ErrNoRates")
			}
		})
	}
}
