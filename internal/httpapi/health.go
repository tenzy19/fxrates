// Package httpapi отвечает на HTTP-запросы.
package httpapi

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"sync/atomic"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/metrics"
	"github.com/tenzy19/fxrates/internal/web"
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

	routes := map[string]http.Handler{
		"/healthz":             http.HandlerFunc(healthz),
		"/readyz":              http.HandlerFunc(health.readyz),
		"/metrics":             m.Handler(),
		"/v1/rates":            a.handle(a.listRates),
		"/v1/rates/{currency}": a.handle(a.getRate),
		"/v1/convert":          a.handle(a.convert),
	}
	maps.Copy(routes, web.Routes())

	// Сам ServeMux ответил бы на чужой путь и метод простым текстом. Маршрут без
	// метода срабатывает, только если не подошёл такой же с GET.
	mux := http.NewServeMux()
	for path, handler := range routes {
		mux.Handle("GET "+path, handler)
		mux.Handle(path, a.handle(wrongMethod))
	}
	mux.Handle("/", a.handle(unknownPath))
	return mux
}

func unknownPath(http.ResponseWriter, *http.Request) error { return errUnknownPath }

func wrongMethod(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Allow", "GET, HEAD")
	return errWrongMethod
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
