package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

// Часы в synctest начинаются с полуночи 01.01.2000 UTC. В Алматы это 6 утра,
// смещение тогда было +06, поэтому сутки там сменяются в 18:00 UTC.
var today = jan(1)

const (
	ttl         = 10 * time.Minute
	pause       = 30 * time.Second
	sourceLimit = 8
)

var errDown = errors.New("source is down")

// fakeSource — источник, которым управляет тест.
type fakeSource struct {
	delay time.Duration

	mu        sync.Mutex
	err       error
	calls     map[domain.Date]int
	now, peak int // походов сейчас и самое большее одновременно
}

func (f *fakeSource) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[domain.Date]int)
	}
	f.calls[date]++
	n, err := f.calls[date], f.err
	f.now++
	f.peak = max(f.peak, f.now)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.now--
	}()

	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return domain.Sheet{}, ctx.Err()
		case <-time.After(f.delay):
		}
	}
	if err != nil {
		return domain.Sheet{}, err
	}
	// Курс равен номеру запроса, поэтому видно, старый это ответ или новый.
	return domain.NewSheet(date, []domain.Rate{{Currency: "USD", Scaled: int64(n), Quant: 1}})
}

func (f *fakeSource) set(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeSource) count(date domain.Date) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[date]
}

func newService(t *testing.T, source RateSource) *Service {
	t.Helper()

	s, err := New(source, slog.New(slog.DiscardHandler), Settings{
		CacheTTL:      ttl,
		CacheMaxDates: 400,
		SourceLimit:   sourceLimit,
		FailurePause:  pause,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// want проверяет, что пришёл ответ источника с номером n на нужную дату.
func want(t *testing.T, got Result, err error, date domain.Date, n int64, stale bool) {
	t.Helper()

	if err != nil {
		t.Fatalf("error = %v, want rates", err)
	}
	rate, _ := got.Sheet.Rate("USD")
	if got.Sheet.Date() != date || rate.Scaled != n || got.Stale != stale {
		t.Fatalf("got answer %d for %s, stale %v, want answer %d for %s, stale %v",
			rate.Scaled, got.Sheet.Date(), got.Stale, n, date, stale)
	}
}

func TestConcurrentRequestsMakeOneFetch(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{delay: time.Second}
		s := newService(t, source)

		var wg sync.WaitGroup
		for range 100 {
			wg.Go(func() {
				got, err := s.RatesOn(t.Context(), today)
				if err != nil || got.Stale {
					t.Errorf("RatesOn() = %+v, %v", got, err)
				}
			})
		}
		wg.Wait()

		if got := source.count(today); got != 1 {
			t.Errorf("source got %d requests, want 1", got)
		}
		if got, want := s.Stats(), (Stats{Misses: 100}); got != want {
			t.Errorf("Stats() = %+v, want %+v", got, want)
		}
	})
}

// Источник отвечает мгновенно, поэтому часть горутин видит пустой кеш, но доходит
// до общего запроса, когда тот уже закончился. Их ловит вторая проверка кеша.
func TestLateRequestsDoNotFetchAgain(t *testing.T) {
	t.Parallel()

	for range 2000 {
		source := new(fakeSource)
		s := newService(t, source)

		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 32 {
			wg.Go(func() {
				<-start
				if _, err := s.RatesOn(t.Context(), jan(1)); err != nil {
					t.Error(err)
				}
			})
		}
		close(start)
		wg.Wait()

		if got := source.count(jan(1)); got != 1 {
			t.Fatalf("source got %d requests, want 1", got)
		}
	}
}

func TestLeavingClientDoesNotBreakOthers(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{delay: time.Second}
		s := newService(t, source)

		var wg sync.WaitGroup
		firstCtx, leave := context.WithCancel(t.Context())
		wg.Go(func() {
			_, err := s.RatesOn(firstCtx, today)
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrSourceUnavailable) {
				t.Errorf("first client error = %v, want context canceled and no blame on the source", err)
			}
		})
		synctest.Wait()
		wg.Go(func() {
			if _, err := s.RatesOn(t.Context(), today); err != nil {
				t.Errorf("second client error = %v, want rates", err)
			}
		})
		synctest.Wait()
		leave()
		wg.Wait()

		if got := source.count(today); got != 1 {
			t.Errorf("source got %d requests, want 1", got)
		}
	})
}

