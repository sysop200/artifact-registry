# Artifact Registry — Система управления репозиториями и хранилищем артефактов

Высокопроизводительный корпоративный реестр артефактов на **Go 1.26** с контентно-адресуемым хранением (CAS), ролевой моделью доступа (RBAC), неизменяемым журналом аудита и подключаемыми модулями для пакетных менеджеров и контейнерных образов.

Система проектируется для **нативного развертывания** в Linux (RHEL / Rocky / Fedora / Debian / Astra Linux) в виде единого статического бинарного файла без зависимости от Docker в production-окружении.

---

## Текущий статус реализации

### Фаза 1. Проектирование и базовое ядро (Завершена)
* **Архитектура:** модульный монолит по принципам Clean Architecture (`cmd/registry`, `internal/{app,config,domain,infrastructure,modules,security,transport}`, `pkg/{hasher,singleflight}`).
* **Конфигурационный слой (`internal/config/config.go`, `configs/config.yaml`):** загрузка параметров сервера, БД, хранилища, политики безопасности и динамического включения модулей форматов.
* **Потоковый валидатор целостности (`pkg/hasher/stream.go`):** вычисление SHA-256 и MD5 на лету через `io.MultiWriter` без загрузки файлов в оперативную память.
* **Хранилище блобов (`internal/infrastructure/storage/`):**
  * Дедупликация данных по SHA-256 (Content-Addressable Storage).
  * `FilesystemStore`: локальное POSIX-хранилище с изоляцией доступа на уровне дескрипторов ядра ОС через `os.Root` (защита от Path Traversal) и атомарным переносом временных файлов.
  * `S3Store`: клиент для S3-совместимых объектных хранилищ (MinIO / Ceph / AWS S3).
* **Слой метаданных и движок ядра (`internal/infrastructure/database/postgres.go`, `internal/domain/engine.go`):**
  * Автоматическая инициализация и миграция схемы PostgreSQL.
  * Движок `RepositoryEngine` с транзакционной проверкой правила неизменяемости (`is_immutable = true`, блокировка перезаписи релизов).

### Фаза 2. Безопасность, RBAC, аудит и HTTP-транспорт (Завершена)
* **Аутентификация (`internal/security/auth/password.go`, `internal/transport/http/middleware/auth.go`):**
  * Хэширование паролей по стандарту **Argon2id** и проверка за константное время (`subtle.ConstantTimeCompare`).
  * Генерация и проверка Personal Access Tokens (PAT) с префиксом `art_` по хэшу SHA-256.
  * Поддержка `Bearer Token`, `HTTP Basic Auth` (для CLI-клиентов `podman`, `docker`, `npm`, `pip`) и анонимного чтения.
  * Автоматическое создание дефолтного администратора (`bootstrap_admin`) при первом запуске с обязательной сменой пароля (`must_change_password = true`).
* **Ролевой доступ (`internal/security/rbac/rbac.go`):**
  * Матрица ролей: `admin`, `maintainer`, `developer`, `reader`, `anonymous`.
  * Индивидуальное управление анонимным чтением на уровне каждого репозитория (`allow_anonymous`).
* **Подсистема аудита (`internal/security/audit/logger.go`):**
  * Асинхронный буферизованный воркер записи неизменяемых событий в таблицу `audit_logs` с гарантированным сбросом очереди при остановке сервиса.
* **Базовый HTTP-транспорт (`internal/transport/http/router.go`):**
  * Эндпоинты проверки состояния, профиля, смены пароля, выпуска PAT-токенов, управления репозиториями и универсальной загрузки/скачивания артефактов.

### Фаза 3. Модули пакетных менеджеров и реестров образов (В процессе)
* **Дедупликация запросов к апстриму (`pkg/singleflight/group.go`):** защита от лавинообразных параллельных запросов при промахе кэша (Cache Miss).
* **Модуль OCI / Docker Registry V2 (`internal/modules/docker/`) — Завершен:**
  * Поддержка спецификации **OCI Distribution v2** для клиентов `podman`, `docker`, `skopeo`, `crane`.
  * **Hosted-режим:** сессии загрузки слоев (`POST` -> `PATCH` -> `PUT` с проверкой `digest`), сохранение манифестов с поддержкой политики `is_immutable`, отдача слоев и манифестов.
  * **Proxy-режим (`pull-through cache`):** сквозное кэширование образов и слоев из внешних реестров (Docker Hub, Quay, GHCR) с поддержкой `WWW-Authenticate: Bearer` handshake, TTL манифестов и graceful fallback.
