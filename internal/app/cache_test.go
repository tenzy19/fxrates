package app

import (
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

func jan(day int) domain.Date {
	return domain.Date{Year: 2000, Month: time.January, Day: day}
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()

	c := newCache(3)
	for day := 1; day <= 3; day++ {
		c.put(jan(day), new(entry))
	}
	c.get(jan(1))             // теперь дольше всех не читали второе
	c.put(jan(3), new(entry)) // замена существующей никого не вытесняет
	c.put(jan(4), new(entry)) // вытесняет второе
	c.latestBefore(jan(2))    // тоже считается чтением первого
	c.put(jan(5), &entry{})   // вытесняет третье
	want := map[int]bool{1: true, 2: false, 3: false, 4: true, 5: true}

	for day, wantOK := range want {
		if _, ok := c.get(jan(day)); ok != wantOK {
			t.Errorf("January %d in cache = %v, want %v", day, ok, wantOK)
		}
	}
	if got := len(c.entries); got != 3 {
		t.Errorf("cache holds %d dates, want 3", got)
	}
}

func TestCacheLatestBefore(t *testing.T) {
	t.Parallel()

	c := newCache(10)
	if _, ok := c.latestBefore(jan(10)); ok {
		t.Error("latestBefore() found something in an empty cache")
	}

	wanted := new(entry)
	c.put(jan(2), new(entry))
	c.put(jan(5), wanted)
	c.put(jan(7), &entry{empty: true}) // «данных нет» отдавать как курс нельзя
	c.put(jan(10), new(entry))         // сама дата не подходит, только раньше неё
	c.put(jan(11), new(entry))

	if got, ok := c.latestBefore(jan(10)); !ok || got != wanted {
		t.Errorf("latestBefore() returned another entry, want January 5")
	}
}
