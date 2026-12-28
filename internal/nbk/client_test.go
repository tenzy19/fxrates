package nbk

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

const xmlType = "text/xml; charset=utf-8"

// startSource поднимает поддельный источник. Обработчик получает номер запроса, начиная с 1.
func startSource(t *testing.T, budget time.Duration, handler func(n int64, w http.ResponseWriter, r *http.Request)) (*Client, *atomic.Int64) {
	t.Helper()

	calls := new(atomic.Int64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(calls.Add(1), w, r)
	}))
	t.Cleanup(server.Close)

	client, err := New(server.URL+"/rates?lang=ru", budget)
	if err != nil {
		t.Fatal(err)
	}
	client.retryPause = time.Millisecond
	return client, calls
}

func reply(w http.ResponseWriter, code int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

func TestFetchResponses(t *testing.T) {
	t.Parallel()

	monday := readTestdata(t, "2026-12-28.xml")
	// Воскресный ответ отличается от понедельника только датой.
	sunday := bytes.Replace(monday, []byte("28.12.2026"), []byte("27.12.2026"), 1)

	tests := []struct {
		name        string
		date        domain.Date
		code        int
		contentType string
		body        []byte
		wantFdate   string
		wantCalls   int64
		wantErr     string // пусто, если курсы должны прийти
		wantNoRates bool
	}{
		{
			name: "рабочий день", date: dec28,
			code: 200, contentType: xmlType, body: monday,
			wantFdate: "28.12.2026", wantCalls: 1,
		},
		{
			name: "воскресенье", date: domain.Date{Year: 2026, Month: time.December, Day: 27},
			code: 200, contentType: xmlType, body: sunday,
			wantFdate: "27.12.2026", wantCalls: 1,
		},
		{
			name: "на дату нет данных", date: domain.Date{Year: 2027, Month: time.June, Day: 15},
			code: 200, contentType: xmlType, body: readTestdata(t, "no-rates-2027-06-15.xml"),
			wantFdate: "15.06.2027", wantCalls: 1, wantErr: "no rates", wantNoRates: true,
		},
		{
			name: "ошибка в JSON с кодом 200", date: dec28,
			code: 200, contentType: "application/json", body: readTestdata(t, "bad-date.json"),
			wantFdate: "28.12.2026", wantCalls: 1, wantErr: "application/json",
		},
		{
			name: "страница о работах с кодом 200", date: dec28,
			code: 200, contentType: "text/html", body: []byte("<html></html>"),
			wantFdate: "28.12.2026", wantCalls: 1, wantErr: "text/html",
		},
		{
			name: "слишком большой ответ", date: dec28,
			code: 200, contentType: xmlType, body: bytes.Repeat([]byte(" "), maxBodySize+1),
			wantFdate: "28.12.2026", wantCalls: 1, wantErr: "larger than",
		},
		{
			name: "4xx не повторяем", date: dec28,
			code: 403, contentType: "text/html",
			wantFdate: "28.12.2026", wantCalls: 1, wantErr: "403",
		},
		{
			name: "5xx повторяем два раза", date: dec28,
			code: 503, contentType: "text/html",
			wantFdate: "28.12.2026", wantCalls: 3, wantErr: "503",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client, calls := startSource(t, 10*time.Second, func(_ int64, w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("fdate"); got != tt.wantFdate {
					t.Errorf("fdate = %q, want %q", got, tt.wantFdate)
				}
				if got := r.URL.Query().Get("lang"); got != "ru" {
					t.Errorf("lang = %q, want the endpoint query to be kept", got)
				}
				reply(w, tt.code, tt.contentType, tt.body)
			})

			sheet, err := client.Fetch(t.Context(), tt.date)

			if got := calls.Load(); got != tt.wantCalls {
				t.Errorf("source got %d requests, want %d", got, tt.wantCalls)
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Fetch() error = %v", err)
				}
				if sheet.Date() != tt.date || len(sheet.Rates()) != 48 {
					t.Errorf("got %d rates for %s, want 48 for %s", len(sheet.Rates()), sheet.Date(), tt.date)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Fetch() error = %v, want it to contain %q", err, tt.wantErr)
			}
			if got := errors.Is(err, domain.ErrNoRates); got != tt.wantNoRates {
				t.Errorf("errors.Is(err, ErrNoRates) = %v, want %v", got, tt.wantNoRates)
			}
		})
	}
}

