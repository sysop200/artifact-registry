# Инструкция по инсталляции Artifact Registry v1.1.10-1

Настоящее руководство описывает полную процедуру сборки, развёртывания, настройки и ввода в эксплуатацию **Artifact Registry v1.1.10-1** на Linux-серверах (production / pre-production).

> **Быстрая автоматическая установка и полная очистка:**
> Рядом с этой инструкцией находится готовый скрипт автоматизации [`docs/install-artifact-registry.sh`](./install-artifact-registry.sh), поддерживающий команды `install`, `upgrade`, `clean` (включая `--drop-db` для полной очистки БД), `reinstall` и `status`:
> ```bash
> # Чистая установка с автонастройкой локального PostgreSQL 16+:
> sudo ./docs/install-artifact-registry.sh install --setup-pg --base-url https://registry.example.com
>
> # Полная очистка системы (включая БД и роль PostgreSQL) для чистой переустановки:
> sudo ./docs/install-artifact-registry.sh clean --drop-db
> ```

---

## 1. Системные требования

### 1.1. Минимальные и рекомендуемые ресурсы

| Ресурс | Минимум (Pre-prod / малая команда) | Рекомендуемо (Production) |
|---|---|---|
| **ОС** | Linux x86_64 / arm64 (Debian 12+, Ubuntu 22.04+, RHEL/Rocky 9+) | Linux x86_64 / arm64 с `systemd` |
| **CPU** | 2 vCPU | 4–8 vCPU |
| **RAM** | 2 ГБ (сам сервис потребляет ~50–150 МБ RSS + буферы потоков) | 4–8 ГБ (с учётом PostgreSQL и кэша ФС) |
| **Диск (BlobStore)** | SSD/NVMe от 50 ГБ | NVMe / высокоскоростной SAN/NAS, запас ≥ 30% свободного места |
| **PostgreSQL** | **PostgreSQL 16+** | PostgreSQL 16+ (выделенный инстанс / HA-кластер Patroni) |
| **Сеть** | TCP `8081` (основной HTTP/HTTPS), опционально порты OCI (`5000+`) | Reverse Proxy (Nginx/HAProxy/Traefik) на `443/TCP` + TLS 1.3 |

### 1.2. Требования для сборки из исходников (если бинарник не поставляется готовым)
- **Go:** `1.27.5+` (тестировалось на Go `1.27.5`)
- **Node.js:** `20+` (тестировалось на Node.js `v22.23.5`) и `npm`
- **GNU Make** и **Git**

---

## 2. Подготовка PostgreSQL 16+

Artifact Registry хранит все метаданные, пользователей, RBAC, индексы поиска, кэш форматов, историю задач и аудит в **PostgreSQL 16+**.

1. Установите PostgreSQL 16+ (пример для Debian/Ubuntu):
   ```bash
   sudo apt-get update && sudo apt-get install -y postgresql-16 postgresql-client-16
   sudo systemctl enable --now postgresql
   ```
2. Создайте выделенного пользователя и базу данных в кодировке `UTF8`:
   ```bash
   sudo -u postgres psql <<'SQL'
   CREATE ROLE registry WITH LOGIN PASSWORD 'ЗАМЕНИТЕ_НА_НАДЁЖНЫЙ_ПАРОЛЬ';
   CREATE DATABASE artifact_registry
     WITH OWNER = registry
          ENCODING = 'UTF8'
          TEMPLATE = template0;
   GRANT ALL PRIVILEGES ON DATABASE artifact_registry TO registry;
   SQL
   ```
3. Проверьте подключение от имени пользователя `registry`:
   ```bash
   psql "postgres://registry:ЗАМЕНИТЕ_НА_НАДЁЖНЫЙ_ПАРОЛЬ@127.0.0.1:5432/artifact_registry?sslmode=disable" -c "SELECT version();"
   ```
   > Для удалённого сервера БД рекомендуется настроить TLS (`sslmode=require` или `sslmode=verify-full`) и ограничить доступ в `pg_hba.conf`.

---

## 3. Сборка единого статического бинарника

Веб-интерфейс (React 19 + TypeScript + Vite 6) компилируется в статические файлы и встраивается внутрь Go-бинарника через `//go:embed`.

