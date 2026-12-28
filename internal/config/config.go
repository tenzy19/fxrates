// Package config читает настройки сервиса из переменных окружения.
package config

import (
	"cmp"
	"fmt"
	"strconv"
	"time"
)

const (
	// На остановку отведено 15 секунд. Пауза не должна съесть их все:
	// начатым запросам тоже нужно время.
	maxDrainDelay = 10 * time.Second

	// Сервер обрывает ответ через 10 секунд. Поход в источник должен закончиться
	// раньше, иначе клиент вместо ошибки 502 увидит разрыв соединения.
	maxFetchTimeout = 8 * time.Second

	maxCacheTTL   = 24 * time.Hour
	maxCacheDates = 10_000 // около 100 МБ

	maxSourceLimit  = 100
	maxFailurePause = 10 * time.Minute
)

// Config хранит проверенные настройки.
type Config struct {
	// HTTPAddr — адрес, на котором слушает сервер.
	HTTPAddr string

	// DrainDelay — пауза между ответом 503 на /readyz и закрытием порта.
	// За это время балансировщик успевает увести новые запросы.
	DrainDelay time.Duration

	// SourceURL — адрес, по которому Нацбанк отдаёт курсы.
	SourceURL string

	// FetchTimeout — время на весь поход в источник вместе с повторами.
	FetchTimeout time.Duration

	// CacheTTL — сколько верить курсам, которые источник ещё может изменить.
	CacheTTL time.Duration

	// CacheMaxDates — сколько дат держать в памяти.
	CacheMaxDates int

	// SourceLimit — сколько дат, кроме сегодняшней, запрашивать у источника одновременно.
	SourceLimit int

	// FailurePause — сколько после сбоя отдавать сохранённые курсы, не спрашивая источник.
	FailurePause time.Duration
}

// Load собирает настройки. Функция getenv передаётся снаружи, чтобы тесты
// не меняли окружение процесса.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:  cmp.Or(getenv("HTTP_ADDR"), ":8080"),
		SourceURL: cmp.Or(getenv("NBK_URL"), "https://nationalbank.kz/rss/get_rates.cfm"),
	}

	var err error
	if cfg.DrainDelay, err = duration(getenv, "DRAIN_DELAY", 0, 0, maxDrainDelay); err != nil {
		return Config{}, err
	}
	if cfg.FetchTimeout, err = duration(getenv, "FETCH_TIMEOUT", 3*time.Second, time.Millisecond, maxFetchTimeout); err != nil {
		return Config{}, err
	}
	if cfg.CacheTTL, err = duration(getenv, "CACHE_TTL", 10*time.Minute, time.Second, maxCacheTTL); err != nil {
		return Config{}, err
	}
	if cfg.CacheMaxDates, err = integer(getenv, "CACHE_MAX_DATES", 400, 1, maxCacheDates); err != nil {
		return Config{}, err
	}
	if cfg.SourceLimit, err = integer(getenv, "SOURCE_LIMIT", 8, 1, maxSourceLimit); err != nil {
		return Config{}, err
	}
	if cfg.FailurePause, err = duration(getenv, "FAILURE_PAUSE", 30*time.Second, time.Second, maxFailurePause); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func duration(getenv func(string) string, name string, fallback, least, most time.Duration) (time.Duration, error) {
	v := getenv(name)
	if v == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if d < least || d > most {
		return 0, fmt.Errorf("%s: %s is out of range [%s, %s]", name, d, least, most)
	}
	return d, nil
}

func integer(getenv func(string) string, name string, fallback, least, most int) (int, error) {
	v := getenv(name)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if n < least || n > most {
		return 0, fmt.Errorf("%s: %d is out of range [%d, %d]", name, n, least, most)
	}
	return n, nil
}
