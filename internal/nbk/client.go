// Package nbk получает официальные курсы у Нацбанка Казахстана.
package nbk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"net/url"
	"time"

	"github.com/tenzy19/fxrates/internal/domain"
)

const (
	maxRetries  = 2
	maxBodySize = 1 << 20 // обычный ответ около 14 КБ

	// Пауза перед первым повтором, перед вторым она вдвое длиннее.
	defaultRetryPause = 100 * time.Millisecond
)

// Client ходит в источник. Безопасен для одновременного использования.
type Client struct {
	endpoint   url.URL
	budget     time.Duration
	retryPause time.Duration
	http       *http.Client
}

// New создаёт клиента. budget — время на весь поход вместе с повторами и паузами.
func New(endpoint string, budget time.Duration) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("source url: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("source url %q must start with http:// or https:// and have a host", endpoint)
	}
	if budget <= 0 {
		return nil, errors.New("source budget must be positive")
	}
	return &Client{
		endpoint:   *u,
		budget:     budget,
		retryPause: defaultRetryPause,
		// Отдельный Timeout здесь не нужен: срок задаёт контекст в Fetch,
		// и он общий для всех попыток.
		http: &http.Client{},
	}, nil
}

// Fetch возвращает курсы на дату. Если источник сообщил, что данных нет, ошибка
// содержит domain.ErrNoRates. Любая другая ошибка означает, что узнать не удалось.
func (c *Client) Fetch(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	ctx, cancel := context.WithTimeout(ctx, c.budget)
	defer cancel()

	for retry := 0; ; retry++ {
		sheet, err := c.fetchOnce(ctx, date)
		if err == nil {
			return sheet, nil
		}

		var temporary *temporaryError
		canRetry := retry < maxRetries && errors.As(err, &temporary)
		if !canRetry || !wait(ctx, jitter(c.retryPause<<retry)) {
			return domain.Sheet{}, fmt.Errorf("fetch rates for %s: %w", date, err)
		}
	}
}

func (c *Client) fetchOnce(ctx context.Context, date domain.Date) (domain.Sheet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.urlFor(date), nil)
	if err != nil {
		return domain.Sheet{}, err
	}
	req.Header.Set("User-Agent", "fxrates")

	resp, err := c.http.Do(req)
	if err != nil {
		return domain.Sheet{}, &temporaryError{err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= http.StatusInternalServerError {
		return domain.Sheet{}, &temporaryError{fmt.Errorf("source returned %s", resp.Status)}
	}
	if resp.StatusCode != http.StatusOK {
		return domain.Sheet{}, fmt.Errorf("source returned %s", resp.Status)
	}
	// Об ошибке источник сообщает в JSON с кодом 200, поэтому одного кода мало.
	if err := requireXML(resp.Header.Get("Content-Type")); err != nil {
		return domain.Sheet{}, err
	}

	// Читаем на байт больше предела, чтобы отличить большой ответ от обрезанного.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return domain.Sheet{}, &temporaryError{fmt.Errorf("read body: %w", err)}
	}
	if len(body) > maxBodySize {
		return domain.Sheet{}, fmt.Errorf("source response is larger than %d bytes", maxBodySize)
	}
	return parse(body, date)
}

func (c *Client) urlFor(date domain.Date) string {
	u := c.endpoint
	q := u.Query()
	q.Set("fdate", sourceDate(date))
	u.RawQuery = q.Encode()
	return u.String()
}

func requireXML(contentType string) error {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return fmt.Errorf("source content type %q: %w", contentType, err)
	}
	if mediaType != "text/xml" && mediaType != "application/xml" {
		return fmt.Errorf("source returned %s instead of XML", mediaType)
	}
	return nil
}

// temporaryError помечает сбои, после которых есть смысл попробовать ещё раз.
type temporaryError struct{ err error }

func (e *temporaryError) Error() string { return e.err.Error() }
func (e *temporaryError) Unwrap() error { return e.err }

// wait ждёт d и сообщает, осталось ли время продолжать.
func wait(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// jitter возвращает случайную паузу от половины до полутора base, чтобы много
// клиентов не повторяли запросы в один и тот же момент.
func jitter(base time.Duration) time.Duration {
	return base/2 + rand.N(base) //nolint:gosec // для разброса пауз криптостойкость не нужна
}