```bash
git clone <URL_РЕПОЗИТОРИЯ> artifact-registry
cd artifact-registry

# 1. Установка зависимостей и сборка Frontend SPA
make web-install
make web-build

# 2. Сборка статического Go-бинарника (CGO_ENABLED=0)
make build-backend

# 3. Проверка версии бинарника
./bin/artifact-registry version
# Ожидаемый вывод: artifact-registry 1.1.10-1
```

> Также можно выполнить оба шага одной командой `make build`. Готовый бинарник располагается в `./bin/artifact-registry` (~21 МБ, не требует внешних библиотек и runtime-зависимостей на целевом сервере).

---

## 4. Установка на сервер (Linux + systemd)

### 4.1. Создание системного пользователя и каталогов

```bash
# Создаём системную учётную запись без интерактивного shell
sudo useradd --system --home-dir /var/lib/artifact-registry --shell /usr/sbin/nologin artifact-registry

# Создаём рабочие директории
sudo mkdir -p /etc/artifact-registry \
              /var/lib/artifact-registry/blobs/default \
              /var/log/artifact-registry

# Устанавливаем бинарник
sudo install -m 0755 ./bin/artifact-registry /usr/local/bin/artifact-registry

# Назначаем владельца и безопасные права
sudo chown -R artifact-registry:artifact-registry /var/lib/artifact-registry /var/log/artifact-registry
sudo chmod 0750 /var/lib/artifact-registry /var/log/artifact-registry
```

### 4.2. Подготовка конфигурации (`/etc/artifact-registry/config.yaml`)

Скопируйте пример конфигурации `configs/config.example.yaml` и отредактируйте под вашу среду:

```bash
sudo cp ./configs/config.example.yaml /etc/artifact-registry/config.yaml
sudo chown root:artifact-registry /etc/artifact-registry/config.yaml
sudo chmod 0640 /etc/artifact-registry/config.yaml
```

Рекомендуемая конфигурация для pre-prod / production (`/etc/artifact-registry/config.yaml`):

```yaml
server:
  host: "127.0.0.1"                    # "0.0.0.0", если без reverse proxy
  port: 8081
  base_url: "https://registry.example.com"
  read_header_timeout: "15s"
  idle_timeout: "120s"
  shutdown_timeout: "30s"
  tls:
    enabled: false                     # true, если TLS терминируется самим сервисом
    cert_file: ""
    key_file: ""
  cors:
    enabled: true
    allowed_origins:
      - "https://registry.example.com"
    allowed_methods: ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"]
    allowed_headers: ["Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-NuGet-ApiKey"]
    allow_credentials: true

database:
  dsn: "postgres://registry:ЗАМЕНИТЕ_НА_НАДЁЖНЫЙ_ПАРОЛЬ@127.0.0.1:5432/artifact_registry?sslmode=disable"
  max_conns: 25
  min_conns: 2
  max_conn_lifetime: "30m"
  max_conn_idle_time: "5m"

storage:
  data_dir: "/var/lib/artifact-registry"
  default_blobstore_name: "default"
  default_blobstore_path: "/var/lib/artifact-registry/blobs/default"
  fsync_writes: true                   # рекомендуется true в production для гарантии записи на диск

security:
  # 32-байтный ключ (64 hex-символа) для AES-256-GCM шифрования секретов (GPG, SMTP, Proxy).
  # Если оставить пустым — сгенерируется автоматически в /var/lib/artifact-registry/master.key (права 0600).
  master_key: ""
  jwt_secret: ""
  session_ttl: "30m"
  cookie_name: "AR_SESSION"
  cookie_secure: true                  # true при работе через HTTPS! (false только для чистого HTTP)
  csrf_enabled: true
  allow_anonymous_by_default: false
  password_min_length: 10

outbound:
  timeout: "60s"
  dial_timeout: "15s"
  user_agent: "Artifact-Registry/1.1.10-1"
  # Anti-SSRF: 169.254.169.254 заблокирован всегда.
  # Укажите корпоративные подсети, если проксируете внутренние upstream-репозитории:
  allow_private_cidrs: []
  allow_loopback: false

logging:
  level: "info"                        # debug | info | warn | error (меняется на лету через UI/API)
  format: "json"                       # text | json
  file: "/var/log/artifact-registry/registry.log"
```

