GOLANGCI_LINT := github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK   := golang.org/x/vuln/cmd/govulncheck@v1.11.0

.PHONY: help run build test page lint vuln check image

help: ## показать команды
	@awk -F ':.*## ' '/^[a-z]+:.*## / {printf "  make %-7s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

run: ## запустить сервис, страница на http://localhost:8080
	go run ./cmd/fxrates

build: ## собрать bin/fxrates
	CGO_ENABLED=0 go build -trimpath -o bin/fxrates ./cmd/fxrates

test: ## тесты с поиском гонок
	go test -race ./...

page: ## тесты страницы, нужен Node.js 22.7 или новее
	node --test internal/web/money.test.js

lint: ## линтер, первый запуск собирает его несколько минут
	go run $(GOLANGCI_LINT) run

vuln: ## известные уязвимости
	go run $(GOVULNCHECK) ./...

check: test page lint vuln ## всё, что проверяет CI, кроме образа

image: ## собрать образ Docker
	docker build -t fxrates .
