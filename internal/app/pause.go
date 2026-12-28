package app

import (
	"maps"
	"sync"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

// pauses помнит даты, по которым источник недавно не ответил. Пока пауза идёт,
// клиенты сразу получают сохранённый курс, а не ждут источник каждый раз заново.
type pauses struct {
	length time.Duration

	mu    sync.Mutex
	until map[domain.Date]time.Time
}

func newPauses(length time.Duration) *pauses {
	return &pauses{length: length, until: make(map[domain.Date]time.Time)}
}

// start начинает паузу после сбоя.
func (p *pauses) start(date domain.Date) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	// Заодно забываем давние паузы, иначе при долгом сбое они бы копились.
	maps.DeleteFunc(p.until, func(_ domain.Date, until time.Time) bool {
		return now.Sub(until) > p.length
	})
	p.until[date] = now.Add(p.length)
}

// stop снимает паузу: источник ответил.
func (p *pauses) stop(date domain.Date) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.until, date)
}

// active сообщает, что спрашивать источник ещё рано.
func (p *pauses) active(date domain.Date) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return time.Now().Before(p.until[date])
}

// extend продлевает паузу, если она была: пока источник проверяет один запрос,
// остальные не ждут вместе с ним.
func (p *pauses) extend(date domain.Date) { p.move(date, p.length) }

// expire заканчивает паузу, если она была: источник так и не спросили, пусть
// попробует следующий запрос.
func (p *pauses) expire(date domain.Date) { p.move(date, 0) }

func (p *pauses) move(date domain.Date, left time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.until[date]; ok {
		p.until[date] = time.Now().Add(left)
	}
}