#### Переопределение параметров через переменные окружения (`AR_*`)

Любой параметр конфигурации можно передать через переменные окружения (приоритет: `Defaults` → `YAML` → `ENV`). Для вложенных уровней используется двойное подчёркивание `__`:

| Переменная окружения | Соответствующий ключ YAML |
|---|---|
| `AR_SERVER__PORT` | `server.port` |
| `AR_SERVER__BASE_URL` | `server.base_url` |
| `AR_DATABASE__DSN` | `database.dsn` |
| `AR_SECURITY__MASTER_KEY` | `security.master_key` |
| `AR_SECURITY__COOKIE_SECURE` | `security.cookie_secure` |
| `AR_LOGGING__LEVEL` | `logging.level` |

### 4.3. Применение миграций БД

Миграции PostgreSQL (таблицы `00001_core_storage` … `00006_ssl_cert_metadata`) применяются автоматически при старте `serve`, но перед первым запуском рекомендуется выполнить их явно:

```bash
sudo -u artifact-registry /usr/local/bin/artifact-registry migrate -c /etc/artifact-registry/config.yaml
```

### 4.4. Настройка и запуск systemd-сервиса

```bash
sudo cp ./deploy/systemd/artifact-registry.service /etc/systemd/system/artifact-registry.service
sudo systemctl daemon-reload
sudo systemctl enable --now artifact-registry
sudo systemctl status artifact-registry
```

Проверьте readiness и healthcheck:

```bash
curl -fsS http://127.0.0.1:8081/healthz && echo
curl -fsS http://127.0.0.1:8081/readyz && echo
```

---

## 5. Первый вход и начальная настройка безопасности

1. При самом первом запуске сервис автоматически создаёт пользователя `admin`, генерирует случайный пароль и сохраняет его в файл с правами `0600`:
   ```bash
   sudo cat /var/lib/artifact-registry/admin.password
   ```
2. Откройте Web UI по адресу `server.base_url` (например `https://registry.example.com`).
3. Войдите с логином `admin` и одноразовым паролем из `admin.password`.
4. **Обязательно** смените пароль при первом входе (после смены пароля файл `admin.password` удаляется автоматически).
5. Если пароль `admin` был утерян, его можно сбросить через CLI:
   ```bash
   sudo -u artifact-registry /usr/local/bin/artifact-registry reset-password -c /etc/artifact-registry/config.yaml
   sudo cat /var/lib/artifact-registry/admin.password
   ```
6. Создайте резервную копию файла `/var/lib/artifact-registry/master.key` в корпоративном секрет-менеджере (Vault/KMS): без него невозможно расшифровать сохранённые GPG-ключи репозиториев, пароли upstream-прокси и SMTP.

---

## 6. Настройка Reverse Proxy (Nginx + TLS + Docker/OCI)

При работе в pre-prod / production рекомендуется размещать Artifact Registry за Reverse Proxy с терминацией TLS.

### Пример конфигурации Nginx (`/etc/nginx/sites-available/artifact-registry.conf`)

```nginx
upstream artifact_registry {
    server 127.0.0.1:8081;
    keepalive 32;
}

server {
    listen 80;
    server_name registry.example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name registry.example.com;

    ssl_certificate     /etc/letsencrypt/live/registry.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/registry.example.com/privkey.pem;
    ssl_protocols       TLSv1.2 TLSv1.3;

    # Отключаем лимит размера тела (критично для Docker-слоёв, deb/rpm/raw артефактов)
    client_max_body_size 0;
    chunked_transfer_encoding on;

    # Потоковая передача без буферизации на диск Nginx
    proxy_request_buffering off;
    proxy_buffering off;

    proxy_set_header Host              $http_host;
    proxy_set_header X-Real-IP         $remote_addr;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection        "";

    # Увеличенные таймауты для загрузки крупных Docker-слоёв и проксирования upstream
    proxy_connect_timeout 60s;
    proxy_send_timeout    900s;
    proxy_read_timeout    900s;

    # SSE-поток событий реального времени (Live Logs, статус задач)
    location /api/v1/events/stream {
        proxy_pass http://artifact_registry;
        proxy_http_version 1.1;
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
    }

    location / {
        proxy_pass http://artifact_registry;
        proxy_http_version 1.1;
    }
}
```

