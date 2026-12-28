package domain

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// rateDigits — сколько знаков после точки помещается в Rate.Scaled.
const rateDigits = 4

// ErrNoRates означает, что источник ответил, но курсов на эту дату у него нет.
var ErrNoRates = errors.New("no rates for this date")

// Rate — курс валюты в тенге.
type Rate struct {
	Currency string // код ISO 4217, например USD
	Name     string // название из источника
	Scaled   int64  // курс, умноженный на 10 000: 456.73 хранится как 4567300
	Quant    int64  // за сколько единиц валюты этот курс
}

// ParseScaledRate переводит запись вида 456.73 в целое, умноженное на 10 000.
// Через float64 число не проходит, поэтому ничего не теряется.
func ParseScaledRate(s string) (int64, error) {
	whole, frac, hasPoint := strings.Cut(s, ".")
	if !isDigits(whole) || (hasPoint && !isDigits(frac)) {
		return 0, fmt.Errorf("rate %q is not a decimal number", s)
	}
	if len(frac) > rateDigits {
		return 0, fmt.Errorf("rate %q has more than %d decimal places", s, rateDigits)
	}

	scaled, err := strconv.ParseInt(whole+frac+strings.Repeat("0", rateDigits-len(frac)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("rate %q: %w", s, err)
	}
	return scaled, nil
}

// Decimal возвращает курс в виде 456.73: знаков после точки не меньше двух.
func (r Rate) Decimal() string {
	digits := fmt.Sprintf("%0*d", rateDigits+1, r.Scaled)
	point := len(digits) - rateDigits
	frac := strings.TrimRight(digits[point:], "0")
	return digits[:point] + "." + frac + strings.Repeat("0", max(0, 2-len(frac)))
}

func (r Rate) validate() error {
	if len(r.Currency) != 3 || strings.Trim(r.Currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return fmt.Errorf("currency code %q is not three capital letters", r.Currency)
	}
	if r.Scaled <= 0 {
		return fmt.Errorf("%s: rate must be positive", r.Currency)
	}
	if r.Quant <= 0 {
		return fmt.Errorf("%s: quant must be positive", r.Currency)
	}
	return nil
}

// Sheet — все курсы на одну дату. После создания не меняется, поэтому её
// безопасно читать из многих горутин.
type Sheet struct {
	date   Date
	rates  []Rate
	byCode map[string]Rate
}

// NewSheet проверяет курсы и собирает набор. Одна неверная валюта отклоняет весь
// набор: иначе она навсегда осталась бы в кеше как несуществующая.
func NewSheet(date Date, rates []Rate) (Sheet, error) {
	if len(rates) == 0 {
		return Sheet{}, errors.New("sheet has no rates")
	}

	byCode := make(map[string]Rate, len(rates))
	for _, r := range rates {
		if err := r.validate(); err != nil {
			return Sheet{}, err
		}
		if _, ok := byCode[r.Currency]; ok {
			return Sheet{}, fmt.Errorf("%s: duplicate rate", r.Currency)
		}
		byCode[r.Currency] = r
	}
	return Sheet{date: date, rates: slices.Clone(rates), byCode: byCode}, nil
}

// Date возвращает день, на который действуют курсы.
func (s Sheet) Date() Date { return s.date }

// Rate ищет курс по коду валюты.
func (s Sheet) Rate(currency string) (Rate, bool) {
	r, ok := s.byCode[currency]
	return r, ok
}

// Rates возвращает копию всех курсов в порядке источника.
func (s Sheet) Rates() []Rate { return slices.Clone(s.rates) }

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
