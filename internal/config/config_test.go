package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	got, err := Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		HTTPAddr:      ":8080",
		SourceURL:     "https://nationalbank.kz/rss/get_rates.cfm",
		FetchTimeout:  3 * time.Second,
		CacheTTL:      10 * time.Minute,
		CacheMaxDates: 400,
		SourceLimit:   8,
		FailurePause:  30 * time.Second,
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"HTTP_ADDR":       "127.0.0.1:9000",
		"DRAIN_DELAY":     "10s", // ровно предел
		"NBK_URL":         "http://127.0.0.1:9001/rates",
		"FETCH_TIMEOUT":   "8s", // ровно предел
		"CACHE_TTL":       "1m",
		"CACHE_MAX_DATES": "1",
		"SOURCE_LIMIT":    "100", // ровно предел
		"FAILURE_PAUSE":   "10m", // ровно предел
	}
	got, err := Load(func(key string) string { return env[key] })
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		HTTPAddr:      "127.0.0.1:9000",
		DrainDelay:    10 * time.Second,
		SourceURL:     "http://127.0.0.1:9001/rates",
		FetchTimeout:  8 * time.Second,
		CacheTTL:      time.Minute,
		CacheMaxDates: 1,
		SourceLimit:   100,
		FailurePause:  10 * time.Minute,
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, key, value, wantErr string
	}{
		{"пауза без единицы измерения", "DRAIN_DELAY", "3", "missing unit"},
		{"отрицательная пауза", "DRAIN_DELAY", "-1s", "out of range"},
		{"пауза длиннее предела", "DRAIN_DELAY", "10001ms", "out of range"},
		{"нет времени на источник", "FETCH_TIMEOUT", "0s", "out of range"},
		{"источник дольше, чем живёт ответ", "FETCH_TIMEOUT", "8001ms", "out of range"},
		{"кеш без срока", "CACHE_TTL", "0s", "out of range"},
		{"кеш без места", "CACHE_MAX_DATES", "0", "out of range"},
		{"слишком большой кеш", "CACHE_MAX_DATES", "10001", "out of range"},
		{"ни одного места к источнику", "SOURCE_LIMIT", "0", "out of range"},
		{"слишком много мест", "SOURCE_LIMIT", "101", "out of range"},
		{"нет паузы после сбоя", "FAILURE_PAUSE", "0s", "out of range"},
		{"слишком долгая пауза", "FAILURE_PAUSE", "601s", "out of range"},
		{"не число", "CACHE_MAX_DATES", "много", "invalid syntax"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(func(key string) string {
				if key == tt.key {
					return tt.value
				}
				return ""
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.HasPrefix(err.Error(), tt.key) {
				t.Errorf("Load() error = %v, want it to name %s and contain %q", err, tt.key, tt.wantErr)
			}
		})
	}
}
