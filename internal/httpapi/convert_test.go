package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

func TestConvert(t *testing.T) {
	t.Parallel()

	handler, _ := newTestHandler(t, twoRates, time.Hour)
	const want = `{"from":"USD","to":"KZT","amount":10050,"result":4590137,"rate_date":"2026-12-28","stale":false}`

	for _, target := range []string{
		"/v1/convert?from=USD&to=KZT&amount=10050&date=2026-12-28",
		"/v1/convert?from=usd&to=kzt&amount=10050&date=2026-12-28",
	} {
		rec := do(t, handler, target)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
			t.Errorf("%s:\n got %d %s\nwant 200 %s", target, rec.Code, rec.Body, want)
		}
	}
}

func TestConvertMarksStaleRates(t *testing.T) {
	t.Parallel()

	fail := false
	source := func(ctx context.Context, date domain.Date) (domain.Sheet, error) {
		if fail {
			return domain.Sheet{}, errors.New("down")
		}
		return twoRates(ctx, date)
	}
	handler, _ := newTestHandler(t, source, time.Nanosecond) // запись устаревает сразу
	do(t, handler, "/v1/rates")
	fail = true

	rec := do(t, handler, "/v1/convert?from=USD&to=KZT&amount=100")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stale":true`) {
		t.Errorf("got %d %s, want 200 with stale rates", rec.Code, rec.Body)
	}
}

func TestBadConvertRequestDoesNotReachSource(t *testing.T) {
	t.Parallel()

	source := func(context.Context, domain.Date) (domain.Sheet, error) {
		t.Error("source was asked")
		return domain.Sheet{}, errors.New("down")
	}
	handler, _ := newTestHandler(t, source, time.Hour)

	for query, wantCode := range map[string]string{
		"":                           "invalid_request",
		"to=KZT&amount=1":            "invalid_request",
		"from=USD&amount=1":          "invalid_request",
		"from=USD&to=KZT":            "invalid_amount",
		"from=USD&to=KZT&amount=":    "invalid_amount",
		"from=USD&to=KZT&amount=1.5": "invalid_amount",
		"from=USD&to=KZT&amount=1e3": "invalid_amount",
		"from=USD&to=KZT&amount=-1":  "invalid_amount",
		"from=USD&to=KZT&amount=99999999999999999999": "invalid_amount", // больше int64
		"from=USD&to=KZT&amount=1000000000000001":     "invalid_amount", // 10^15 + 1
		"from=USD&to=KZT&amount=1&date=2026-02-31":    "invalid_date",
	} {
		rec := do(t, handler, "/v1/convert?"+query)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"`+wantCode+`"`) {
			t.Errorf("%q: got %d %s, want 400 %s", query, rec.Code, rec.Body, wantCode)
		}
	}
}
