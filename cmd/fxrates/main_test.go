package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tenzy19/fxrates/internal/httpapi"
	"github.com/tenzy19/fxrates/internal/metrics"
)

// runMainEnv превращает тестовый бинарник в сам сервис. Так тест проверяет
// настоящий процесс и настоящий сигнал, а собирать отдельную программу не нужно.
const runMainEnv = "FXRATES_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// Проверяем весь сервис разом: настоящий процесс, HTTP до поддельного источника и
// сигнал остановки в тот момент, когда клиент ещё ждёт курсы.
func TestProcessFinishesRequestOnSIGTERM(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	xml, err := os.ReadFile("../../internal/nbk/testdata/2026-12-28.xml")
	if err != nil {
		t.Fatal(err)
	}
	asked, answer := make(chan struct{}), make(chan struct{})
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fdate") != "28.12.2026" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		close(asked) // второй запрос вызвал бы панику: повторов здесь быть не должно
		select {
		case <-answer:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write(xml)
	}))
	defer source.Close()

	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), runMainEnv+"=1", "HTTP_ADDR=127.0.0.1:0", "DRAIN_DELAY=0s",
		"NBK_URL="+source.URL, "FETCH_TIMEOUT=8s")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	logs := bufio.NewScanner(stdout)
	base := "http://" + waitForAddr(t, logs)
	if code, _ := get(t, base+"/healthz"); code != http.StatusOK {
		t.Errorf("/healthz = %d, want 200", code)
	}
	if code, _ := get(t, base+"/readyz"); code != http.StatusOK {
		t.Errorf("/readyz = %d, want 200", code)
	}

	// Один неудачный запрос, чтобы увидеть все метрики подключёнными.
	if code, _ := get(t, base+"/v1/rates?date=2026-12-01"); code != http.StatusBadGateway {
		t.Errorf("/v1/rates with a failing source = %d, want 502", code)
	}
	_, body := get(t, base+"/metrics")
	for _, line := range []string{
		`fxrates_http_request_duration_seconds_count{code="502",route="GET /v1/rates"} 1`,
		`fxrates_cache_lookups_total{result="miss"} 1`,
		`fxrates_source_request_duration_seconds_count{result="error"} 1`,
	} {
		if !strings.Contains(body, line) {
			t.Errorf("/metrics has no line %q", line)
		}
	}

	client := make(chan struct{})
	go func() {
		defer close(client)
		code, body := get(t, base+"/v1/rates/USD?date=2026-12-28")
		if code != http.StatusOK || !strings.Contains(body, `"rate":"456.73"`) {
			t.Errorf("/v1/rates/USD = %d %s, want 200 with 456.73", code, body)
		}
	}()

	select {
	case <-asked:
	case <-ctx.Done():
		t.Fatal("service did not ask the source")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	var last string
	for logs.Scan() {
		last = logs.Text()
		if strings.Contains(last, `"msg":"shutting down"`) {
			close(answer) // источник отвечает, когда остановка уже началась
		}
	}
	<-client
	if err := cmd.Wait(); err != nil {
		t.Fatalf("process exit: %v, want code 0", err)
	}
	if !strings.Contains(last, `"msg":"stopped"`) {
		t.Errorf("last log line = %s, want msg \"stopped\"", last)
	}
}

func TestProcessFailsOnBadConfig(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), runMainEnv+"=1", "DRAIN_DELAY=abc")
	out, err := cmd.Output()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("process exit: %v, want code 1", err)
	}
	if !strings.Contains(string(out), "DRAIN_DELAY") {
		t.Errorf("log = %s, want it to name DRAIN_DELAY", out)
	}
}

