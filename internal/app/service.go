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

const (
	// Вне этого окна источник не спрашиваем: курсов там заведомо нет.
	maxDaysAhead = 30

	// Сколько ждать свободного места в очереди к источнику. Срок отдельный от
	// похода: иначе запрос, простоявший в очереди, получал бы место, когда времени
	// на ответ уже не осталось, и под нагрузкой не успевал бы никто.
	maxQueueWait = time.Second
)

var earliestDate = domain.Date{Year: 1999, Month: time.July, Day: 1}

// ErrSourceUnavailable означает, что источник не ответил и сохранённых курсов нет.
var ErrSourceUnavailable = errors.New("source is unavailable")

// ErrBusy означает, что все места для походов в источник заняты и за отведённое
// время не освободились. Сам источник при этом может быть исправен.
var ErrBusy = errors.New("too many dates are being fetched")

// RateSource отдаёт курсы на дату. Если курсов на дату нет, ошибка содержит
// domain.ErrNoRates. Любая другая ошибка означает, что узнать не удалось.
//
// Срок ожидания обязан ограничить сам источник: переданный контекст не отменяется.
type RateSource interface {
	Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error)
}

// Settings задаёт правила кеша и обращения с источником.
type Settings struct {
	CacheTTL      time.Duration
	CacheMaxDates int
	SourceLimit   int           // сколько дат, кроме сегодняшней, можно запрашивать одновременно
	FailurePause  time.Duration // сколько после сбоя отдавать сохранённое, не спрашивая источник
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
	slots    chan struct{} // занятые места для походов в источник
	pauses   *pauses

	hits, misses, staleAnswers atomic.Uint64
}

// Stats — сколько раз с момента запуска ответ нашёлся в кеше, не нашёлся и был
// отдан сохранённым вместо свежего.
type Stats struct {
	Hits, Misses, Stale uint64
}

// New создаёт сервис. Дни считаются по времени Алматы.
func New(source RateSource, logger *slog.Logger, settings Settings) (*Service, error) {
	if settings.SourceLimit <= 0 || settings.FailurePause <= 0 {
		return nil, errors.New("source limit and failure pause must be positive")
	}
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
		slots:    make(chan struct{}, settings.SourceLimit),
		pauses:   newPauses(settings.FailurePause),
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
	return s.rates(ctx, date, s.saved)
}

// CurrentRates возвращает курсы на сегодня. Если источник недоступен, а на сегодня
// ничего не сохранено, берёт самую свежую из прошлых дат.
func (s *Service) CurrentRates(ctx context.Context) (Result, error) {
	return s.rates(ctx, s.today(), func(today domain.Date) (*entry, bool) {
		if e, ok := s.saved(today); ok {
			return e, true
		}
		return s.cache.latestBefore(today)
	})
}

// rates отвечает из кеша или идёт в источник. Функция spare ищет сохранённые курсы,
// которые можно отдать, если источник не ответит.
func (s *Service) rates(ctx context.Context, date domain.Date, spare func(domain.Date) (*entry, bool)) (Result, error) {
	if e, ok := s.fresh(date); ok {
		s.hits.Add(1)
		return e.result()
	}
	s.misses.Add(1)

	old, haveOld := spare(date)
	if haveOld && s.pauses.active(date) {
		return s.stale(ctx, date, old), nil
	}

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

	if haveOld {
		return s.stale(ctx, date, old), nil
	}
	return Result{}, err
}

func (s *Service) fetch(ctx context.Context, date domain.Date) (*entry, error) {
	s.pauses.extend(date)

	// Сегодняшняя дата места не ждёт: её спрашивают чаще всего, и чужой перебор
	// старых дат не должен ей мешать. Одновременный запрос по ней всегда один.
	if date != s.today() {
		if err := s.takeSlot(ctx); err != nil {
			s.pauses.expire(date)
			return nil, err
		}
		defer func() { <-s.slots }()
	}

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
		s.pauses.start(date)
		s.logger.WarnContext(ctx, "source failed", "date", date.String(), "error", err)
		return nil, fmt.Errorf("%w: %w", ErrSourceUnavailable, err)
	}
	s.pauses.stop(date)
	s.cache.put(date, e)
	return e, nil
}

// takeSlot занимает место для похода в источник. Разных дат около десяти тысяч,
// и без предела их перебор превратился бы в столько же одновременных запросов.
func (s *Service) takeSlot(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, maxQueueWait)
	defer cancel()

	select {
	case s.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ErrBusy
	}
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

// saved ищет сохранённые курсы на дату, пусть и устаревшие. «Данных нет» не
// подходит: с тех пор их могли опубликовать.
func (s *Service) saved(date domain.Date) (*entry, bool) {
	e, ok := s.cache.get(date)
	return e, ok && !e.empty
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
