package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/domain"
	"github.com/tenzy19/fxrates/internal/metrics"
)

type sourceFunc func(context.Context, domain.Date) (domain.Sheet, error)

func (f sourceFunc) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	return f(ctx, date)
}

func twoRates(_ context.Context, date domain.Date) (domain.Sheet, error) {
	return domain.NewSheet(date, []domain.Rate{
		{Currency: "USD", Name: "ДОЛЛАР США", Scaled: 4567300, Quant: 1},
		{Currency: "VND", Name: "ВЬЕТНАМСКИЙ ДОНГ", Scaled: 176400, Quant: 1000},
	})
}

// newTestHandler собирает настоящий сервис с поддельным источником.
func newTestHandler(t *testing.T, source sourceFunc, ttl time.Duration) (http.Handler, *bytes.Buffer) {
	t.Helper()

	logs := new(bytes.Buffer)
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(logs, nil)))
	m := metrics.New()
	service, err := app.New(m.WrapSource(source), logger, app.Settings{CacheTTL: ttl, CacheMaxDates: 10, SourceLimit: 8, FailurePause: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	m.WatchCache(service.Stats)
	return NewHandler(new(Health), service, logger, m), logs
}

func do(t *testing.T, handler http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	return rec
}

func TestRates(t *testing.T) {
	t.Parallel()

	handler, _ := newTestHandler(t, twoRates, time.Hour)
	tests := []struct {
		target string
		want   string
	}{
		{
			"/v1/rates?date=2026-12-28",
			`{"rate_date":"2026-12-28","stale":false,"rates":[` +
				`{"currency":"USD","name":"ДОЛЛАР США","rate":"456.73","quant":1,"digits":2},` +
				`{"currency":"VND","name":"ВЬЕТНАМСКИЙ ДОНГ","rate":"17.64","quant":1000,"digits":0}]}`,
		},
		{
			"/v1/rates/USD?date=2026-12-28",
			`{"rate_date":"2026-12-28","stale":false,"currency":"USD","name":"ДОЛЛАР США","rate":"456.73","quant":1,"digits":2}`,
		},
		{
			"/v1/rates/vnd?date=2026-12-28",
			`{"rate_date":"2026-12-28","stale":false,"currency":"VND","name":"ВЬЕТНАМСКИЙ ДОНГ","rate":"17.64","quant":1000,"digits":0}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			t.Parallel()

			rec := do(t, handler, tt.target)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
				t.Errorf("got %d %s", rec.Code, rec.Header().Get("Content-Type"))
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.want {
				t.Errorf("body:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// По null клиент понимает, что пересчитать валюту сервис откажется.
func TestUnsupportedCurrencyHasNoDigits(t *testing.T) {
	t.Parallel()

	source := func(_ context.Context, date domain.Date) (domain.Sheet, error) {
		return domain.NewSheet(date, []domain.Rate{{Currency: "XDR", Name: "СДР", Scaled: 6068500, Quant: 1}})
	}
	handler, _ := newTestHandler(t, source, time.Hour)
	if body := do(t, handler, "/v1/rates/XDR").Body.String(); !strings.Contains(body, `"digits":null`) {
		t.Errorf("body = %s, want digits null", body)
	}
}

func TestPageIsServedAtRoot(t *testing.T) {
	t.Parallel()

	handler, _ := newTestHandler(t, twoRates, time.Hour)
	if rec := do(t, handler, "/"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Errorf("GET / = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	// Остальные адреса, похожие на страницу, — обычная ошибка API.
	for _, path := range []string{"/index.html", "/static/app.js", "/app.js/", "/favicon.ico"} {
		if rec := do(t, handler, path); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"unknown_path"`) {
			t.Errorf("GET %s = %d %s, want 404 unknown_path", path, rec.Code, rec.Body)
		}
	}
}

func TestRatesWithoutDateAreForToday(t *testing.T) {
	t.Parallel()

	almaty, err := time.LoadLocation("Asia/Almaty")
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandler(t, twoRates, time.Hour)

	before := domain.DateOf(time.Now().In(almaty)).String()
	body := do(t, handler, "/v1/rates").Body.String()
	after := domain.DateOf(time.Now().In(almaty)).String()

	if !strings.Contains(body, before) && !strings.Contains(body, after) {
		t.Errorf("body = %s, want rates for %s", body, after)
	}
}

func TestStaleRatesAreMarked(t *testing.T) {
	t.Parallel()

	fail := false
	source := func(ctx context.Context, date domain.Date) (domain.Sheet, error) {
		if fail {
			return domain.Sheet{}, errors.New("down")
		}
		return twoRates(ctx, date)
	}
	handler, logs := newTestHandler(t, source, time.Nanosecond) // запись устаревает сразу
	target := "/v1/rates/USD"
	do(t, handler, target)
	fail = true

	rec := do(t, handler, target)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stale":true`) {
		t.Errorf("got %d %s, want 200 with stale rates", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "serving stale rates") {
		t.Error("stale answer is not in the log")
	}
	if body := do(t, handler, "/metrics").Body.String(); !strings.Contains(body, "\nfxrates_stale_responses_total 1\n") {
		t.Error("stale answer is not in the metrics")
	}
}

func TestProblems(t *testing.T) {
	t.Parallel()

	noRates := func(context.Context, domain.Date) (domain.Sheet, error) {
		return domain.Sheet{}, domain.ErrNoRates
	}
	down := func(context.Context, domain.Date) (domain.Sheet, error) {
		return domain.Sheet{}, errors.New("dial tcp 10.0.0.1: secret detail")
	}

	xdrOnly := func(_ context.Context, date domain.Date) (domain.Sheet, error) {
		return domain.NewSheet(date, []domain.Rate{{Currency: "XDR", Scaled: 6068500, Quant: 1}})
	}

	tests := []struct {
		name     string
		source   sourceFunc
		target   string
		wantCode int
		want     string
	}{
		{"неизвестный путь", twoRates, "/nope", 404, "unknown_path"},
		{"забыли валюту", twoRates, "/v1/rates/", 404, "unknown_path"},
		{"нет такого дня", twoRates, "/v1/rates?date=2026-02-31", 400, "invalid_date"},
		{"другой формат даты", twoRates, "/v1/rates?date=28.12.2026", 400, "invalid_date"},
		{"пустая дата", twoRates, "/v1/rates?date=", 400, "invalid_date"},
		{"нет такой валюты", twoRates, "/v1/rates/XXX", 404, "unknown_currency"},
		{"тенге в курсах нет", twoRates, "/v1/rates/KZT", 404, "unknown_currency"},
		{"на дату нет данных", noRates, "/v1/rates?date=2026-12-28", 404, "rates_not_found"},
		{"слишком далёкая дата", twoRates, "/v1/rates?date=9999-12-31", 404, "rates_not_found"},
		{"источник недоступен", down, "/v1/rates", 502, "source_unavailable"},
		{"конвертация: нет такой валюты", twoRates, "/v1/convert?from=XXX&to=KZT&amount=1", 404, "unknown_currency"},
		{"конвертация: валюта без копеек", xdrOnly, "/v1/convert?from=XDR&to=KZT&amount=1", 422, "currency_not_supported"},
		{"конвертация: огромный результат", twoRates, "/v1/convert?from=USD&to=KZT&amount=1000000000000000", 400, "invalid_amount"},
		{"конвертация: источник недоступен", down, "/v1/convert?from=USD&to=KZT&amount=1", 502, "source_unavailable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler, logs := newTestHandler(t, tt.source, time.Hour)
			rec := do(t, handler, tt.target)

			var got struct {
				Status    int    `json:"status"`
				Code      string `json:"code"`
				RequestID string `json:"request_id"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("body %q: %v", rec.Body, err)
			}
			if rec.Code != tt.wantCode || got.Status != tt.wantCode || got.Code != tt.want {
				t.Errorf("got %d %+v, want %d %s", rec.Code, got, tt.wantCode, tt.want)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("Content-Type = %q", ct)
			}
			if got.RequestID == "" || got.RequestID != rec.Header().Get("X-Request-Id") {
				t.Errorf("request_id %q does not match the header %q", got.RequestID, rec.Header().Get("X-Request-Id"))
			}
			if !strings.Contains(logs.String(), got.RequestID) {
				t.Error("request_id is not in the log")
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Errorf("internal details leaked to the client: %s", rec.Body)
			}
			if tt.wantCode == http.StatusBadGateway && !strings.Contains(logs.String(), "secret detail") {
				t.Error("cause of the failure is not in the log")
			}
		})
	}
}

func TestOtherMethodsAreRefused(t *testing.T) {
	t.Parallel()

	handler, _ := newTestHandler(t, twoRates, time.Hour)
	for _, path := range []string{"/", "/app.js", "/healthz", "/readyz", "/metrics", "/v1/rates", "/v1/rates/USD", "/v1/convert"} {
		for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodOptions} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, nil))

			if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"code":"method_not_allowed"`) {
				t.Errorf("%s %s: got %d %s, want 405 method_not_allowed", method, path, rec.Code, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("%s %s: Content-Type = %q", method, path, ct)
			}
			if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
				t.Errorf("%s %s: Allow = %q", method, path, allow)
			}
		}

		// HEAD обслуживает тот же маршрут, что и GET.
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodHead, path, nil))
		if rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("HEAD %s is refused", path)
		}
	}
}

