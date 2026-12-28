// Package httpapi отвечает на HTTP-запросы.
package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/metrics"
)

// Health хранит готовность сервиса принимать запросы. Нулевое значение — «не готов».
type Health struct {
	ready atomic.Bool
}

// SetReady меняет готовность. Безопасно вызывать из разных горутин.
func (h *Health) SetReady(ready bool) {
	h.ready.Store(ready)
}

// NewHandler собирает маршруты сервиса.
func NewHandler(health *Health, rates *app.Service, logger *slog.Logger, m *metrics.Metrics) http.Handler {
	a := &api{rates: rates, logger: logger, metrics: m}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /readyz", health.readyz)
	mux.Handle("GET /metrics", m.Handler())
	mux.Handle("GET /v1/rates", a.handle(a.listRates))
	mux.Handle("GET /v1/rates/{currency}", a.handle(a.getRate))
	mux.Handle("GET /v1/convert", a.handle(a.convert))
	return mux
}

// healthz отвечает, что процесс жив.
func healthz(w http.ResponseWriter, _ *http.Request) {
	writeStatus(w, http.StatusOK, "ok")
}

// readyz отвечает, можно ли присылать запросы. Доступность Нацбанка здесь не
// проверяется намеренно: без него сервис ещё может отвечать из кеша.
func (h *Health) readyz(w http.ResponseWriter, _ *http.Request) {
	if !h.ready.Load() {
		writeStatus(w, http.StatusServiceUnavailable, "not ready")
		return
	}
	writeStatus(w, http.StatusOK, "ok")
}

func writeStatus(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	// Ошибка записи означает, что клиент уже ушёл. Делать с ней нечего.
	_, _ = io.WriteString(w, text+"\n")
}