func TestTodayExpiresAfterTTL(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := newService(t, new(fakeSource))

		got, err := s.CurrentRates(t.Context())
		want(t, got, err, today, 1, false)

		time.Sleep(ttl - time.Second)
		got, err = s.CurrentRates(t.Context())
		want(t, got, err, today, 1, false)

		time.Sleep(time.Second)
		got, err = s.CurrentRates(t.Context())
		want(t, got, err, today, 2, false)
	})
}

func TestPastDateNeverExpires(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		yesterday := today.AddDays(-1)
		s := newService(t, new(fakeSource))

		got, err := s.RatesOn(t.Context(), yesterday)
		want(t, got, err, yesterday, 1, false)

		time.Sleep(365 * 24 * time.Hour)
		got, err = s.RatesOn(t.Context(), yesterday)
		want(t, got, err, yesterday, 1, false)
	})
}

func TestMidnightInAlmaty(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tomorrow := today.AddDays(1)
		s := newService(t, new(fakeSource))

		time.Sleep(17*time.Hour + 55*time.Minute) // в Алматы 23:55
		got, err := s.CurrentRates(t.Context())
		want(t, got, err, today, 1, false)

		time.Sleep(10 * time.Minute) // в Алматы 00:05, в UTC ещё вчера
		got, err = s.CurrentRates(t.Context())
		want(t, got, err, tomorrow, 1, false)

		// Вчерашний курс получен до конца дня, поэтому его проверяют ещё раз
		// и только потом запоминают навсегда.
		got, err = s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
		time.Sleep(24 * time.Hour)
		got, err = s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
	})
}

func TestAnswerThatCrossedMidnightIsNotFinal(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := newService(t, &fakeSource{delay: 2 * time.Second})

		time.Sleep(18*time.Hour - time.Second) // в Алматы 23:59:59, ответ придёт в 00:00:01
		got, err := s.RatesOn(t.Context(), today)
		want(t, got, err, today, 1, false)

		time.Sleep(ttl)
		got, err = s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
	})
}

func TestNoRatesIsRememberedForTTL(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tomorrow := today.AddDays(1)
		source := &fakeSource{err: domain.ErrNoRates}
		s := newService(t, source)

		for range 2 {
			if _, err := s.RatesOn(t.Context(), tomorrow); !errors.Is(err, domain.ErrNoRates) {
				t.Fatalf("error = %v, want ErrNoRates", err)
			}
		}
		if got := source.count(tomorrow); got != 1 {
			t.Errorf("source got %d requests, want 1", got)
		}

		source.set(nil) // курсы на завтра опубликовали
		time.Sleep(ttl)
		got, err := s.RatesOn(t.Context(), tomorrow)
		want(t, got, err, tomorrow, 2, false)
	})
}

