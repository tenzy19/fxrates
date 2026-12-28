package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tenzy19/fxrates/internal/metrics"
)

func TestHealth(t *testing.T) {
	t.Parallel()

	ready, notReady := new(Health), new(Health)
	ready.SetReady(true)

	stopping := new(Health)
	stopping.SetReady(true)
	stopping.SetReady(false)

	tests := []struct {
		name   string
		health *Health
		method string
		path   string
		want   int
	}{
		{"жив и готов", ready, http.MethodGet, "/healthz", http.StatusOK},
		{"жив, хотя ещё не готов", notReady, http.MethodGet, "/healthz", http.StatusOK},
		{"готов", ready, http.MethodGet, "/readyz", http.StatusOK},
		{"до запуска не готов", notReady, http.MethodGet, "/readyz", http.StatusServiceUnavailable},
		{"при остановке не готов", stopping, http.MethodGet, "/readyz", http.StatusServiceUnavailable},
		{"другой метод", ready, http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
		{"неизвестный путь", ready, http.MethodGet, "/nope", http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil)
			NewHandler(tt.health, nil, nil, metrics.New()).ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("%s %s = %d, want %d", tt.method, tt.path, rec.Code, tt.want)
			}
		})
	}
}
