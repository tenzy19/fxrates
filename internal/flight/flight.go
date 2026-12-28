// Package flight объединяет одинаковые одновременные вызовы: работу делает один,
// результат получают все.
package flight

import (
	"context"
	"fmt"
	"runtime/debug"

	"golang.org/x/sync/singleflight"
)

// Group — singleflight с типом результата и отменой для каждого ждущего. Готовые
// результаты не запоминает, для этого есть кеш. Нулевое значение готово к работе.
type Group[V any] struct {
	group singleflight.Group
}

// Do выполняет fn или присоединяется к уже идущему вызову с тем же ключом.
//
// Каждый ждёт результат или отмену своего ctx. Отмена касается только того, кто
// ушёл: fn получает контекст, который не отменяется вместе с вызвавшим, и
// доработает для остальных. Срок для fn должен задать тот, кто её написал.
func (g *Group[V]) Do(ctx context.Context, key string, fn func(context.Context) (V, error)) (V, error) {
	// Обычный singleflight.Do не подходит: он ждёт fn, даже если клиент уже ушёл.
	results := g.group.DoChan(key, func() (value any, err error) {
		// При DoChan паника в fn роняет весь процесс, и поймать её снаружи нельзя.
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("shared call panicked: %v\n%s", p, debug.Stack())
			}
		}()
		return fn(context.WithoutCancel(ctx))
	})

	select {
	case r := <-results:
		value, _ := r.Val.(V) // после паники Val пуст
		return value, r.Err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}