func TestSourceFailure(t *testing.T) {
	t.Parallel()

	t.Run("отдаём сохранённое на ту же дату", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			source := new(fakeSource)
			s := newService(t, source)
			got, err := s.RatesOn(t.Context(), today)
			want(t, got, err, today, 1, false)

			source.set(errDown)
			time.Sleep(ttl)
			got, err = s.RatesOn(t.Context(), today)
			want(t, got, err, today, 1, true)

			source.set(nil) // источник ожил, после паузы пометка пропадёт
			time.Sleep(pause)
			got, err = s.RatesOn(t.Context(), today)
			want(t, got, err, today, 3, false)
		})
	})

	t.Run("явную дату другой не подменяем", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			source := new(fakeSource)
			s := newService(t, source)
			if _, err := s.RatesOn(t.Context(), today.AddDays(-1)); err != nil {
				t.Fatal(err)
			}

			source.set(errDown)
			_, err := s.RatesOn(t.Context(), today)
			if !errors.Is(err, ErrSourceUnavailable) || !errors.Is(err, errDown) {
				t.Errorf("error = %v, want ErrSourceUnavailable with the cause", err)
			}
		})
	})

	t.Run("без даты берём самую свежую прошлую", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			source := new(fakeSource)
			s := newService(t, source)
			for _, days := range []int{-5, -2, -9, 1} {
				if _, err := s.RatesOn(t.Context(), today.AddDays(days)); err != nil {
					t.Fatal(err)
				}
			}

			source.set(errDown)
			got, err := s.CurrentRates(t.Context())
			want(t, got, err, today.AddDays(-2), 1, true)
		})
	})

	t.Run("сохранённого нет", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			s := newService(t, &fakeSource{err: errDown})
			if _, err := s.CurrentRates(t.Context()); !errors.Is(err, ErrSourceUnavailable) {
				t.Errorf("error = %v, want ErrSourceUnavailable", err)
			}
		})
	})

	t.Run("устаревшее «данных нет» не выдаём за ответ", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			source := &fakeSource{err: domain.ErrNoRates}
			s := newService(t, source)
			if _, err := s.RatesOn(t.Context(), today); !errors.Is(err, domain.ErrNoRates) {
				t.Fatal(err)
			}

			source.set(errDown)
			time.Sleep(ttl)
			if _, err := s.RatesOn(t.Context(), today); !errors.Is(err, ErrSourceUnavailable) {
				t.Errorf("error = %v, want ErrSourceUnavailable", err)
			}
		})
	})
}

// Источник завис. Ждать его должен один клиент за паузу, остальные сразу
// получают сохранённое.
func TestHangingSourceIsAskedOncePerPause(t *testing.T) {
	t.Parallel()

	const hang = 3 * time.Second
	yesterday := today.AddDays(-1)
	tests := []struct {
		name  string
		saved domain.Date // на какую дату есть курсы, когда источник зависает
		ask   func(*Service, context.Context) (Result, error)
	}{
		{"дата указана", today, func(s *Service, ctx context.Context) (Result, error) { return s.RatesOn(ctx, today) }},
		{"дата не указана", today, (*Service).CurrentRates},
		{"на сегодня ничего нет", yesterday, (*Service).CurrentRates},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				source := new(fakeSource)
				s := newService(t, source)
				if _, err := s.RatesOn(t.Context(), tt.saved); err != nil {
					t.Fatal(err)
				}
				time.Sleep(ttl)
				source.delay = hang
				source.set(errDown)
				before := source.count(today)

				ask := func(wantWait time.Duration) {
					t.Helper()
					start := time.Now()
					got, err := tt.ask(s, t.Context())
					want(t, got, err, tt.saved, 1, true)
					if waited := time.Since(start); waited != wantWait {
						t.Errorf("waited %s, want %s", waited, wantWait)
					}
				}

				ask(hang) // первый узнаёт о сбое
				ask(0)
				time.Sleep(pause - time.Millisecond)
				ask(0)
				time.Sleep(time.Millisecond)

				// Пауза кончилась. Проверяет источник один, второй его не ждёт.
				var wg sync.WaitGroup
				wg.Go(func() { ask(hang) })
				synctest.Wait()
				ask(0)
				wg.Wait()

				if got := source.count(today) - before; got != 2 {
					t.Errorf("source got %d requests, want 2", got)
				}
			})
		})
	}
}

// Сбоя не было, курсы просто устарели. Отдавать старые незачем: все ждут новых.
func TestRefreshWithoutFailureIsNotStale(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := new(fakeSource)
		s := newService(t, source)
		if _, err := s.RatesOn(t.Context(), today); err != nil {
			t.Fatal(err)
		}
		time.Sleep(ttl)

		source.delay = time.Second
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = s.RatesOn(t.Context(), today) })
		synctest.Wait() // первый уже спрашивает источник
		got, err := s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
		wg.Wait()
	})
}