* **Модуль NPM Registry (`internal/modules/npm/`) — Завершен:**
  * Поддержка стандартных клиентов `npm`, `yarn`, `pnpm` (включая scoped-пакеты `@scope/package`).
  * **Hosted-режим:** обработка `npm publish` (декодирование `.tgz` из `_attachments`, сохранение в CAS `BlobStore`, проверка `is_immutable`).
  * **Proxy-режим:** проксирование метаданных пакетов с перезаписью ссылок `dist.tarball` на локальный сервер и потоковым кэшированием `.tgz` архивов.

---

## Структура проекта

```text
artifact-registry/
├── cmd/
│   └── registry/
│       └── main.go                      # Точка входа, запуск HTTP-сервера и graceful shutdown
├── configs/
│   └── config.yaml                      # Конфигурация сервера, БД, хранилища, безопасности и модулей
├── deployments/
│   └── docker-compose.yaml              # PostgreSQL для локальной разработки и тестирования
├── internal/
│   ├── app/
│   │   └── app.go                       # Инициализация слоев приложения и bootstrap администратора
│   ├── config/
│   │   └── config.go                    # Парсинг YAML-конфигурации
│   ├── domain/
│   │   ├── artifact.go                  # Модели артефактов и метаданных
│   │   ├── audit.go                     # Модель событий журнала аудита
│   │   ├── engine.go                    # Ядро репозиторного движка (Upload / Download / Immutability)
│   │   ├── repository.go                # Модели репозиториев (hosted, proxy, group) и ошибок
│   │   └── user.go                      # Модели пользователей, токенов и ролей
│   ├── infrastructure/
│   │   ├── database/
│   │   │   ├── migrations/              # SQL-миграции схемы PostgreSQL
│   │   │   └── postgres.go              # Пул соединений pgx и запросы к БД
│   │   └── storage/
│   │       ├── blobstore.go             # Интерфейс CAS-хранилища блобов
│   │       ├── filesystem.go            # Локальное хранилище на базе os.Root
│   │       └── s3.go                    # Адаптер S3-совместимого хранилища
│   ├── modules/
│   │   ├── docker/
│   │   │   ├── handler.go               # Обработчик OCI / Docker Registry V2 (Hosted + Proxy)
│   │   │   └── proxy.go                 # Клиент проксирования OCI с Bearer Token handshake
│   │   └── npm/
│   │       └── handler.go               # Обработчик NPM Registry (Hosted + Proxy)
│   ├── security/
│   │   ├── audit/
│   │   │   └── logger.go                # Асинхронный воркер записи аудита
│   │   ├── auth/
│   │   │   └── password.go              # Argon2id и генерация SHA-256 токенов
│   │   └── rbac/
│   │       └── rbac.go                  # Контроллер матрицы ролевого доступа
│   └── transport/
│       └── http/
│           ├── middleware/
│           │   └── auth.go              # Извлечение и проверка Bearer / Basic Auth
│           └── router.go                # Маршрутизация REST API и подключаемых модулей
├── pkg/
│   ├── hasher/
│   │   └── stream.go                    # Потоковый расчет SHA-256 и MD5
│   └── singleflight/
│       └── group.go                     # Дедупликация параллельных запросов к апстриму
├── Makefile                             # Команды сборки, запуска БД и тестов
├── go.mod
└── README.md

```

---

## Быстрый старт и проверка

### 1. Запуск PostgreSQL (для разработки)

```bash
make compose-up

```

### 2. Сборка и запуск сервиса

```bash
make build
./bin/artifact-registry -config configs/config.yaml

```

### 3. Проверка безопасности и запуск тестов

```bash
# Статический анализатор безопасности
gosec ./...

# Запуск всех модульных и интеграционных тестов с детектором гонок
go test -race -count=1 -v ./...

```

---

## Примеры работы с API и клиентами

### 1. Смена пароля администратора при первом запуске

```bash
curl -X POST [http://127.0.0.1:8080/api/v1/auth/change-password](http://127.0.0.1:8080/api/v1/auth/change-password) \
  -u "admin:ChangeMeImmediately123!" \
  -H "Content-Type: application/json" \
  -d '{"new_password": "NewSuperSecurePassword2026!"}'

```

### 2. Выпуск Personal Access Token (PAT)

```bash
curl -X POST [http://127.0.0.1:8080/api/v1/auth/tokens](http://127.0.0.1:8080/api/v1/auth/tokens) \
  -u "admin:NewSuperSecurePassword2026!" \
  -H "Content-Type: application/json" \
  -d '{"name": "ci-deploy-token", "role": "admin"}'

```

