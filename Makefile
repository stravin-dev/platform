.PHONY: up down test lint proto web-install web-typecheck web-build migrate

COMPOSE ?= docker compose
DATABASE_URL ?= postgres://stravin:stravin@127.0.0.1:5432/stravin?sslmode=disable

up:
	$(COMPOSE) up -d --build

down:
	$(COMPOSE) down

test:
	go test -race -cover ./...

lint:
	golangci-lint run ./...

proto:
	cd proto && buf lint && buf generate

web-install:
	pnpm --dir web install --frozen-lockfile

web-typecheck:
	pnpm --dir web typecheck

web-build:
	pnpm --dir web build

migrate:
	go run ./cmd/stravin-migrate -dsn "$(DATABASE_URL)" -dir ./migrations
