// Package metrics измеряет запросы, кеш и походы в источник и отдаёт числа в
// формате Prometheus.
package metrics

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/domain"
)

// Границы в секундах. Ответ из кеша занимает меньше миллисекунды, источник обычно
// отвечает за 0,1–0,2 с, а срок похода по умолчанию 3 с: всё, что дольше, — таймауты.
var buckets = []float64{.001, .005, .025, .1, .25, .5, 1, 2, 3, 5, 10}

// Metrics хранит метрики в своём реестре, а не в общем на весь процесс: так
// тесты не мешают друг другу.
type Metrics struct {
	registry *prometheus.Registry
	requests *prometheus.HistogramVec
	fetches  *prometheus.HistogramVec
}

// New создаёт метрики запросов и источника, а также стандартные для Go и процесса.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "fxrates_http_request_duration_seconds",
			Help:    "Time to answer an API request.",
			Buckets: buckets,
		}, []string{"route", "code"}),
		fetches: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "fxrates_source_request_duration_seconds",
			Help:    "Time to get rates from the source, retries included.",
			Buckets: buckets,
		}, []string{"result"}),
	}
	m.registry.MustRegister(
		m.requests,
		m.fetches,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	// Ряды заводим сразу с нулём. Иначе первая ошибка источника появилась бы уже
	// со значением 1, и rate() не увидел бы роста.
	for _, result := range []string{resultOK, resultNoRates, resultError} {
		m.fetches.WithLabelValues(result)
	}
	return m
}

// Handler отвечает на GET /metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ObserveRequest записывает один ответ. route — шаблон маршрута, а не путь из
// запроса: иначе каждый выдуманный клиентом путь создавал бы новый ряд.
func (m *Metrics) ObserveRequest(route string, code int, duration time.Duration) {
	m.requests.WithLabelValues(route, strconv.Itoa(code)).Observe(duration.Seconds())
}

// WatchCache показывает счётчики кеша. Их ведёт сам сервис, здесь они только читаются.
func (m *Metrics) WatchCache(stats func() app.Stats) {
	lookups := func(result string, value func(app.Stats) uint64) prometheus.Collector {
		return prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "fxrates_cache_lookups_total",
			Help:        "Cache lookups by result. A miss may join a source request that is already running.",
			ConstLabels: prometheus.Labels{"result": result},
		}, func() float64 { return float64(value(stats())) })
	}
	m.registry.MustRegister(
		lookups("hit", func(s app.Stats) uint64 { return s.Hits }),
		lookups("miss", func(s app.Stats) uint64 { return s.Misses }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "fxrates_stale_responses_total",
			Help: "Answers with saved rates because fresh ones could not be fetched.",
		}, func() float64 { return float64(stats().Stale) }),
	)
}

const (
	resultOK      = "ok"
	resultNoRates = "no_rates"
	resultError   = "error"
)

// WrapSource измеряет каждый поход в источник, ничего в нём не меняя.
func (m *Metrics) WrapSource(next app.RateSource) app.RateSource {
	return timedSource{next: next, duration: m.fetches}
}

type timedSource struct {
	next     app.RateSource
	duration *prometheus.HistogramVec
}

func (s timedSource) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	start := time.Now()
	sheet, err := s.next.Fetch(ctx, date)

	result := resultOK
	switch {
	case errors.Is(err, domain.ErrNoRates): // источник ответил, это не сбой
		result = resultNoRates
	case err != nil:
		result = resultError
	}
	s.duration.WithLabelValues(result).Observe(time.Since(start).Seconds())
	return sheet, err
}
