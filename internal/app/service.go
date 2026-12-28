// Package app решает, что ответить на вопрос о курсах: взять из кеша, сходить
// в источник или отдать сохранённое, если источник недоступен.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"
	_ "time/tzdata" // в минимальном образе Docker базы часовых поясов может не быть

	"github.com/tenzy19/fxrates/internal/domain"
	"github.com/tenzy19/fxrates/internal/flight"
)

// Вне этого окна источник не спрашиваем: курсов там заведомо нет, а перебором
// дат можно было бы нагрузить источник и вымыть кеш.
const maxDaysAhead = 30

var earliestDate = domain.Date{Year: 1999, Month: time.July, Day: 1}

// ErrSourceUnavailable означает, что источник не ответил и сохранённых курсов нет.
var ErrSourceUnavailable = errors.New("source is unavailable")

// RateSource отдаёт курсы на дату. Если курсов на дату нет, ошибка содержит
// domain.ErrNoRates. Любая другая ошибка означает, что узнать не удалось.
//
// Срок ожидания обязан ограничить сам источник: переданный контекст не отменяется.
type RateSource interface {
	Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error)
}

// Settings задаёт правила кеша.
type Settings struct {
	CacheTTL      time.Duration
	CacheMaxDates int
}

// Result — курсы и признак того, что они могли устареть.
type Result struct {
	Sheet domain.Sheet
	Stale bool
}

// Service безопасен для одновременного использования.
type Service struct {
	source   RateSource
	logger   *slog.Logger
	ttl      time.Duration
	location *time.Location
	cache    *cache
	flight   flight.Group[*entry]

	hits, misses, staleAnswers atomic.Uint64
}

// Stats — сколько раз с момента запуска ответ нашёлся в кеше, не нашёлся и был
// отдан устаревшим из-за сбоя источника.
type Stats struct {
	Hits, Misses, Stale uint64
}

// New создаёт сервис. Дни считаются по времени Алматы.
func New(source RateSource, logger *slog.Logger, settings Settings) (*Service, error) {
	location, err := time.LoadLocation("Asia/Almaty")
	if err != nil {
		return nil, fmt.Errorf("load time zone: %w", err)
	}
	return &Service{
		source:   source,
		logger:   logger,
		ttl:      settings.CacheTTL,
		location: location,
		cache:    newCache(settings.CacheMaxDates),
	}, nil
}

// Stats возвращает счётчики для метрик.
func (s *Service) Stats() Stats {
	return Stats{Hits: s.hits.Load(), Misses: s.misses.Load(), Stale: s.staleAnswers.Load()}
}

// RatesOn возвращает курсы ровно на указанную дату. Другой датой её не подменяет
// даже при сбое источника.
func (s *Service) RatesOn(ctx context.Context, date domain.Date) (Result, error) {
	if date.Compare(earliestDate) < 0 || date.Compare(s.today().AddDays(maxDaysAhead)) > 0 {
		return Result{}, domain.ErrNoRates
	}

	if e, ok := s.fresh(date); ok {
		s.hits.Add(1)
		return e.result()
	}
	s.misses.Add(1)

	e, err := s.flight.Do(ctx, date.String(), func(ctx context.Context) (*entry, error) {
		// Пока мы шли от первой проверки сюда, предыдущий общий запрос мог
		// закончиться и заполнить кеш. Без второй проверки ушёл бы лишний запрос.
		if e, ok := s.fresh(date); ok {
			return e, nil
		}
		return s.fetch(ctx, date)
	})
	if err == nil {
		return e.result()
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err() // клиент ушёл, отвечать некому
	}

	if e, ok := s.cache.get(date); ok && !e.empty {
		return s.stale(ctx, date, e), nil
	}
	return Result{}, fmt.Errorf("%w: %w", ErrSourceUnavailable, err)
}

// CurrentRates возвращает курсы на сегодня. Если источник недоступен, а на сегодня
// ничего не сохранено, берёт самую свежую из прошлых дат.
func (s *Service) CurrentRates(ctx context.Context) (Result, error) {
	today := s.today()
	result, err := s.RatesOn(ctx, today)
	if errors.Is(err, ErrSourceUnavailable) {
		if e, ok := s.cache.latestBefore(today); ok {
			return s.stale(ctx, today, e), nil
		}
	}
	return result, err
}

func (s *Service) fetch(ctx context.Context, date domain.Date) (*entry, error) {
	// Время берём до запроса: ответ, начатый до полуночи, не должен считаться
	// полученным после окончания дня.
	e := &entry{fetchedAt: time.Now()}

	sheet, err := s.source.Fetch(ctx, date)
	switch {
	case err == nil:
		e.sheet = sheet
	case errors.Is(err, domain.ErrNoRates):
		e.empty = true
	default:
		s.logger.WarnContext(ctx, "source failed", "date", date.String(), "error", err)
		return nil, err
	}
	s.cache.put(date, e)
	return e, nil
}

// fresh ищет в кеше запись, которой ещё можно верить без оговорок. Полученная
// после окончания своего дня не устаревает, остальные живут ttl.
func (s *Service) fresh(date domain.Date) (*entry, bool) {
	e, ok := s.cache.get(date)
	if !ok {
		return nil, false
	}
	final := domain.DateOf(e.fetchedAt.In(s.location)).Compare(date) > 0
	return e, final || time.Since(e.fetchedAt) < s.ttl
}

func (s *Service) stale(ctx context.Context, requested domain.Date, e *entry) Result {
	s.staleAnswers.Add(1)
	s.logger.WarnContext(ctx, "serving stale rates",
		"requested_date", requested.String(),
		"rate_date", e.sheet.Date().String(),
		"fetched_at", e.fetchedAt.UTC(),
	)
	return Result{Sheet: e.sheet, Stale: true}
}

func (s *Service) today() domain.Date {
	return domain.DateOf(time.Now().In(s.location))
}

func (e *entry) result() (Result, error) {
	if e.empty {
		return Result{}, domain.ErrNoRates
	}
	return Result{Sheet: e.sheet}, nil
}
