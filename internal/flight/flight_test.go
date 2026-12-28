package flight

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Время в этих тестах поддельное. synctest заодно проверяет утечки: тест не
// закончится, пока жива хоть одна запущенная в нём горутина.

func TestDoSharesOneCall(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var (
			group Group[int]
			calls atomic.Int64
			wg    sync.WaitGroup
		)
		for range 100 {
			wg.Go(func() {
				got, err := group.Do(t.Context(), "key", func(context.Context) (int, error) {
					time.Sleep(time.Second)
					return int(calls.Add(1)), nil
				})
				if got != 1 || err != nil {
					t.Errorf("Do() = %d, %v, want 1", got, err)
				}
			})
		}
		wg.Wait()

		if got := calls.Load(); got != 1 {
			t.Errorf("fn ran %d times, want 1", got)
		}
	})
}

func TestDoKeepsKeysApart(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var (
			group Group[string]
			wg    sync.WaitGroup
		)
		start := time.Now()
		for _, key := range []string{"a", "b"} {
			wg.Go(func() {
				got, err := group.Do(t.Context(), key, func(context.Context) (string, error) {
					time.Sleep(time.Second)
					return key, nil
				})
				if got != key || err != nil {
					t.Errorf("Do(%q) = %q, %v", key, got, err)
				}
			})
		}
		wg.Wait()

		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("two keys took %s, want them to run side by side in 1s", elapsed)
		}
	})
}

func TestDoOutlivesTheCallerThatStartedIt(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var (
			group Group[string]
			wg    sync.WaitGroup
		)
		start := time.Now()
		fn := func(ctx context.Context) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Second):
				return "done", nil
			}
		}

		firstCtx, leave := context.WithCancel(t.Context())
		wg.Go(func() {
			_, err := group.Do(firstCtx, "key", fn)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("first Do() error = %v, want context canceled", err)
			}
			if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
				t.Errorf("first Do() returned after %s, want right after leaving", elapsed)
			}
		})
		synctest.Wait()
		wg.Go(func() {
			got, err := group.Do(t.Context(), "key", fn)
			if got != "done" || err != nil {
				t.Errorf("second Do() = %q, %v, want done", got, err)
			}
			if elapsed := time.Since(start); elapsed != time.Second {
				t.Errorf("second Do() returned after %s, want 1s: the same call", elapsed)
			}
		})

		time.Sleep(100 * time.Millisecond)
		leave()
		wg.Wait()
	})
}

func TestDoSharesFailureAndStartsOver(t *testing.T) {
	t.Parallel()

	failures := map[string]struct {
		fn   func(context.Context) (int, error)
		want string
	}{
		"ошибка": {func(context.Context) (int, error) { time.Sleep(time.Second); return 0, errors.New("boom") }, "boom"},
		"паника": {func(context.Context) (int, error) { time.Sleep(time.Second); panic("boom") }, "panicked: boom"},
	}

	for name, tt := range failures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var (
					group Group[int]
					wg    sync.WaitGroup
				)
				for range 3 {
					wg.Go(func() {
						_, err := group.Do(t.Context(), "key", tt.fn)
						if err == nil || !strings.Contains(err.Error(), tt.want) {
							t.Errorf("Do() error = %v, want it to contain %q", err, tt.want)
						}
					})
				}
				wg.Wait()

				got, err := group.Do(t.Context(), "key", func(context.Context) (int, error) { return 7, nil })
				if got != 7 || err != nil {
					t.Errorf("Do() after a failure = %d, %v, want 7", got, err)
				}
			})
		})
	}
}
