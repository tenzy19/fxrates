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
		path   string
		want   int
	}{
		{"жив и готов", ready, "/healthz", http.StatusOK},
		{"жив, хотя ещё не готов", notReady, "/healthz", http.StatusOK},
		{"готов", ready, "/readyz", http.StatusOK},
		{"до запуска не готов", notReady, "/readyz", http.StatusServiceUnavailable},
		{"при остановке не готов", stopping, "/readyz", http.StatusServiceUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.path, nil)
			NewHandler(tt.health, nil, nil, metrics.New()).ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("GET %s = %d, want %d", tt.path, rec.Code, tt.want)
			}
		})
	}
}