### 3. Создание репозиториев (OCI/Docker и NPM)

```bash
# Локальный immutable-репозиторий для контейнерных образов
curl -X POST [http://127.0.0.1:8080/api/v1/repositories](http://127.0.0.1:8080/api/v1/repositories) \
  -H "Authorization: Bearer <ВАШ_ТОКЕН>" \
  -H "Content-Type: application/json" \
  -d '{"key": "containers", "format": "docker", "type": "hosted", "is_immutable": true, "allow_anonymous": true}'

# Прокси-кэш для внешнего NPM-реестра
curl -X POST [http://127.0.0.1:8080/api/v1/repositories](http://127.0.0.1:8080/api/v1/repositories) \
  -H "Authorization: Bearer <ВАШ_ТОКЕН>" \
  -H "Content-Type: application/json" \
  -d '{"key": "npm-proxy", "format": "npm", "type": "proxy", "allow_anonymous": true, "upstream_url": "[https://registry.npmjs.org](https://registry.npmjs.org)"}'

```

### 4. Использование штатных клиентов

* **Podman / Docker:**
```bash
podman login --tls-verify=false 127.0.0.1:8080
podman tag alpine:latest 127.0.0.1:8080/containers/library/alpine:3.20
podman push --tls-verify=false 127.0.0.1:8080/containers/library/alpine:3.20

```


* **NPM:**
```bash
npm install lodash --registry=[http://127.0.0.1:8080/npm/npm-proxy/](http://127.0.0.1:8080/npm/npm-proxy/)

```



---

## Организация Git-хранилища (Git Workflow)

### Структура веток

* **`main`** — стабильная ветка с верифицированными релизами (прошедшими `gosec` и `go test -race`).
* **`develop`** — основная интеграционная ветка разработки.
* **`feat/phase-3-<module>`** — тематические ветки для изолированной разработки модулей форматов (например, `feat/phase-3-pypi`, `feat/phase-3-nuget`, `feat/phase-3-helm`).

### Инициализация и фиксация текущего состояния

```bash
# Инициализация репозитория с основной веткой main
git init -b main

# Добавление исходного кода и документации
git add .gitignore README.md go.mod go.sum Makefile configs/ deployments/ cmd/ internal/ pkg/

# Фиксация текущего состояния (Ядро, Безопасность, OCI/Docker, NPM)
git commit -m "feat(core,security,oci,npm): реализация ядра, RBAC, аудита и модулей OCI/NPM"

# Создание ветки разработки для дальнейшей работы
git checkout -b develop

```

---

## Дорожная карта (Оставшиеся этапы)

### Фаза 3. Модули языковых пакетов (продолжение)

1. **Модуль PyPI (`internal/modules/pypi`):** реализация Simple Repository API (PEP 503 / PEP 691), обслуживание `.whl` и `.tar.gz` (Hosted + Proxy).
2. **Модуль NuGet (`internal/modules/nuget`):** поддержка V3 Service Index (`index.json`), поиска и пакетов `.nupkg` (Hosted + Proxy).
3. **Модули Helm и Maven (`internal/modules/helm`, `internal/modules/maven`):** генерация `index.yaml` для чартов, обслуживание `pom.xml`, `.jar` и контрольных сумм.

### Фаза 4. Системные пакеты ОС (APT / DEB и RPM)

1. Парсеры заголовков `.deb` и `.rpm` с защитой от Path Traversal / Zip-Slip.
2. Асинхронный воркер переиндексации с debounce-таймером для формирования `Packages.gz`, `Release` (APT) и `repodata/repomd.xml` (RPM).
3. Подсистема криптографического GPG-подписания индексов (`InRelease`, `Release.gpg`, `repomd.xml.asc`).

### Фаза 5. Веб-интерфейс (Web UI на русском языке)

1. Разработка SPA (TypeScript + React/Vue) с полной локализацией интерфейса на русский язык.
2. Экран принудительной смены пароля при первом входе администратора.
3. Навигатор репозиториев (группировка по типам артефактов), управление пользователями, токенами, анонимным доступом и просмотр журнала аудита.

### Фаза 6. Нативное развертывание в Production и тестирование

1. Интеграционное тестирование со штатными клиентами (`podman`, `npm`, `pip`, `dnf`, `apt`).
2. Сборка нативных установочных пакетов (`.rpm` и `.deb`) с бинарным файлом сервиса.
3. Подготовка конфигураций `systemd` unit-файла, нативного PostgreSQL и обратного прокси (Nginx/Angie) с терминацией TLS.