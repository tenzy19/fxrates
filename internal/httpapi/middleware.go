package httpapi

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

// statusClientLeft пишем только в лог: ответ никто не получит. Код 499 для этого
// случая придумал nginx, в стандарте его нет.
const statusClientLeft = 499

// endpoint — обработчик, который возвращает ошибку, а не пишет её сам.
type endpoint func(w http.ResponseWriter, r *http.Request) error

// handle добавляет к обработчику номер запроса, ответ на ошибку, защиту от паники,
// метрику и строку в логе.
func (a *api) handle(next endpoint) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := rand.Text()
		ctx := context.WithValue(r.Context(), requestIDKey{}, requestID)
		w.Header().Set("X-Request-Id", requestID)
		rec := &statusRecorder{ResponseWriter: w}

		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler { //nolint:errorlint // паника передаёт именно это значение
					panic(p)
				}
				a.logger.ErrorContext(ctx, "handler panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
				if rec.status == 0 {
					_ = errInternal.write(rec, requestID)
				}
			}
			duration := time.Since(start)
			a.metrics.ObserveRequest(r.Pattern, rec.status, duration)
			a.logger.InfoContext(ctx, "request",
				"method", r.Method,
				"path", r.URL.Path,
				"query", r.URL.RawQuery,
				"status", rec.status,
				"duration_ms", duration.Milliseconds(),
			)
		}()

		if err := next(rec, r.WithContext(ctx)); err != nil {
			a.fail(ctx, rec, requestID, err)
		}
	})
}

// fail отвечает на ошибку. Подробности остаются в логе под тем же номером запроса.
func (a *api) fail(ctx context.Context, rec *statusRecorder, requestID string, err error) {
	if ctx.Err() != nil {
		rec.status = statusClientLeft
		return
	}

	p := problemFor(err)
	switch {
	case p == errInternal:
		a.logger.ErrorContext(ctx, "request failed", "error", err)
	case p.status >= http.StatusInternalServerError:
		a.logger.WarnContext(ctx, "request failed", "error", err)
	}
	_ = p.write(rec, requestID) // из строк и чисел JSON собирается всегда
}

// statusRecorder запоминает код ответа для лога.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
	s.ResponseWriter.WriteHeader(status)
}

type requestIDKey struct{}

// logHandler добавляет номер запроса из контекста ко всем записям, в том числе из
// пакетов, которые про HTTP не знают.
type logHandler struct{ slog.Handler }

// NewLogHandler оборачивает обработчик логов.
func NewLogHandler(next slog.Handler) slog.Handler { return logHandler{next} }

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		record.AddAttrs(slog.String("request_id", id))
	}
	return h.Handler.Handle(ctx, record)
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return logHandler{h.Handler.WithAttrs(attrs)}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{h.Handler.WithGroup(name)}
}
