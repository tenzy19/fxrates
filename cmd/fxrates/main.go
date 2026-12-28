// Command fxrates запускает HTTP-сервис курсов валют Нацбанка Казахстана.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tenzy19/fxrates/internal/app"
	"github.com/tenzy19/fxrates/internal/config"
	"github.com/tenzy19/fxrates/internal/httpapi"
	"github.com/tenzy19/fxrates/internal/metrics"
	"github.com/tenzy19/fxrates/internal/nbk"
)

// shutdownTimeout — сколько всего времени есть на остановку, вместе с паузой DRAIN_DELAY.
const shutdownTimeout = 15 * time.Second

func main() {
	logger := newLogger(os.Stdout)
	if err := run(logger, os.Getenv); err != nil {
		logger.Error("service failed", "error", err)
		os.Exit(1)
	}
}

// run собирает зависимости и работает до сигнала остановки.
func run(logger *slog.Logger, getenv func(string) string) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	source, err := nbk.New(cfg.SourceURL, cfg.FetchTimeout)
	if err != nil {
		return fmt.Errorf("source client: %w", err)
	}
	m := metrics.New()
	service, err := app.New(m.WrapSource(source), logger, app.Settings{
		CacheTTL:      cfg.CacheTTL,
		CacheMaxDates: cfg.CacheMaxDates,
		SourceLimit:   cfg.SourceLimit,
		FailurePause:  cfg.FailurePause,
	})
	if err != nil {
		return fmt.Errorf("rates service: %w", err)
	}
	m.WatchCache(service.Stats)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// После первого сигнала возвращаем обычное поведение: второй Ctrl+C
	// завершит процесс сразу, не дожидаясь начатых запросов.
	context.AfterFunc(ctx, stop)

	// Порт занимаем до запуска сервера, чтобы сразу увидеть ошибку «адрес занят».
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	health := new(httpapi.Health)
	return serve(ctx, serveParams{
		logger:          logger,
		listener:        ln,
		server:          newServer(logger, httpapi.NewHandler(health, service, logger, m)),
		health:          health,
		drainDelay:      cfg.DrainDelay,
		shutdownTimeout: shutdownTimeout,
	})
}

type serveParams struct {
	logger          *slog.Logger
	listener        net.Listener
	server          *http.Server
	health          *httpapi.Health
	drainDelay      time.Duration
	shutdownTimeout time.Duration
}

// serve принимает запросы, пока ctx не отменён, затем останавливается по шагам:
// снимает готовность, ждёт drainDelay, закрывает порт, доделывает начатые запросы.
func serve(ctx context.Context, p serveParams) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- p.server.Serve(p.listener) }()

	p.health.SetReady(true)
	p.logger.Info("listening", "addr", p.listener.Addr().String())

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	p.health.SetReady(false)
	p.logger.Info("shutting down")

	// ctx уже отменён, поэтому срок остановки отсчитываем от независимого контекста.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.shutdownTimeout)
	defer cancel()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-time.After(p.drainDelay):
	}

	if err := p.server.Shutdown(shutdownCtx); err != nil {
		// Время вышло. Рвём оставшиеся соединения, чтобы процесс завершился.
		_ = p.server.Close()
		return fmt.Errorf("shutdown: %w", err)
	}

	p.logger.Info("stopped")
	return nil
}

// newServer задаёт таймауты: по умолчанию в http.Server их нет, и медленный
// клиент может держать соединение бесконечно.
//
// Контекст сигнала в BaseContext не передаём намеренно: иначе SIGTERM отменил бы
// начатые запросы, а их нужно доделать.
func newServer(logger *slog.Logger, handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
}

// newLogger пишет JSON со временем в UTC, где бы ни работал сервис. К записям,
// сделанным во время запроса, добавляется его номер.
func newLogger(w io.Writer) *slog.Logger {
	return slog.New(httpapi.NewLogHandler(slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				a.Value = slog.TimeValue(a.Value.Time().UTC())
			}
			return a
		},
	})))
}