func TestPauseConcernsOnlyFailedDate(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tomorrow := today.AddDays(1)
		source := new(fakeSource)
		s := newService(t, source)
		for _, date := range []domain.Date{today, tomorrow} {
			if _, err := s.RatesOn(t.Context(), date); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(ttl)

		source.set(errDown)
		got, err := s.RatesOn(t.Context(), tomorrow)
		want(t, got, err, tomorrow, 1, true)

		source.set(nil)
		got, err = s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
	})
}

// Если отдать нечего, пауза только мешала бы: источник мог уже ожить.
func TestPauseDoesNotBlockWithoutSavedRates(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{err: errDown}
		s := newService(t, source)
		if _, err := s.RatesOn(t.Context(), today); !errors.Is(err, ErrSourceUnavailable) {
			t.Fatalf("error = %v, want ErrSourceUnavailable", err)
		}

		source.set(nil)
		got, err := s.RatesOn(t.Context(), today)
		want(t, got, err, today, 2, false)
	})
}

// Если курсы устаревают быстрее, чем кончается пауза, ожившему источнику она
// больше не должна мешать.
func TestAnswerEndsPause(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{err: errDown}
		s, err := New(source, slog.New(slog.DiscardHandler), Settings{
			CacheTTL: time.Second, CacheMaxDates: 1, SourceLimit: 1, FailurePause: time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RatesOn(t.Context(), today); !errors.Is(err, ErrSourceUnavailable) {
			t.Fatalf("error = %v, want ErrSourceUnavailable", err)
		}

		source.set(nil)
		for _, call := range []int64{2, 3} {
			got, err := s.RatesOn(t.Context(), today)
			want(t, got, err, today, call, false)
			time.Sleep(time.Second)
		}
	})
}

func TestNewRejectsBadSettings(t *testing.T) {
	t.Parallel()

	for _, settings := range []Settings{
		{CacheTTL: ttl, CacheMaxDates: 1, FailurePause: pause},
		{CacheTTL: ttl, CacheMaxDates: 1, SourceLimit: 1},
	} {
		if _, err := New(new(fakeSource), slog.New(slog.DiscardHandler), settings); err == nil {
			t.Errorf("New(%+v) succeeded, want an error", settings)
		}
	}
}

func TestOldPausesAreForgotten(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		p := newPauses(pause)
		for day := 1; day <= 20; day++ {
			p.start(jan(day))
		}
		time.Sleep(2*pause + time.Millisecond)
		p.start(jan(21))
		if got := len(p.until); got != 1 {
			t.Errorf("remembers %d pauses, want 1", got)
		}
	})
}

func TestManyDatesShareSourceSlots(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{delay: 100 * time.Millisecond}
		s := newService(t, source)

		var wg sync.WaitGroup
		for days := range 50 {
			wg.Go(func() {
				date := today.AddDays(-1 - days)
				got, err := s.RatesOn(t.Context(), date)
				if err != nil || got.Sheet.Date() != date {
					t.Errorf("RatesOn(%s) = %s, %v", date, got.Sheet.Date(), err)
				}
			})
		}
		wg.Wait()

		if source.peak != sourceLimit {
			t.Errorf("source got %d requests at once, want %d", source.peak, sourceLimit)
		}
	})
}

func TestFullQueue(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := new(fakeSource)
		s := newService(t, source)
		tomorrow, lastWeek := today.AddDays(1), today.AddDays(-7)
		if _, err := s.RatesOn(t.Context(), tomorrow); err != nil {
			t.Fatal(err)
		}
		time.Sleep(ttl)

		// Занимаем все места надолго.
		source.delay = time.Minute
		var wg sync.WaitGroup
		for days := range sourceLimit {
			wg.Go(func() { _, _ = s.RatesOn(t.Context(), today.AddDays(-100-days)) })
		}
		synctest.Wait()

		start := time.Now()
		_, err := s.RatesOn(t.Context(), lastWeek)
		if !errors.Is(err, ErrBusy) || errors.Is(err, ErrSourceUnavailable) {
			t.Errorf("error = %v, want ErrBusy and no blame on the source", err)
		}
		// Вместе с самым долгим походом, 8 с, это должно уложиться в 10 с,
		// после которых сервер обрывает ответ.
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("waited %s for a slot, want 1s", waited)
		}
		if got := source.count(lastWeek); got != 0 {
			t.Errorf("source got %d requests without a slot", got)
		}

		// Если на дату есть сохранённые курсы, отдаём их.
		got, err := s.RatesOn(t.Context(), tomorrow)
		want(t, got, err, tomorrow, 1, true)

		// Сегодняшняя дата очередь не ждёт.
		wg.Go(func() { _, _ = s.CurrentRates(t.Context()) })
		synctest.Wait()
		if got := source.count(today); got != 1 {
			t.Errorf("source got %d requests for today, want 1", got)
		}
		wg.Wait()
	})
}