func TestServeFinishesStartedRequest(t *testing.T) {
	t.Parallel()

	started, release := make(chan struct{}), make(chan struct{})
	s := startServe(t, 0, 10*time.Second, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		// Сигнал остановки не должен отменять начатый запрос.
		if err := r.Context().Err(); err != nil {
			t.Errorf("request context: %v, want it alive", err)
		}
		_, _ = io.WriteString(w, "done")
	}))

	type reply struct {
		code int
		body string
	}
	replies := make(chan reply, 1)
	go func() {
		code, body := get(t, s.url)
		replies <- reply{code, body}
	}()

	<-started
	s.stop()
	s.waitPortClosed(t)

	select {
	case err := <-s.done:
		t.Fatalf("serve returned before the request finished: %v", err)
	default:
	}

	close(release)
	if got := <-replies; got.code != http.StatusOK || got.body != "done" {
		t.Errorf("reply = %d %q, want 200 \"done\"", got.code, got.body)
	}
	if err := <-s.done; err != nil {
		t.Errorf("serve() = %v, want nil", err)
	}
}

func TestServeGivesUpAfterTimeout(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	s := startServe(t, 0, 50*time.Millisecond, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done() // отменится, когда сервер разорвёт соединение
	}))

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.url, nil)
		if err != nil {
			return
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()

	<-started
	s.stop()

	select {
	case err := <-s.done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("serve() = %v, want deadline exceeded", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not give up")
	}
}

func TestServeReportsNotReadyWhileDraining(t *testing.T) {
	t.Parallel()

	s := startServe(t, time.Second, 10*time.Second, nil)
	if code, _ := get(t, s.url+"/readyz"); code != http.StatusOK {
		t.Fatalf("/readyz before stop = %d, want 200", code)
	}

	s.stop()

	// Порт ещё открыт: балансировщик должен успеть увидеть 503.
	deadline := time.Now().Add(900 * time.Millisecond)
	for {
		code, _ := get(t, s.url+"/readyz")
		if code == http.StatusServiceUnavailable {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz while draining = %d, want 503", code)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := get(t, s.url+"/healthz"); code != http.StatusOK {
		t.Errorf("/healthz while draining = %d, want 200", code)
	}

	if err := <-s.done; err != nil {
		t.Errorf("serve() = %v, want nil", err)
	}
}

type running struct {
	addr string
	url  string
	stop context.CancelFunc
	done chan error
}

// startServe запускает serve на свободном порту. Если handler не задан, работают
// обычные маршруты сервиса.
func startServe(t *testing.T, drain, timeout time.Duration, handler http.Handler) running {
	t.Helper()

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	health := new(httpapi.Health)
	if handler == nil {
		handler = httpapi.NewHandler(health, nil, logger, metrics.New()) // только /healthz и /readyz
	}

	ctx, stop := context.WithCancel(t.Context())
	s := running{
		addr: ln.Addr().String(),
		url:  "http://" + ln.Addr().String(),
		stop: stop,
		done: make(chan error, 1),
	}
	go func() {
		s.done <- serve(ctx, serveParams{
			logger:          logger,
			listener:        ln,
			server:          newServer(logger, handler),
			health:          health,
			drainDelay:      drain,
			shutdownTimeout: timeout,
		})
	}()
	t.Cleanup(stop)
	return s
}

func (s running) waitPortClosed(t *testing.T) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", s.addr)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("port is still open after stop")
}

// get делает запрос по новому соединению, чтобы проверки не влияли друг на друга.
func get(t *testing.T, url string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	req.Close = true
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Error(err)
	}
	return resp.StatusCode, string(body)
}

// waitForAddr читает логи процесса, пока тот не сообщит адрес.
func waitForAddr(t *testing.T, logs *bufio.Scanner) string {
	t.Helper()

	for logs.Scan() {
		var line struct {
			Msg  string `json:"msg"`
			Addr string `json:"addr"`
		}
		if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
			t.Fatalf("log line %q is not JSON: %v", logs.Text(), err)
		}
		if line.Msg == "listening" {
			return line.Addr
		}
	}
	t.Fatalf("process did not start listening: %v", logs.Err())
	return ""
}
