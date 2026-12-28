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

const ttl = 10 * time.Minute

var errDown = errors.New("source is down")

// fakeSource — источник, которым управляет тест.
type fakeSource struct {
	delay time.Duration

	mu    sync.Mutex
	err   error
	calls map[domain.Date]int
}

func (f *fakeSource) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[domain.Date]int)
	}
	f.calls[date]++
	n, err := f.calls[date], f.err
	f.mu.Unlock()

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

	s, err := New(source, slog.New(slog.DiscardHandler), Settings{CacheTTL: ttl, CacheMaxDates: 400})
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

			source.set(nil) // источник ожил, пометка пропала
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