> **Примечание по выделенным портам Docker / OCI:**
> Помимо Path-routing на основном порту (`registry.example.com/<repo>/<image>:<tag>`), для любого OCI-репозитория в настройках можно задать выделенный порт (`http_port` / `https_port`, например `5000`). Если он используется за Nginx, добавьте отдельный `server { listen 5000 ssl; ... proxy_pass http://127.0.0.1:5000; }` либо откройте порт в firewall напрямую (с включённым TLS в `server.tls`).

---

## 7. Альтернативный запуск в Docker (Pre-prod стенд)

### 7.1. Быстрый `Dockerfile` (multi-stage)

При необходимости контейнеризации создайте `Dockerfile` в корне проекта:

```dockerfile
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.24-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/artifact-registry ./cmd/artifact-registry

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 registry
COPY --from=go-builder /out/artifact-registry /usr/local/bin/artifact-registry
VOLUME ["/var/lib/artifact-registry"]
EXPOSE 8081
USER registry
ENTRYPOINT ["/usr/local/bin/artifact-registry"]
CMD ["serve", "-c", "/etc/artifact-registry/config.yaml"]
```

### 7.2. База PostgreSQL через `deploy/dev/docker-compose.yml`

Для быстрого поднятия PostgreSQL 16 в Docker на тестовом стенде используйте готовый compose-файл:

```bash
docker compose -f deploy/dev/docker-compose.yml up -d postgres
```

---

## 8. Эксплуатация, резервное копирование и обновление

### 8.1. Резервное копирование (консистентный бэкап)

Для гарантированной консистентности между PostgreSQL и файловым хранилищем (`FileBlobStore`):

1. Включите режим **Read-Only Freeze** через Web UI (*Система → Read-Only*) или API:
   ```bash
   curl -X PUT -u admin:<ПАРОЛЬ> \
     -H "Content-Type: application/json" \
     -d '{"frozen":true,"reason":"scheduled backup"}' \
     https://registry.example.com/api/v1/system/read-only
   ```
2. Сделайте дамп PostgreSQL:
   ```bash
   pg_dump -Fc "postgres://registry:<ПАРОЛЬ>@127.0.0.1:5432/artifact_registry" > /backup/ar-db-$(date +%F).dump
   ```
3. Скопируйте данные BlobStore и ключ шифрования:
   ```bash
   rsync -aH --delete /var/lib/artifact-registry/blobs/ /backup/ar-blobs/
   cp /var/lib/artifact-registry/master.key /backup/ar-master.key
   cp /etc/artifact-registry/config.yaml /backup/ar-config.yaml
   ```
4. Отключите режим **Read-Only Freeze**:
   ```bash
   curl -X PUT -u admin:<ПАРОЛЬ> \
     -H "Content-Type: application/json" \
     -d '{"frozen":false}' \
     https://registry.example.com/api/v1/system/read-only
   ```

### 8.2. Мониторинг и диагностика

- **Liveness:** `GET /healthz` → `200 {"status":"ok"}`
- **Readiness:** `GET /readyz` → `200 {"status":"ready"}` (проверяет жизненный цикл и `pgx.Ping`)
- **Prometheus Metrics:** `GET /metrics` (метрики HTTP-запросов, латентности, Go runtime)
- **OpenAPI 3.1 Docs:** `GET /api/docs`, `GET /api/openapi.json` (`.yaml`) и `GET /api/schemas/{name}.json`
- **Диагностический архив Support ZIP:** Web UI → *Поддержка и логи* → «Скачать Support ZIP» (секреты и пароли автоматически заменяются на `***REDACTED***`).
- **Журнал systemd:** `journalctl -u artifact-registry -f`

### 8.3. Обновление версии

1. Выполните резервное копирование (п. 8.1).
2. Остановите сервис: `sudo systemctl stop artifact-registry`.
3. Замените бинарник `/usr/local/bin/artifact-registry` новой версией.
4. Примените миграции: `sudo -u artifact-registry /usr/local/bin/artifact-registry migrate -c /etc/artifact-registry/config.yaml`.
5. Запустите сервис: `sudo systemctl start artifact-registry` и проверьте `/readyz`.