// Пауза кончилась, но проверить источник не вышло: все места заняты. Новой паузы
// быть не должно, ведь источник никто не спросил.
func TestFullQueueDoesNotExtendPause(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		patient time.Duration // сколько клиент готов ждать
	}{
		{"клиент дождался отказа", time.Hour},
		{"клиент ушёл из очереди", maxQueueWait / 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				tomorrow := today.AddDays(1)
				source := new(fakeSource)
				s := newService(t, source)
				if _, err := s.RatesOn(t.Context(), tomorrow); err != nil {
					t.Fatal(err)
				}
				time.Sleep(ttl)
				source.set(errDown)
				got, err := s.RatesOn(t.Context(), tomorrow)
				want(t, got, err, tomorrow, 1, true)
				time.Sleep(pause)

				// Источник ожил, но все места заняты дольше, чем ждёт очередь.
				source.set(nil)
				source.delay = 2 * maxQueueWait
				var wg sync.WaitGroup
				for days := range sourceLimit {
					wg.Go(func() { _, _ = s.RatesOn(t.Context(), today.AddDays(-100-days)) })
				}
				synctest.Wait()
				wg.Go(func() {
					ctx, cancel := context.WithTimeout(t.Context(), tt.patient)
					defer cancel()
					_, _ = s.RatesOn(ctx, tomorrow)
				})
				synctest.Wait()

				// Пока один стоит в очереди, остальные вместе с ним не ждут.
				start := time.Now()
				got, err = s.RatesOn(t.Context(), tomorrow)
				want(t, got, err, tomorrow, 1, true)
				if waited := time.Since(start); waited != 0 {
					t.Errorf("waited %s together with the queued request", waited)
				}

				wg.Wait()
				if got := source.count(tomorrow); got != 2 {
					t.Fatalf("source got %d requests, want 2: the queue was full", got)
				}

				// Места освободились, и первый же запрос получает свежий курс.
				got, err = s.RatesOn(t.Context(), tomorrow)
				want(t, got, err, tomorrow, 3, false)
			})
		})
	}
}

func TestSlotIsFreedAfterFailure(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{err: errDown}
		s := newService(t, source)
		for days := range 2 * sourceLimit {
			if _, err := s.RatesOn(t.Context(), today.AddDays(-1-days)); !errors.Is(err, ErrSourceUnavailable) {
				t.Fatalf("error = %v, want ErrSourceUnavailable", err)
			}
		}
	})
}

func TestDatesOutsideWindowDoNotReachSource(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tests := []struct {
			date      domain.Date
			wantCalls int
		}{
			{domain.Date{Year: 1999, Month: time.June, Day: 30}, 0},
			{domain.Date{Year: 1999, Month: time.July, Day: 1}, 1},
			{today.AddDays(30), 1},
			{today.AddDays(31), 0},
		}
		source := &fakeSource{err: domain.ErrNoRates}
		s := newService(t, source)

		for _, tt := range tests {
			if _, err := s.RatesOn(t.Context(), tt.date); !errors.Is(err, domain.ErrNoRates) {
				t.Errorf("%s: error = %v, want ErrNoRates", tt.date, err)
			}
			if got := source.count(tt.date); got != tt.wantCalls {
				t.Errorf("%s: source got %d requests, want %d", tt.date, got, tt.wantCalls)
			}
		}
	})
}
