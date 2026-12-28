// Package config читает настройки сервиса из переменных окружения.
package config

import (
	"fmt"
	"time"
)

const (
	defaultHTTPAddr = ":8080"

	// На остановку отведено 15 секунд. Пауза не должна съесть их все:
	// начатым запросам тоже нужно время.
	maxDrainDelay = 10 * time.Second
)

// Config хранит проверенные настройки.
type Config struct {
	// HTTPAddr — адрес, на котором слушает сервер.
	HTTPAddr string

	// DrainDelay — пауза между ответом 503 на /readyz и закрытием порта.
	// За это время балансировщик успевает увести новые запросы.
	DrainDelay time.Duration
}

// Load собирает настройки. Функция getenv передаётся снаружи, чтобы тесты
// не меняли окружение процесса.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{HTTPAddr: defaultHTTPAddr}

	if v := getenv("HTTP_ADDR"); v != "" {
		cfg.HTTPAddr = v
	}

	if v := getenv("DRAIN_DELAY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("DRAIN_DELAY: %w", err)
		}
		if d < 0 || d > maxDrainDelay {
			return Config{}, fmt.Errorf("DRAIN_DELAY: %s is out of range [0, %s]", d, maxDrainDelay)
		}
		cfg.DrainDelay = d
	}

	return cfg, nil
}
