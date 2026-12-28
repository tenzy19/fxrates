package metrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/domain"
)

type sourceFunc func(context.Context, domain.Date) (domain.Sheet, error)

func (f sourceFunc) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	return f(ctx, date)
}

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics = %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func wantLines(t *testing.T, body string, lines ...string) {
	t.Helper()

	for _, line := range lines {
		if !strings.Contains(body, "\n"+line+"\n") {
			t.Errorf("no line %q in:\n%s", line, body)
		}
	}
}

func TestSourceSeriesStartFromZero(t *testing.T) {
	t.Parallel()

	wantLines(t, scrape(t, New()),
		`fxrates_source_request_duration_seconds_count{result="ok"} 0`,
		`fxrates_source_request_duration_seconds_count{result="no_rates"} 0`,
		`fxrates_source_request_duration_seconds_count{result="error"} 0`,
	)
}

func TestWrapSourceMeasuresAndChangesNothing(t *testing.T) {
	t.Parallel()

	date := domain.Date{Year: 2026, Month: time.December, Day: 28}
	sheet, err := domain.NewSheet(date, []domain.Rate{{Currency: "USD", Scaled: 4567300, Quant: 1}})
	if err != nil {
		t.Fatal(err)
	}
	down := errors.New("down")

	m := New()
	for _, wantErr := range []error{nil, nil, domain.ErrNoRates, down} {
		source := m.WrapSource(sourceFunc(func(_ context.Context, got domain.Date) (domain.Sheet, error) {
			if got != date {
				t.Errorf("source got date %s, want %s", got, date)
			}
			return sheet, wantErr
		}))
		got, err := source.Fetch(t.Context(), date)
		if !errors.Is(err, wantErr) || got.Date() != date {
			t.Errorf("Fetch() = %s, %v, want %s, %v", got.Date(), err, date, wantErr)
		}
	}

	wantLines(t, scrape(t, m),
		`fxrates_source_request_duration_seconds_count{result="ok"} 2`,
		`fxrates_source_request_duration_seconds_count{result="no_rates"} 1`,
		`fxrates_source_request_duration_seconds_count{result="error"} 1`,
	)
}

func TestRequestDurationIsInSeconds(t *testing.T) {
	t.Parallel()

	m := New()
	m.ObserveRequest("GET /v1/rates", http.StatusOK, 1500*time.Millisecond)
	wantLines(t, scrape(t, m),
		`fxrates_http_request_duration_seconds_sum{code="200",route="GET /v1/rates"} 1.5`,
		`fxrates_http_request_duration_seconds_bucket{code="200",route="GET /v1/rates",le="1"} 0`,
		`fxrates_http_request_duration_seconds_bucket{code="200",route="GET /v1/rates",le="2"} 1`,
	)
}

func TestWatchCacheReadsCurrentValues(t *testing.T) {
	t.Parallel()

	stats := app.Stats{Hits: 1}
	m := New()
	m.WatchCache(func() app.Stats { return stats })
	stats = app.Stats{Hits: 5, Misses: 3, Stale: 2}

	wantLines(t, scrape(t, m),
		`fxrates_cache_lookups_total{result="hit"} 5`,
		`fxrates_cache_lookups_total{result="miss"} 3`,
		`fxrates_stale_responses_total 2`,
	)
}
