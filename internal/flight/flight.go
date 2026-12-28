// Package flight объединяет одинаковые одновременные вызовы: работу делает один,
// результат получают все.
package flight

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
)

// Group хранит вызовы, которые выполняются прямо сейчас. Готовые результаты она
// не запоминает, для этого есть кеш. Нулевое значение готово к работе.
type Group[V any] struct {
	mu    sync.Mutex
	calls map[string]*call[V]
}

type call[V any] struct {
	done  chan struct{} // закрывается, когда value и err готовы
	value V
	err   error
}

// Do выполняет fn или присоединяется к уже идущему вызову с тем же ключом.
//
// Каждый ждёт результат или отмену своего ctx. Отмена касается только того, кто
// ушёл: fn получает контекст, который не отменяется вместе с вызвавшим, и
// доработает для остальных. Срок для fn должен задать тот, кто её написал.
func (g *Group[V]) Do(ctx context.Context, key string, fn func(context.Context) (V, error)) (V, error) {
	c := g.join(ctx, key, fn)

	select {
	case <-c.done:
		return c.value, c.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

func (g *Group[V]) join(ctx context.Context, key string, fn func(context.Context) (V, error)) *call[V] {
	g.mu.Lock()
	defer g.mu.Unlock()

	if c, ok := g.calls[key]; ok {
		return c
	}
	c := &call[V]{done: make(chan struct{})}
	if g.calls == nil {
		g.calls = make(map[string]*call[V])
	}
	g.calls[key] = c
	go g.run(context.WithoutCancel(ctx), key, c, fn)
	return c
}

func (g *Group[V]) run(ctx context.Context, key string, c *call[V], fn func(context.Context) (V, error)) {
	// Если fn прервётся, не вернув результат, ждущие получат эту ошибку, а не пустой успех.
	c.err = errors.New("shared call did not finish")

	defer func() {
		// Паника в этой горутине уронила бы весь процесс: net/http ловит её
		// только в горутине обработчика.
		if p := recover(); p != nil {
			c.err = fmt.Errorf("shared call panicked: %v\n%s", p, debug.Stack())
		}
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	c.value, c.err = fn(ctx)
}