func TestFetchRecoversAfterFailures(t *testing.T) {
	t.Parallel()

	body := readTestdata(t, "2026-12-28.xml")
	failures := map[string]func(w http.ResponseWriter){
		"5xx":              func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		"обрыв соединения": func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
		"обрыв посреди ответа": func(w http.ResponseWriter) {
			reply(w, http.StatusOK, xmlType, body[:len(body)/2])
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		},
	}

	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, calls := startSource(t, 10*time.Second, func(n int64, w http.ResponseWriter, _ *http.Request) {
				if n <= 2 {
					fail(w)
					return
				}
				reply(w, http.StatusOK, xmlType, body)
			})

			if _, err := client.Fetch(t.Context(), dec28); err != nil {
				t.Fatalf("Fetch() error = %v", err)
			}
			if got := calls.Load(); got != 3 {
				t.Errorf("source got %d requests, want 3", got)
			}
		})
	}
}

// hang держит запрос, пока клиент не уйдёт. Если клиент не уйдёт, server.Close
// в конце теста будет ждать, и утечка станет заметна.
func hang(_ int64, _ http.ResponseWriter, r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-time.After(10 * time.Second):
	}
}

func TestFetchStopsAtBudget(t *testing.T) {
	t.Parallel()

	t.Run("источник молчит", func(t *testing.T) {
		t.Parallel()

		closed := make(chan struct{})
		client, calls := startSource(t, 50*time.Millisecond, func(n int64, w http.ResponseWriter, r *http.Request) {
			hang(n, w, r)
			close(closed)
		})
		start := time.Now()
		_, err := client.Fetch(t.Context(), dec28)

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Fetch() error = %v, want deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("Fetch() took %s with a 50ms budget", elapsed)
		}
		if got := calls.Load(); got > 1 {
			t.Errorf("source got %d requests, want no retries after the deadline", got)
		}

		// Соединение должно закрыться, иначе при каждом сбое оставались бы горутины.
		if calls.Load() == 1 {
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Error("request to the source is still open")
			}
		}
	})

	t.Run("пауза длиннее бюджета", func(t *testing.T) {
		t.Parallel()

		client, calls := startSource(t, 200*time.Millisecond, func(_ int64, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		client.retryPause = time.Hour
		start := time.Now()
		_, err := client.Fetch(t.Context(), dec28)

		if err == nil {
			t.Error("Fetch() succeeded, want an error")
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("Fetch() took %s with a 200ms budget", elapsed)
		}
		if got := calls.Load(); got > 1 {
			t.Errorf("source got %d requests, want 1", got)
		}
	})
}

func TestFetchStopsWhenCallerCancels(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	client, calls := startSource(t, 10*time.Second, func(n int64, w http.ResponseWriter, r *http.Request) {
		cancel()
		hang(n, w, r)
	})

	if _, err := client.Fetch(ctx, dec28); !errors.Is(err, context.Canceled) {
		t.Errorf("Fetch() error = %v, want context canceled", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("source got %d requests, want 1", got)
	}
}

func TestJitterStaysInRange(t *testing.T) {
	t.Parallel()

	const base = 100 * time.Millisecond
	for range 1000 {
		if d := jitter(base); d < base/2 || d >= base*3/2 {
			t.Fatalf("jitter(%s) = %s, want from %s to %s", base, d, base/2, base*3/2)
		}
	}
}

func TestNewRejectsBadSettings(t *testing.T) {
	t.Parallel()

	for _, endpoint := range []string{"", "nationalbank.kz/rates", "ftp://nationalbank.kz", "https://", "http://bad host/"} {
		if _, err := New(endpoint, time.Second); err == nil {
			t.Errorf("New(%q) succeeded, want an error", endpoint)
		}
	}
	if _, err := New("https://nationalbank.kz", 0); err == nil {
		t.Error("New() with zero budget succeeded, want an error")
	}
}
