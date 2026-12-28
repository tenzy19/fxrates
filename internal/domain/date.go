// Package domain описывает даты, курсы и деньги. Про сеть и формат источника он не знает.
package domain

import (
	"cmp"
	"fmt"
	"time"
)

// Date — календарный день без времени и часового пояса.
//
// time.Time для этого не подходит: внутри него есть часовой пояс, поэтому два
// одинаковых дня могут оказаться разными ключами map.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// ParseDate разбирает дату вида 2026-12-28. Несуществующие дни, например
// 31 февраля, отклоняет.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, fmt.Errorf("parse date: %w", err)
	}
	return DateOf(t), nil
}

// DateOf возвращает день, который показывает t в своём часовом поясе.
func DateOf(t time.Time) Date {
	year, month, day := t.Date()
	return Date{Year: year, Month: month, Day: day}
}

// AddDays сдвигает дату на n дней, n может быть отрицательным.
func (d Date) AddDays(n int) Date {
	return DateOf(time.Date(d.Year, d.Month, d.Day+n, 0, 0, 0, 0, time.UTC))
}

// Compare возвращает -1, 0 или 1, если d раньше, совпадает или позже other.
func (d Date) Compare(other Date) int {
	return cmp.Or(
		cmp.Compare(d.Year, other.Year),
		cmp.Compare(d.Month, other.Month),
		cmp.Compare(d.Day, other.Day),
	)
}

// String возвращает дату в виде 2026-12-28.
func (d Date) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
}
