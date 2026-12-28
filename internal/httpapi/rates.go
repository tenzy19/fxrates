package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/domain"
	"github.com/tenzy19/fxrates/internal/metrics"
)

type api struct {
	rates   *app.Service
	logger  *slog.Logger
	metrics *metrics.Metrics
}

// rateInfo отдаёт курс строкой: число клиент мог бы превратить в неточное дробное.
type rateInfo struct {
	Currency string `json:"currency"`
	Name     string `json:"name"`
	Rate     string `json:"rate"`
	Quant    int64  `json:"quant"`
	Digits   *int   `json:"digits"` // null, если валюту нельзя пересчитать
}

// asOf говорит, на какую дату курсы и могли ли они устареть.
type asOf struct {
	RateDate string `json:"rate_date"`
	Stale    bool   `json:"stale"`
}

type ratesResponse struct {
	asOf
	Rates []rateInfo `json:"rates"`
}

type rateResponse struct {
	asOf
	rateInfo
}

// listRates отвечает на GET /v1/rates.
func (a *api) listRates(w http.ResponseWriter, r *http.Request) error {
	result, err := a.load(r)
	if err != nil {
		return err
	}

	rates := result.Sheet.Rates()
	infos := make([]rateInfo, 0, len(rates))
	for _, rate := range rates {
		infos = append(infos, newRateInfo(rate))
	}
	return writeJSON(w, http.StatusOK, "application/json", ratesResponse{newAsOf(result), infos})
}

// getRate отвечает на GET /v1/rates/{currency}.
func (a *api) getRate(w http.ResponseWriter, r *http.Request) error {
	result, err := a.load(r)
	if err != nil {
		return err
	}

	rate, ok := result.Sheet.Rate(strings.ToUpper(r.PathValue("currency")))
	if !ok {
		return domain.ErrUnknownCurrency
	}
	return writeJSON(w, http.StatusOK, "application/json", rateResponse{newAsOf(result), newRateInfo(rate)})
}

// load берёт курсы на дату из запроса, а без неё — текущие.
func (a *api) load(r *http.Request) (app.Result, error) {
	query := r.URL.Query()
	if !query.Has("date") {
		return a.rates.CurrentRates(r.Context())
	}
	date, err := domain.ParseDate(query.Get("date"))
	if err != nil {
		return app.Result{}, errInvalidDate
	}
	return a.rates.RatesOn(r.Context(), date)
}

func newAsOf(result app.Result) asOf {
	return asOf{RateDate: result.Sheet.Date().String(), Stale: result.Stale}
}

func newRateInfo(r domain.Rate) rateInfo {
	info := rateInfo{Currency: r.Currency, Name: r.Name, Rate: r.Decimal(), Quant: r.Quant}
	if digits, ok := domain.MinorDigits(r.Currency); ok {
		info.Digits = &digits
	}
	return info
}

// problem — ошибка, которую можно показать клиенту.
type problem struct {
	status int
	code   string
	title  string
}

func (p problem) Error() string { return p.code }

var (
	errInvalidRequest    = problem{http.StatusBadRequest, "invalid_request", "Parameters from and to are required"}
	errInvalidAmount     = problem{http.StatusBadRequest, "invalid_amount", "Amount and result must be whole numbers of minor units from 0 to 10^15"}
	errNotSupported      = problem{http.StatusUnprocessableEntity, "currency_not_supported", "This currency cannot be converted"}
	errInvalidDate       = problem{http.StatusBadRequest, "invalid_date", "Date must be a real day like 2026-12-28"}
	errUnknownCurrency   = problem{http.StatusNotFound, "unknown_currency", "No rate for this currency on this date"}
	errRatesNotFound     = problem{http.StatusNotFound, "rates_not_found", "No rates for this date"}
	errUnknownPath       = problem{http.StatusNotFound, "unknown_path", "There is nothing at this path"}
	errWrongMethod       = problem{http.StatusMethodNotAllowed, "method_not_allowed", "Only GET and HEAD are allowed here"}
	errBusy              = problem{http.StatusServiceUnavailable, "busy", "Too many different dates at once, try again later"}
	errSourceUnavailable = problem{http.StatusBadGateway, "source_unavailable", "Rates source is unavailable"}
	errInternal          = problem{http.StatusInternalServerError, "internal", "Internal error"}
)

// problemFor выбирает ответ на ошибку. Всё незнакомое становится 500 без подробностей.
func problemFor(err error) problem {
	var p problem
	switch {
	case errors.As(err, &p):
		return p
	case errors.Is(err, domain.ErrNoRates):
		return errRatesNotFound
	case errors.Is(err, domain.ErrUnknownCurrency):
		return errUnknownCurrency
	case errors.Is(err, domain.ErrCurrencyNotSupported):
		return errNotSupported
	case errors.Is(err, domain.ErrAmountOutOfRange):
		return errInvalidAmount
	case errors.Is(err, app.ErrBusy):
		return errBusy
	case errors.Is(err, app.ErrSourceUnavailable):
		return errSourceUnavailable
	default:
		return errInternal
	}
}

// write отдаёт ошибку в формате RFC 9457.
func (p problem) write(w http.ResponseWriter, requestID string) error {
	if p == errBusy {
		w.Header().Set("Retry-After", "1") // в секундах
	}
	return writeJSON(w, p.status, "application/problem+json", struct {
		Type      string `json:"type"`
		Title     string `json:"title"`
		Status    int    `json:"status"`
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}{"about:blank", p.title, p.status, p.code, requestID})
}

// writeJSON сначала собирает ответ целиком: если собрать не вышло, ещё можно
// честно ответить 500.
func writeJSON(w http.ResponseWriter, status int, contentType string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	// Ошибка записи означает, что клиент уже ушёл. Делать с ней нечего.
	_, _ = w.Write(append(body, '\n'))
	return nil
}
