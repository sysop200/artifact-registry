.PHONY: all build run test lint vuln clean compose-up compose-down

APP_NAME = artifact-registry
BIN_DIR = bin

all: lint test build

build:
	@echo "Сборка бинарного файла..."
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -ldflags="-w -s" -o $(BIN_DIR)/$(APP_NAME) ./cmd/registry

run: build
	@echo "Запуск сервиса..."
	./$(BIN_DIR)/$(APP_NAME) -config ./configs/config.yaml

test:
	@echo "Запуск unit-тестов..."
	go test -race -v -cover ./...

lint:
	@echo "Запуск линтеров..."
	golangci-lint run ./...

vuln:
	@echo "Проверка уязвимостей (govulncheck)..."
	govulncheck ./...

compose-up:
	@echo "Запуск инфраструктуры в Docker..."
	docker compose -f deployments/docker-compose.yaml up -d

compose-down:
	@echo "Остановка инфраструктуры в Docker..."
	docker compose -f deployments/docker-compose.yaml down

clean:
	@rm -rf $(BIN_DIR)
