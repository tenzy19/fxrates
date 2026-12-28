package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr string
	}{
		{
			name: "значения по умолчанию",
			want: Config{HTTPAddr: ":8080"},
		},
		{
			name: "всё задано",
			env:  map[string]string{"HTTP_ADDR": "127.0.0.1:9000", "DRAIN_DELAY": "3s"},
			want: Config{HTTPAddr: "127.0.0.1:9000", DrainDelay: 3 * time.Second},
		},
		{
			name: "самая долгая пауза",
			env:  map[string]string{"DRAIN_DELAY": "10s"},
			want: Config{HTTPAddr: ":8080", DrainDelay: 10 * time.Second},
		},
		{
			name:    "пауза без единицы измерения",
			env:     map[string]string{"DRAIN_DELAY": "3"},
			wantErr: "DRAIN_DELAY",
		},
		{
			name:    "отрицательная пауза",
			env:     map[string]string{"DRAIN_DELAY": "-1s"},
			wantErr: "out of range",
		},
		{
			name:    "пауза длиннее предела",
			env:     map[string]string{"DRAIN_DELAY": "10001ms"},
			wantErr: "out of range",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(func(key string) string { return tt.env[key] })

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
