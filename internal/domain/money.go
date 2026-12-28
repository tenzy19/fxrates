package domain

import (
	"errors"
	"fmt"
	"math/big"
)

// MaxAmount — предел для суммы и результата в минимальных единицах. Числа больше
// 2^53 JavaScript исказил бы, этот предел меньше с запасом.
const MaxAmount = 1_000_000_000_000_000

var (
	// ErrUnknownCurrency означает, что валюты нет в курсах на эту дату.
	ErrUnknownCurrency = errors.New("unknown currency")

	// ErrCurrencyNotSupported означает, что курс есть, но неизвестно, сколько у
	// валюты знаков после запятой. Догадка могла бы ошибиться в сто раз.
	ErrCurrencyNotSupported = errors.New("currency is not supported")

	// ErrAmountOutOfRange означает, что сумма или результат меньше нуля или больше MaxAmount.
	ErrAmountOutOfRange = errors.New("amount is out of range")
)

// tenge — тенге в виде курса к самому себе. В ответе источника его нет.
var tenge = Rate{Currency: "KZT", Scaled: 10_000, Quant: 1}

// Money — сумма в минимальных единицах валюты: 10050 USD — это 100,50 доллара.
type Money struct {
	Minor    int64
	Currency string
}

// Validate проверяет, что сумма в допустимых пределах.
func (m Money) Validate() error {
	if m.Minor < 0 || m.Minor > MaxAmount {
		return fmt.Errorf("%w: %d", ErrAmountOutOfRange, m.Minor)
	}
	return nil
}

// Convert пересчитывает сумму через тенге. Всё считается одной дробью и
// округляется один раз, половина вверх: если округлить ещё и сумму в тенге,
// часть результатов отличалась бы на единицу.
func (s Sheet) Convert(amount Money, to string) (Money, error) {
	if err := amount.Validate(); err != nil {
		return Money{}, err
	}
	source, sourceMinor, err := s.forConversion(amount.Currency)
	if err != nil {
		return Money{}, err
	}
	target, targetMinor, err := s.forConversion(to)
	if err != nil {
		return Money{}, err
	}

	// Произведение не помещается в int64: для 10^15 центов в нём 79 бит.
	num := product(amount.Minor, source.Scaled, target.Quant, targetMinor)
	den := product(target.Scaled, source.Quant, sourceMinor)

	// Половина вверх в целых числах: (2·num + den) / (2·den).
	num.Add(num.Lsh(num, 1), den)
	num.Quo(num, den.Lsh(den, 1))
	if !num.IsInt64() {
		return Money{}, fmt.Errorf("%w: result %s", ErrAmountOutOfRange, num)
	}

	result := Money{Minor: num.Int64(), Currency: to}
	if err := result.Validate(); err != nil {
		return Money{}, err
	}
	return result, nil
}

// forConversion возвращает курс валюты и число минимальных единиц в основной.
func (s Sheet) forConversion(currency string) (Rate, int64, error) {
	rate, ok := tenge, currency == tenge.Currency
	if !ok {
		rate, ok = s.Rate(currency)
	}
	if !ok {
		return Rate{}, 0, fmt.Errorf("%w: %s", ErrUnknownCurrency, currency)
	}
	digits, ok := MinorDigits(currency)
	if !ok {
		return Rate{}, 0, fmt.Errorf("%w: %s", ErrCurrencyNotSupported, currency)
	}
	minor := int64(1)
	for range digits {
		minor *= 10
	}
	return rate, minor, nil
}

// MinorDigits возвращает, сколько у валюты знаков после запятой, по ISO 4217.
// Здесь только валюты, которые источник публикует сейчас. Новую нужно добавить
// вручную, сверившись со стандартом.
func MinorDigits(currency string) (int, bool) {
	switch currency {
	case "JPY", "KRW", "VND":
		return 0, true
	case "KWD", "OMR":
		return 3, true
	case "KZT",
		"AED", "AMD", "AUD", "AZN", "BRL", "BYN", "CAD", "CHF", "CNY", "CZK", "DKK",
		"EGP", "EUR", "GBP", "GEL", "HKD", "HUF", "IDR", "ILS", "INR", "IRR", "KGS",
		"MDL", "MNT", "MXN", "MYR", "NOK", "PKR", "PLN", "QAR", "RON", "RUB", "SAR",
		"SEK", "SGD", "THB", "TJS", "TRY", "UAH", "USD", "UZS", "ZAR":
		return 2, true
	default:
		return 0, false
	}
}

func product(factors ...int64) *big.Int {
	result := big.NewInt(1)
	for _, f := range factors {
		result.Mul(result, big.NewInt(f))
	}
	return result
}
