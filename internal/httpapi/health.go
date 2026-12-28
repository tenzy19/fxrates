// Package httpapi отвечает на HTTP-запросы.
package httpapi

import (
	"io"
	"net/http"
	"sync/atomic"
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
func NewHandler(health *Health) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /readyz", health.readyz)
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
