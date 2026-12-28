// Package web хранит страницу, на которой видно, как отвечает сервис. Она вшита
// в программу и ходит в тот же API, что и любой другой клиент.
package web

import (
	"embed"
	"net/http"
)

//go:embed static
var files embed.FS

// Всё, что нужно странице, лежит рядом с ней, поэтому остальное браузеру запрещаем:
// чужой скрипт не выполнится, даже если как-то попадёт в текст.
const contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Routes возвращает файлы страницы по адресам. Они перечислены поимённо, чтобы
// любой другой путь остался обычной ошибкой API.
func Routes() map[string]http.Handler {
	return map[string]http.Handler{
		"/{$}":       file("index.html"),
		"/style.css": file("style.css"),
		"/app.js":    file("app.js"),
		"/money.js":  file("money.js"),
		"/icon.svg":  file("icon.svg"),
	}
}

func file(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		// Иначе после обновления сервиса браузер мог бы взять старый скрипт к новой странице.
		header.Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, files, "static/"+name)
	})
}
