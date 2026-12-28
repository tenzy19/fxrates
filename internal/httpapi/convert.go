package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/tenzy19/fxrates/internal/domain"
)

// convertResponse хранит суммы в минимальных единицах своих валют.
type convertResponse struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Amount int64  `json:"amount"`
	Result int64  `json:"result"`
	asOf
}

// convert отвечает на GET /v1/convert.
func (a *api) convert(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	from, to := strings.ToUpper(query.Get("from")), strings.ToUpper(query.Get("to"))
	if from == "" || to == "" {
		return errInvalidRequest
	}
	minor, err := strconv.ParseInt(query.Get("amount"), 10, 64)
	if err != nil {
		return errInvalidAmount
	}
	amount := domain.Money{Minor: minor, Currency: from}
	// Convert проверит сумму ещё раз, но с неверной незачем ходить в источник.
	if err := amount.Validate(); err != nil {
		return err
	}

	result, err := a.load(r)
	if err != nil {
		return err
	}
	converted, err := result.Sheet.Convert(amount, to)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, "application/json", convertResponse{
		From:   from,
		To:     to,
		Amount: amount.Minor,
		Result: converted.Minor,
		asOf:   newAsOf(result),
	})
}