func TestMetricsCountRequests(t *testing.T) {
	t.Parallel()

	source := func(ctx context.Context, date domain.Date) (domain.Sheet, error) {
		if date.Day == 1 {
			return domain.Sheet{}, errors.New("down")
		}
		return twoRates(ctx, date)
	}
	handler, _ := newTestHandler(t, source, time.Hour)
	for _, target := range []string{
		"/v1/rates/USD?date=2026-12-28", // курсов ещё нет, идём в источник
		"/v1/rates/USD?date=2026-12-28", // из кеша
		"/v1/rates/XXX?date=2026-12-28", // из кеша, но такой валюты нет
		"/v1/rates/USD?date=2026-12-01", // источник не ответил
		"/v1/rates/USD?date=9999-12-31", // слишком далеко, до кеша не дошло
		"/healthz",                      // служебные запросы не считаем
		"/random-1",                     // все неизвестные пути — один ряд
		"/random-2",
	} {
		do(t, handler, target)
	}

	body := do(t, handler, "/metrics").Body.String()
	const route = `route="GET /v1/rates/{currency}"`
	for _, line := range []string{
		`fxrates_http_request_duration_seconds_count{code="200",` + route + `} 2`,
		`fxrates_http_request_duration_seconds_count{code="404",` + route + `} 2`,
		`fxrates_http_request_duration_seconds_count{code="502",` + route + `} 1`,
		`fxrates_http_request_duration_seconds_count{code="404",route="/"} 2`,
		`fxrates_cache_lookups_total{result="hit"} 2`,
		`fxrates_cache_lookups_total{result="miss"} 2`,
		`fxrates_source_request_duration_seconds_count{result="ok"} 1`,
		`fxrates_source_request_duration_seconds_count{result="error"} 1`,
		`fxrates_stale_responses_total 0`,
	} {
		if !strings.Contains(body, "\n"+line+"\n") {
			t.Errorf("no line %q", line)
		}
	}
	for _, leaked := range []string{"USD", "XXX", "healthz", "random"} {
		if strings.Contains(body, leaked) {
			t.Errorf("metrics mention %s: every new path would create a new series", leaked)
		}
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	t.Parallel()

	logs := new(bytes.Buffer)
	a := &api{logger: slog.New(NewLogHandler(slog.NewJSONHandler(logs, nil))), metrics: metrics.New()}
	handler := a.handle(func(http.ResponseWriter, *http.Request) error { panic("secret boom") })

	rec := do(t, handler, "/")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"code":"internal"`) {
		t.Errorf("got %d %s, want 500 internal", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("panic text leaked to the client: %s", rec.Body)
	}
	if !strings.Contains(logs.String(), "secret boom") {
		t.Error("panic is not in the log")
	}
}

func TestBusyAsksToRetryLater(t *testing.T) {
	t.Parallel()

	a := &api{logger: slog.New(slog.DiscardHandler), metrics: metrics.New()}
	handler := a.handle(func(http.ResponseWriter, *http.Request) error { return app.ErrBusy })

	rec := do(t, handler, "/")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"busy"`) {
		t.Errorf("got %d %s, want 503 busy", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After = %q, want 1", got)
	}
}

func TestClientLeft(t *testing.T) {
	t.Parallel()

	handler, logs := newTestHandler(t, twoRates, time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/rates?date=9999-12-31", nil))

	if rec.Body.Len() != 0 {
		t.Errorf("wrote %q to a client that left", rec.Body)
	}
	if !strings.Contains(logs.String(), `"status":499`) {
		t.Errorf("log = %s, want status 499", logs)
	}
}
