package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func get(t *testing.T, pattern string) *httptest.ResponseRecorder {
	t.Helper()

	handler, ok := Routes()[pattern]
	if !ok {
		t.Fatalf("no route %s", pattern)
	}
	rec := httptest.NewRecorder()
	path := strings.TrimSuffix(pattern, "{$}")
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec
}

func TestFiles(t *testing.T) {
	t.Parallel()

	types := map[string]string{
		"/{$}":       "text/html; charset=utf-8",
		"/style.css": "text/css; charset=utf-8",
		"/app.js":    "text/javascript; charset=utf-8",
		"/money.js":  "text/javascript; charset=utf-8",
		"/icon.svg":  "image/svg+xml",
	}
	for pattern := range Routes() {
		rec := get(t, pattern)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s: got %d, %d bytes", pattern, rec.Code, rec.Body.Len())
		}
		// С чужим типом и nosniff браузер откажется выполнять скрипт.
		if ct := rec.Header().Get("Content-Type"); ct != types[pattern] {
			t.Errorf("%s: Content-Type = %q, want %q", pattern, ct, types[pattern])
		}
		for name, want := range map[string]string{
			"Content-Security-Policy": contentPolicy,
			"X-Content-Type-Options":  "nosniff",
			"Cache-Control":           "no-cache",
		} {
			if value := rec.Header().Get(name); value != want {
				t.Errorf("%s: %s = %q, want %q", pattern, name, value, want)
			}
		}
	}
}

// Файл, забытый в Routes, обнаружился бы только в браузере.
func TestEveryFileHasRoute(t *testing.T) {
	t.Parallel()

	names, err := fs.Glob(files, "static/*")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != len(Routes()) {
		t.Errorf("%d files, but %d routes: %v", len(names), len(Routes()), names)
	}
	for _, match := range regexp.MustCompile(`(?:src|href)="(/[a-z]+\.[a-z]+)"|from '\.(/[a-z]+\.js)'`).
		FindAllStringSubmatch(get(t, "/{$}").Body.String()+get(t, "/app.js").Body.String(), -1) {
		get(t, match[1]+match[2])
	}
}

// Правила страницы запрещают скрипты и стили внутри разметки: браузер молча
// пропустил бы их.
func TestPageFollowsItsPolicy(t *testing.T) {
	t.Parallel()

	page := get(t, "/{$}").Body.String()
	for _, pattern := range []string{`<style`, `<script(?:>| [^>]*>[^<])`, `\sstyle=`, `\son[a-z]+=`, `(?:src|<link[^>]*href)="(?:https?:)?//`} {
		if found := regexp.MustCompile(pattern).FindString(page); found != "" {
			t.Errorf("%q is blocked by the content policy", found)
		}
	}
	// Названия валют приходят от Нацбанка. Как разметку их вставлять нельзя.
	if strings.Contains(get(t, "/app.js").Body.String(), "innerHTML") {
		t.Error("app.js must not use innerHTML")
	}
}

func TestScriptFindsItsElements(t *testing.T) {
	t.Parallel()

	page := get(t, "/{$}").Body.String()
	matches := regexp.MustCompile(`\$\('([a-z-]+)'\)`).FindAllStringSubmatch(get(t, "/app.js").Body.String(), -1)
	if len(matches) == 0 {
		t.Fatal("no element lookups found in app.js")
	}
	for _, match := range matches {
		if n := strings.Count(page, `id="`+match[1]+`"`); n != 1 {
			t.Errorf("index.html has %d elements with id %q, want 1", n, match[1])
		}
	}
}
