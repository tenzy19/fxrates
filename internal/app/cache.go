package app

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

// entry — ответ источника на одну дату. После записи в кеш меняется только lastUsed.
type entry struct {
	sheet     domain.Sheet
	empty     bool      // источник сообщил, что курсов на дату нет
	fetchedAt time.Time // когда начали спрашивать источник
	lastUsed  atomic.Uint64
}

// cache хранит ограниченное число дат. Устаревшие записи не удаляет: они нужны,
// когда источник недоступен.
type cache struct {
	limit int
	uses  atomic.Uint64 // счётчик обращений, по нему видно, кого не читали дольше всех

	mu      sync.RWMutex
	entries map[domain.Date]*entry
}

func newCache(limit int) *cache {
	return &cache{limit: limit, entries: make(map[domain.Date]*entry, limit)}
}

func (c *cache) get(date domain.Date) (*entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	e, ok := c.entries[date]
	if ok {
		c.touch(e)
	}
	return e, ok
}

func (c *cache) put(date domain.Date, e *entry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.entries[date]; !ok && len(c.entries) >= c.limit {
		c.evict()
	}
	c.touch(e)
	c.entries[date] = e
}

// latestBefore ищет самую свежую дату раньше заданной, на которую есть курсы.
func (c *cache) latestBefore(date domain.Date) (*entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var (
		best     *entry
		bestDate domain.Date
	)
	for d, e := range c.entries {
		if e.empty || d.Compare(date) >= 0 {
			continue
		}
		if best == nil || d.Compare(bestDate) > 0 {
			best, bestDate = e, d
		}
	}
	if best == nil {
		return nil, false
	}
	c.touch(best)
	return best, true
}

// touch отмечает обращение. Поле атомарное, поэтому для чтения хватает RLock:
// список, как в обычном LRU, пришлось бы менять под полной блокировкой.
func (c *cache) touch(e *entry) {
	e.lastUsed.Store(c.uses.Add(1))
}

// evict удаляет запись, которую дольше всех не читали. Перебор всех записей дёшев:
// их несколько сотен, и случается это только при вставке новой даты.
func (c *cache) evict() {
	var (
		oldest domain.Date
		least  uint64
		found  bool
	)
	for d, e := range c.entries {
		if used := e.lastUsed.Load(); !found || used < least {
			oldest, least, found = d, used, true
		}
	}
	delete(c.entries, oldest)
}
