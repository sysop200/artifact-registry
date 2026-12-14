.PHONY: all build build-backend web-install web-build web-dev package test test-race lint dev-up dev-down dev-pg-start dev-pg-stop migrate run clean

BINARY_NAME := artifact-registry
BIN_DIR := bin
CMD_PATH := ./cmd/artifact-registry
PG_BIN := $(shell pg_config --bindir 2>/dev/null || echo /usr/lib/postgresql/18/bin)
PG_DATA := .pgdata-dev
PG_PORT := 5432

all: build

web-install:
	cd web && npm ci || npm install

web-build:
	cd web && npm run build && touch dist/.gitkeep

web-dev:
	cd web && npm run dev

build-backend:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$(BINARY_NAME) $(CMD_PATH)

build: web-build build-backend

package: build
	./deploy/packaging/build-packages.sh

run:
	go run $(CMD_PATH) serve -c configs/config.example.yaml

migrate:
	go run $(CMD_PATH) migrate -c configs/config.example.yaml

test:
	go test -v ./...

test-race:
	go test -race -count=1 ./...

lint:
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint не найден в PATH; выполнена проверка go vet ./..."; \
	fi

# Docker Compose (PostgreSQL 16 + MinIO) для локальной разработки
dev-up:
	docker compose -f deploy/dev/docker-compose.yml up -d

dev-down:
	docker compose -f deploy/dev/docker-compose.yml down

# Локальный user-space PostgreSQL (без Docker и без sudo, удобно на Kali Linux)
dev-pg-start:
	@if [ ! -d "$(PG_DATA)" ]; then \
		$(PG_BIN)/initdb -D $(PG_DATA) -U registry --auth=trust -E UTF8 --locale=C.UTF-8; \
	fi
	@if ! $(PG_BIN)/pg_ctl -D $(PG_DATA) status >/dev/null 2>&1; then \
		$(PG_BIN)/pg_ctl -D $(PG_DATA) -l $(PG_DATA)/postgres.log -o "-p $(PG_PORT) -k /tmp" start; \
	fi
	@psql -h 127.0.0.1 -p $(PG_PORT) -U registry -d postgres -tc "SELECT 1 FROM pg_database WHERE datname = 'artifact_registry'" | grep -q 1 || \
		psql -h 127.0.0.1 -p $(PG_PORT) -U registry -d postgres -c "CREATE DATABASE artifact_registry;"

dev-pg-stop:
	@if [ -d "$(PG_DATA)" ] && $(PG_BIN)/pg_ctl -D $(PG_DATA) status >/dev/null 2>&1; then \
		$(PG_BIN)/pg_ctl -D $(PG_DATA) stop; \
	fi

clean:
	rm -rf $(BIN_DIR)
	@if [ -d web/dist ]; then find web/dist -mindepth 1 -maxdepth 1 ! -name '.gitkeep' -exec rm -rf {} +; fi
	@mkdir -p web/dist && touch web/dist/.gitkeep
