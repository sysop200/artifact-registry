# Техническое задание (ТЗ): Разработка универсального менеджера артефактов «Artifact Registry» на Go

> **Статус документа:** Редакция **v2.0 (Согласованное ТЗ)**  
> **Название продукта:** **Artifact Registry** (локальный Go-модуль `artifact-registry`, бинарник `artifact-registry`)  
> **Целевой каталог проекта:** `/home/nmv/Project/artifact-registry`  
> **Лицензия:** **MIT License** (открытое ПО для совместного использования и разработки)  
> **Целевая платформа разработки:** Go (Golang) **1.27+**, Kali Linux 2026.02, JetBrains GoLand, современный Web SPA  
> **Референс по функциональности:** Sonatype Nexus Repository Core `3.89.0` (`nexus-public`)

---

## 1. Общие сведения и цели проекта

### 1.1 Назначение системы
Создать высокопроизводительный, легковесный, модульный менеджер бинарных артефактов и пакетов **Artifact Registry** с архитектурой полностью на языке **Go (Golang) 1.27+** и современным одностраничным Web-интерфейсом. Система обеспечивает единую точку хранения внутренних сборок (`hosted`) и кэширующего проксирования внешних реестров (`proxy`) для разработчиков и CI/CD-конвейеров.

> **Осознанное упрощение архитектуры:** групповые репозитории (`group`) **исключены** из требований продукта ввиду отсутствия востребованности. Поддерживаются только два типа репозиториев: **`hosted`** и **`proxy`**.

### 1.2 Ключевые архитектурные принципы
1. **Единый нативный бинарник без обязательной контейнеризации в production:**
   - Деплой одним исполняемым файлом `artifact-registry` со встроенным Web UI (`//go:embed`) + файл конфигурации YAML + `systemd` unit + нативная поддержка HTTPS/TLS (для `docker`/`oci` и веб-доступа без обязательного reverse proxy).
   - Запуск за < 1 секунду, потребление RAM в простое < 100 МБ.
   - `docker-compose.yml` (PostgreSQL 16 + MinIO) используется **исключительно для локальной разработки и тестирования** (в т.ч. в JetBrains GoLand).
2. **Чистая архитектура без legacy-долга:**
   - Никакого ExtJS, Ext.Direct, двойных роутеров и 5-секундного SHA-1 polling.
   - Единый документированный **REST API (OpenAPI 3.1)** + **SSE (Server-Sent Events)** для real-time статусов задач, системных уведомлений и стриминга логов.
   - Явная передача зависимостей через конструкторы без скрытой рефлексии и compile-time AOP.
3. **Потоковая работа с артефактами (Streaming I/O):** загрузка и скачивание многогигабайтных артефактов через `io.Reader` / `io.Writer` без буферизации тела в RAM, одновременный подсчёт контрольных сумм (`SHA-1`, `SHA-256`, `SHA-512`, `MD5`) через `io.MultiWriter`.
4. **Поэтапное развитие хранилища:** в первой версии (**v1**) реализуется надёжное локальное файловое хранилище (**`FileBlobStore`**) за чистым интерфейсом `blobstore.BlobStore`, что позволяет без изменения ядра подключить **`S3BlobStore`** в версии **v2**.
5. **Единая плагинная архитектура форматов с первого дня:** интерфейс `format.Plugin` изначально проектируется под все 9 форматов:
   - **Приоритет v1 (6 форматов):** **`raw`**, **`apt`**, **`rpm`**, **`pypi`**, **`npm`**, единый **`docker / oci`** (включает Helm OCI и произвольные OCI-артефакты).
   - **Версия v2 (3 формата, очерёдность не критична):** **`maven2`**, **`helm`** (классический `index.yaml`), **`nuget`**.
6. **Безопасность «из коробки»:** `Argon2id` для паролей, `AES-256-GCM` для секретов с ротацией ключей, `HMAC-SHA256` для вебхуков, защита от SSRF (на уровне `DialContext`), CSRF, path traversal, clickjacking, настраиваемый CORS и журнал аудита.

---

## 2. Целевой технологический стек

### 2.1 Backend (Go 1.27+ / JetBrains GoLand)
| Слой | Технология / Библиотека | Обоснование |
|---|---|---|
| **Язык и рантайм** | **Go 1.27+** (локальный модуль `artifact-registry`) | Высокая конкурентность (горутины, `singleflight`), нативная компиляция в один файл, низкий memory footprint. |
| **HTTP-сервер и роутинг** | `net/http` + **`go-chi/chi/v5`** | Идиоматичный, совместимый со стандартным `http.Handler`, чистые middleware-цепочки, встроенная поддержка TLS. |
| **OpenAPI 3.1 / Валидация** | **`huma/v2`** + `go-playground/validator/v10` | Автогенерация OpenAPI 3.1 и документации напрямую из Go-структур, встроенная поддержка ошибок RFC 7807. |
| **База данных** | **PostgreSQL 16+** (`jackc/pgx/v5`) | Единая СУБД для dev и prod: нативные `JSONB`, `UUID`, `INET`, полнотекстовый поиск (`tsvector` + GIN + `pg_trgm`), `LISTEN/NOTIFY`, advisory locks. |
| **SQL-слой и миграции** | **`pgx/v5`** (параметризованный SQL) + **`pressly/goose/v3`** (`embed.FS`) | Детерминированные миграции, встроенные в бинарник, и параметризованные запросы `pgx/v5` без внешних генераторов кода. |
| **Хранение блобов** | **v1:** `FileBlobStore` (локальная ФС)<br>**v2:** `S3BlobStore` (`aws/aws-sdk-go-v2` — AWS S3 / MinIO / Ceph / Yandex OS) | Чёткий интерфейс `BlobStore` в v1; акцент v1 на надёжность и производительность локальной файловой версии. |
| **Кэширование** | **`maypok86/otter`** (in-memory LRU/S3-FIFO) | Negative Cache (404), кэш RBAC-прав, кэш DNS Anti-SSRF. |
| **Защита от Thundering Herd** | **`golang.org/x/sync/singleflight`** | Дедупликация параллельных proxy-запросов к upstream и пересборки индексов/метаданных. |
| **Планировщик задач** | **`robfig/cron/v3`** + персистентная обёртка на PostgreSQL (advisory/lease lock) | Расписания Cron/Manual/Once/Interval, история запусков, отмена через `context.CancelFunc`, защита от двойного запуска. |
| **Криптография и подписи** | `golang.org/x/crypto/argon2`, `crypto/aes` (GCM), `crypto/hmac` (SHA-256), `golang-jwt/jwt/v5`, `ProtonMail/gopenpgp/v3` (GPG для APT/RPM) | Современные криптостандарты, чистая Go-реализация генерации ключей и GPG-подписи `InRelease`/`Release.gpg` и `repomd.xml.asc`. |
| **Логирование и Наблюдаемость** | Стандартный **`log/slog`** (JSON/text + per-task log writer), **Prometheus** (`client_golang`), **OpenTelemetry** (`otel`) | Структурированные логи, `/metrics`, трассировка, `/healthz` и `/readyz`. |
| **Конфигурация** | YAML + Env (`knadh/koanf/v2`) | Приоритет: Defaults → `config.yaml` → ENV (`AR_*`) → CLI flags. |

### 2.2 Frontend (Modern SPA, встроенный в Go-бинарник)
| Слой | Технология | Обоснование |
|---|---|---|
| **Язык и сборщик** | **TypeScript 5.x** + **Vite 6** | Строгая типизация, мгновенный HMR, code-splitting, генерация TS-клиента из OpenAPI (`openapi-typescript`). |
| **UI-фреймворк** | **React 19** | Зрелая экосистема, удобная для инженеров, привыкших к Nexus. |
| **Дизайн-система и палитра** | **Tailwind CSS v4 + shadcn/ui (Radix UI)** + `@tanstack/react-table` + `lucide-react` | Минимальный размер бандла под `//go:embed`, полная доступность (a11y/ARIA) и полный контроль над фирменной **сине-бежевой палитрой** через CSS-токены. |
| **Серверное состояние** | **TanStack Query v5** | Кэширование, инвалидация, оптимистичные обновления, пагинация по `continuationToken`. |
| **Роутинг** | **TanStack Router** (или React Router v7) | Типобезопасные чистые URL (History API без `#`), RBAC route guards, ленивая загрузка страниц. |
| **Формы и валидация** | **React Hook Form + Zod** (+ JSON Schema рендерер для динамических форм задач) | Единая валидация и защита от ухода с несохранённой формы (`useBlocker`). |
| **Real-time обновления** | **Server-Sent Events (SSE)** (`/api/v1/events/stream`) | Мгновенное обновление статусов задач, режима Read-Only, health-checks и стриминг логов. |
| **Локализация** | **`i18next` / `react-i18next`** | **Русский язык (RU)** с первого дня как основной. |
| **Поставка** | `//go:embed all:dist` в Go-бинарник (плюс опция отдачи через Nginx) | Деплой единым исполняемым файлом без необходимости Docker в production. |

---

## 3. Архитектура системы

### 3.1 Высокоуровневая схема компонентов
```mermaid
flowchart TB
    subgraph Clients["Клиенты"]
        BuildTools["APT / DNF(RPM) / pip+twine / npm / Docker+Podman+Helm(OCI) / curl (+ v2: Maven, NuGet)"]
        Browser["Браузер (React 19 + TS SPA, сине-бежевая тема, RU)"]
        ApiClients["REST API / CI-CD / Automation"]
    end

    subgraph GoServer["Artifact Registry (Единый Go 1.27+ бинарник)"]
        HTTP["HTTP/TLS Layer (chi + Middleware: Auth, CSRF, CORS, RateLimit, Metrics, Audit)"]
        
        subgraph Entrypoints["Точки входа"]
            RepoBridge["Repository HTTP Bridge (/repository/{repo}/*)"]
            OciBridge["Docker / OCI Registry v2 (/v2/* — Path-routing + опц. порты)"]
            RestAPI["REST API v1 (/api/v1/* + OpenAPI 3.1)"]
            SSE["SSE Stream (/api/v1/events/stream)"]
            StaticUI["Embedded SPA (//go:embed web/dist)"]
        end

        subgraph Engine["Ядро платформы"]
            RepoMgr["Repository Manager & Pipeline (Hosted / Proxy)"]
            FormatReg["Format Plugin Registry (v1: raw, apt, rpm, pypi, npm, oci | v2: maven2, helm, nuget)"]
            ProxyCore["Proxy Engine (Singleflight, Cache, Anti-SSRF, RoutingRules, AutoBlock)"]
            SearchSvc["Search & BrowseNode Service (PostgreSQL FTS / pg_trgm)"]
            SecSvc["Security & RBAC (v1: Local/PAT/JWT -> v2: OpenLDAP, Roles, Privileges, CSEL->SQL, AES-GCM)"]
            TaskSvc["Scheduler & Maintenance (Cron, Cleanup, Compaction, Rebuilds)"]
            EventBus["Internal EventBus + SSE Hub"]
            Lifecycle["Phased Lifecycle Manager + Read-Only Freeze Guard"]
        end

        subgraph Storage["Слой хранения"]
            DB[("PostgreSQL 16+")]
            BlobMgr["BlobStore Manager (v1: FileBlobStore | v2: S3BlobStore)"]
        end
    end

    BuildTools --> HTTP
    Browser --> HTTP
    ApiClients --> HTTP

    HTTP --> RepoBridge & OciBridge & RestAPI & SSE & StaticUI

    RepoBridge & OciBridge --> RepoMgr
    RestAPI --> RepoMgr & SecSvc & TaskSvc & SearchSvc & BlobMgr
    RepoMgr --> FormatReg & ProxyCore & SecSvc & BlobMgr & DB
    FormatReg --> DB & BlobMgr
    SearchSvc --> DB
    TaskSvc --> RepoMgr & BlobMgr & DB & EventBus
    EventBus --> SSE & SearchSvc
```

### 3.2 Структура проекта (`/home/nmv/Project/artifact-registry`)
```text
artifact-registry/
├── cmd/
│   └── artifact-registry/
│       └── main.go                   # Точка входа CLI (serve, migrate, reset-password, compact)
├── internal/
│   ├── app/                          # Сборка зависимостей (DI), Phased LifecycleManager, Graceful Shutdown
│   ├── config/                       # Загрузка YAML/ENV(AR_*)/flags, валидация конфига, TLS-настройки
│   ├── database/                     # Подключение pgx/v5 (PostgreSQL), миграции goose, транзакции, freeze-guard
│   │   └── migrations/               # Встроенные SQL-миграции (00001_core_storage … 00006_ssl_cert_metadata)
│   ├── events/                       # Внутренняя типизированная шина событий + SSE hub
│   ├── blobstore/                    # Интерфейс BlobStore, SoftDelete, Compaction, Quotas, Metrics
│   │   ├── file/                     # Локальное файловое хранилище FileBlobStore (v1)
│   │   └── s3/                       # Реализация S3BlobStore (v2)
│   ├── repository/                   # Движок репозиториев: Manager, Recipe (Hosted/Proxy), Pipeline, ContentService
│   │   ├── proxy/                    # ProxyEngine: singleflight, cache TTL, 304, negative cache, auto-block, anti-SSRF
│   │   ├── routing/                  # Routing Rules (ALLOW/BLOCK regex engine + preview)
│   │   └── browse/                   # Асинхронный генератор дерева BrowseNode
│   ├── formats/                      # Плагины форматов (единый интерфейс format.Plugin)
│   │   ├── registry.go               # Реестр плагинов и фабрика маршрутов
│   │   ├── raw/                      # [v1] hosted / proxy + upload
│   │   ├── apt/                      # [v1] hosted / proxy + .deb parser + Packages/Release/InRelease GPG
│   │   ├── rpm/                      # [v1] hosted / proxy + .rpm parser + repodata (repomd/primary/filelists/other) + GPG
│   │   ├── pypi/                     # [v1] hosted / proxy + PEP 503/691 Simple API + twine upload + wheel/sdist
│   │   ├── npm/                      # [v1] hosted / proxy + packument JSON + @scope/pkg + tarballs + dist-tags
│   │   ├── oci/                      # [v1] hosted / proxy — единый Docker Registry v2 + OCI Distribution v1.1
│   │   ├── maven2/                   # [v2] hosted / proxy + GAV + metadata rebuild + POM + snapshots
│   │   ├── helm/                     # [v2] hosted / proxy + Chart.yaml + index.yaml (OCI Helm уже в oci/)
│   │   └── nuget/                    # [v2] hosted / proxy + NuGet v3 Service Index + .nupkg/.nuspec
│   ├── search/                       # Индексация (async worker pool) и поиск (PostgreSQL tsvector + pg_trgm)
│   ├── selector/                     # Лексер/парсер CSEL -> AST -> валидатор -> безопасный SQL-генератор (PG)
│   ├── cleanup/                      # Cleanup Policies: критерии, движок очистки, Preview, CSV Dry-Run
│   ├── security/                     # AuthN (v1: Local, Anonymous, PAT, JWT; v2: OpenLDAP), AuthZ (RBAC), CSRF, Secrets
│   ├── scheduler/                    # Планировщик задач (Cron/Once/Manual), PG advisory locks, per-task логи
│   ├── audit/                        # Аудит-лог (JSON файл + таблица БД + Webhook dispatcher)
│   ├── webhook/                      # Асинхронная очередь вебхуков с ограниченным буфером, ретраями и HMAC-SHA256
│   ├── email/                        # SMTP-клиент (TLS/STARTTLS, Custom TrustStore, тестовая отправка)
│   ├── ssl/                          # Управление пользовательским TrustStore (PEM, импорт с host:port)
│   ├── support/                      # Генератор Support ZIP (sysinfo, goroutine dump, metrics, санитизированный конфиг)
│   ├── httpclient/                   # Централизованный outbound http.Client (Proxy, Auth, Timeouts, TrustStore, Anti-SSRF)
│   ├── mime/                         # Определение MIME по magic bytes + расширению + правилам формата
│   └── api/                          # HTTP-слой: chi router, REST v1 handlers, OpenAPI 3.1, SSE, HTTP Bridge, OCI Bridge
├── web/                              # Frontend SPA (React 19 + TypeScript + Vite + Tailwind v4 / shadcn/ui)
│   ├── src/
│   │   ├── api/                      # Автогенерируемый OpenAPI клиент + SSE client
│   │   ├── components/               # Общие UI-компоненты, Layout, DynamicForm, Tables, Tree
│   │   ├── features/                 # Модули экранов (browse, search, upload, repositories, blobstores, security, ...)
│   │   ├── routes/                   # Типобезопасный роутинг и RBAC guards
│   │   ├── styles/                   # CSS-токены сине-бежевой палитры (light / dark)
│   │   └── i18n/                     # Локализация ru.json
│   └── embed.go                      # //go:embed all:dist
├── docs/
│   ├── TECHNICAL_SPEC_GO.md          # Текущее ТЗ
│   └── ROADMAP.md                    # Живой план реализации со статусами стадий и планом следующей фазы
├── deploy/
│   ├── systemd/                      # artifact-registry.service + пример config.yaml для prod-деплоя одним бинарником
│   └── dev/
│       └── docker-compose.yml        # PostgreSQL 16 + MinIO (для локальной разработки в GoLand)
├── LICENSE                           # MIT License
├── go.mod                            # module artifact-registry (go 1.27)
└── Makefile
```

### 3.3 Жизненный цикл приложения (`LifecycleManager`)
Упорядоченный запуск и обратная корректная остановка (graceful shutdown по `SIGINT`/`SIGTERM`):
1. `Config & Logger` → инициализация `slog`, проверка рабочих директорий (`data/`, `blobs/`, `logs/`).
2. `Database & Migrations` → пул соединений `pgxpool` (PostgreSQL), проверка подключения, автовыполнение миграций `goose`.
3. `Crypto & Secrets` → загрузка мастер-ключа шифрования (`AR_MASTER_KEY` / файл ключа).
4. `BlobStores` → инициализация настроенных `FileBlobStore` (в v2 также `S3BlobStore`), запуск периодического сброса метрик в БД.
5. `EventBus` → запуск воркеров событий (асинхронная индексация поиска, `BrowseNode`, аудит, вебхуки).
6. `Security` → инициализация Local Realm (и цепочки Realms), загрузка ролей/привилегий, генерация первичного пароля `admin` в `data/admin.password` при первом запуске.
7. `Repositories` → инициализация всех репозиториев (`hosted`/`proxy`) и подключение форматных плагинов.
8. `Scheduler` → запуск планировщика фоновых задач.
9. `HTTP/TLS Server` → открытие основного порта (по умолчанию `:8081`, HTTP или HTTPS) и опциональных выделенных портов, заданных в конфиге отдельных `oci`-репозиториев.

---

## 4. Функциональные требования

### 4.1 Движок репозиториев
Каждый репозиторий характеризуется уникальным именем (`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,199}$`; **для формата `oci` — строго нижний регистр `^[a-z0-9][a-z0-9._-]{0,127}$`** по стандарту OCI Distribution), форматом, типом (**`hosted`** или **`proxy`**), статусом (`online: true/false`), привязкой к `BlobStore` и набором политик.

#### 4.1.1 Общий конвейер обработки HTTP (`/repository/{repoName}/{path}`)
1. **Path Normalization & Security:** отклонение path traversal (`..`, null-bytes), установка `Content-Security-Policy: sandbox`, `X-Content-Type-Options: nosniff`.
2. **Metrics & Tracing:** запись latency, HTTP-кода, объёма трафика, `repository_name`, `format`.
3. **Authentication & Authorization:** проверка `repository-view:<format>:<repo>:<action>` и `Content Selector` прав (HTTP Basic Auth, Personal Access Token / Bearer, Docker Bearer Token, Session/JWT Cookie, Anonymous).
4. **Online / Freeze Check:** `503 Service Unavailable` если репозиторий offline; `423 Locked` / `503` на пишущие запросы (`PUT`/`POST`/`PATCH`/`DELETE`) в режиме Read-Only Freeze.
5. **Routing Rules (для Proxy):** проверка `path + query` по `ALLOW`/`BLOCK` regex-правилам; при блокировке — `403 Forbidden`.
6. **Conditional Requests:** обработка `If-None-Match`, `If-Modified-Since`, `If-Match`, `If-Unmodified-Since` (`304` / `412`).
7. **Range Requests (Partial Fetch):** поддержка `Range: bytes=...` (`206 Partial Content`, `Accept-Ranges: bytes`).
8. **Write Policy (для Hosted):** `ALLOW`, `ALLOW_ONCE` (запрет перезаписи — `400`/`409`), `DENY` / `READ_ONLY`.
9. **Strict Content-Type Validation:** проверка соответствия MIME-типа по magic bytes + расширению.
10. **Last-Downloaded Tracking:** асинхронное (батчируемое) обновление `last_downloaded` без задержки ответа клиенту.
11. **Режим диагностики (`?describe=json`):** вывод отладочной информации о маршруте, правилах и статусе (только с правами администратора).

#### 4.1.2 Hosted-репозитории
- Приём артефактов через нативные протоколы клиентов (`apt`/`curl`, `dnf`/`curl`, `twine upload`, `npm publish`, `docker`/`podman push`, `helm push oci://`, в v2 `mvn deploy`, `nuget push`), через REST Upload API и через Web UI.
- Удаление артефактов/компонентов (`DELETE`) с автоматической пересборкой форматных метаданных/индексов и переводом неиспользуемых блобов в soft-delete.

#### 4.1.3 Proxy-репозитории
- **Двухуровневый TTL:** раздельные `contentMaxAge` (по умолчанию 1440 мин; `-1` = бесконечно для иммутабельных релизов) и `metadataMaxAge` (по умолчанию 1440 мин).
- **Thundering-Herd Protection:** `singleflight.Group` по ключу `(repoID, path, query)` — при 100 одновременных запросах одного файла в upstream уходит ровно 1 HTTP-запрос.
- **Conditional Upstream Fetch:** при истечении TTL отправляется `If-None-Match` / `If-Modified-Since`; при `304 Not Modified` обновляется `last_verified` без повторного скачивания.
- **Negative Cache:** кэширование ответов `404` от upstream с настраиваемым TTL и лимитом записей.
- **Auto-Blocking & Graceful Stale Fallback:** при серии сетевых ошибок / 5xx upstream репозиторий автоматически переводится в `auto_blocked` с экспоненциальным backoff (40 сек – 1 час), при этом **устаревшие кэшированные артефакты продолжают отдаваться клиентам**.
- **Anti-SSRF:** проверка IP в `DialContext` (защита от DNS rebinding): безусловная блокировка `169.254.169.254` и настраиваемая блокировка приватных подсетей (`127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `::1`, `fc00::/7`) с белыми списками IP/доменов.
- **Ручная инвалидация кэша:** кнопка/API «Invalidate Cache» сбрасывает `cache_token` репозитория.

---

### 4.2 Поддерживаемые форматы пакетов (`format.Plugin`)

Все форматы реализуют единый Go-интерфейс `format.Plugin` (парсинг координат/метаданных, протокольные HTTP-обработчики, загрузка через UI/REST, дерево `BrowseNode`, атрибуты поиска, задачи пересборки индексов, UI-сниппеты подключения).

#### Приоритет версии 1 (v1 — 6 форматов, `hosted` / `proxy`)

| № | Формат | Спецификация протокола, метаданных и ключевые механики |
|---|---|---|
| **1** | **`raw`** | Произвольная иерархия путей `/dir/subdir/file.ext`; `Content-Disposition` (`INLINE`/`ATTACHMENT`); опциональный редирект `/` → `/index.html`; загрузка одиночных и множественных файлов с указанием директории; `PUT`/`GET`/`HEAD`/`DELETE`. |
| **2** | **`apt`** | Парсинг `.deb` (`ar` + `control.tar.{gz,xz,zst}` → Debian `ControlFile`) на чистом Go; хранение в `pool/...`, кэширование control-секций в `format_kv`; генерация `dists/<dist>/main/binary-<arch>/Packages{,.gz,.bz2}`, `Release` и GPG-подпись **`Release.gpg`** / **`InRelease`** (`gopenpgp`, поддерживается как загрузка своего ключа, так и автогенерация GPG-ключа в системе + скачивание публичного `.asc`); `POST /` (upload `.deb`), `POST /rebuild-indexes`; проксирование стандартных и `flat` Debian/Ubuntu/Kali-репозиториев. |
| **3** | **`rpm`** *(YUM/DNF)* | Парсинг бинарного заголовка `.rpm` (Lead + Signature + Header: `Name`, `Epoch`, `Version`, `Release`, `Arch`, `Summary`, `Requires`, `Provides`, `Files`, `Changelog`) на чистом Go; кэширование XML-фрагментов в `format_kv`; настраиваемая глубина `repodataDepth` (0..5); генерация стандартных метаданных `createrepo_c` — **`repodata/repomd.xml`**, **`primary.xml.gz`**, **`filelists.xml.gz`**, **`other.xml.gz`** (с SHA-256) и опциональная GPG-подпись **`repomd.xml.asc`** (`gopenpgp` + экспорт публичного ключа); загрузка `PUT /<path>/<pkg>.rpm` + автоматическая (debounced) и ручная пересборка `repodata`. |
| **4** | **`pypi`** | PEP 503 (HTML Simple Repository API `/simple/{normalized-name}/`) + PEP 691 (JSON Simple API по `Accept: application/vnd.pypi.simple.v1+json`); нормализация имён пакетов (PEP 503); загрузка через стандартный `twine` (`POST /` multipart с `:action=file_upload`, `content`, `sha256_digest`); парсинг `.whl` (ZIP → `*.dist-info/METADATA`) и `.tar.gz`/`.zip` (`PKG-INFO`); проксирование `pypi.org` с перезаписью ссылок на локальный URL прокси. |
| **5** | **`npm`** | npm Registry HTTP API — обычные и scoped-пакеты (`@scope/pkg` и `@scope%2fpkg`); хранение и генерация packument JSON (`GET /<pkg>`), dist-tags (`GET/PUT/DELETE /-/package/<pkg>/dist-tags`), скачивание tarball (`GET /<pkg>/-/<tarball>.tgz`), публикация (`PUT /<pkg>` с извлечением base64 `_attachments` в BlobStore и валидацией `shasum`/`integrity` SRI), unpublish (`DELETE`), `npm login` (`PUT /-/user/org.couchdb.user:<name>` → Bearer токен), `GET /-/v1/search`, `GET /-/ping`. Для `proxy`: переписывание `dist.tarball` URL на локальный адрес репозитория. |
| **6** | **`oci`** *(единый **Docker / OCI**)* | **Единый движок OCI Distribution Specification v1.1 + Docker Registry HTTP API v2:** поддерживает классические Docker-образы (Manifest v2 Schema 2, Manifest List), **OCI Image Manifest v1**, **OCI Image Index v1** и произвольные **OCI Artifacts** (включая **Helm OCI**, Cosign-подписи, SBOM — `artifactType` и `referrers` API).<br>**Маршрутизация `/v2/` (Вариант 1):**<br>• **По умолчанию — Path-routing на основном порту:** `registry.local:8081/<repo-name>/<image>:<tag>` (первый сегмент `<repo-name>` автоматически маппится на нужный `oci`-репозиторий).<br>• **Опционально — выделенный порт на репозиторий:** в настройках `oci`-репозитория можно задать `httpPort` / `httpsPort` (например `:5000`), тогда клиенты работают напрямую с `registry.local:5000/<image>:<tag>`.<br>**Эндпоинты:** `GET /v2/`, `GET/HEAD/PUT/DELETE /v2/<name>/manifests/<ref>`, `GET/HEAD/DELETE /v2/<name>/blobs/<digest>`, chunked upload `POST /v2/<name>/blobs/uploads/` → `PATCH` → `PUT` (cross-repo mount `?mount=&from=`), `GET /v2/<name>/tags/list`, `GET /v2/_catalog`, `GET /v2/<name>/referrers/<digest>`.<br>**Аутентификация:** Docker/OCI Bearer Token challenge + `GET /v2/token` (обмен Basic Auth / PAT на JWT со scope).<br>**Для `proxy`:** проксирование Docker Hub (`registry-1.docker.io` + `auth.docker.io` + `library/`), GHCR, Quay, корпоративных реестров. |

#### Версия 2 (v2 — подключаемые форматы, очерёдность не критична, `hosted` / `proxy`)
- **`maven2`**: GAV/SNAPSHOT, политики версий (`RELEASE`/`SNAPSHOT`/`MIXED`), `.md5`/`.sha1`/`.sha256`/`.sha512`, `maven-metadata.xml`, `archetype-catalog.xml`, автогенерация `pom.xml`, задача `Remove Snapshots`.
- **`helm`** *(классический)*: `Chart.yaml` из `.tgz`, генерация `index.yaml`, `PUT` / ChartMuseum-совместимый `POST /api/charts`, проксирование `index.yaml` *(OCI Helm Charts работают уже в v1 через формат `oci`)*.
- **`nuget`**: NuGet Server API v3 (`index.json`, FlatContainer, Registration, Search), `.nupkg`/`.nuspec`, `X-NuGet-ApiKey` (PAT).

---

### 4.3 Модель данных и схема БД (PostgreSQL 16+)

Единая реляционная схема PostgreSQL 16+ с нативными типами (`UUID`, `JSONB`, `INET`, `TSVECTOR`, `TIMESTAMPTZ`), композитными индексами по `(repository_id, ...)` и заделом под декларативное партиционирование при росте > 50 млн ассетов.

#### Основные таблицы
1. **`blob_stores`**: `id UUID PK`, `name VARCHAR(200) UNIQUE`, `type VARCHAR(50)` (`file` в v1; `s3` в v2), `config JSONB`, `soft_quota JSONB`, `created_at`, `updated_at`.
2. **`blob_store_metrics`**: `blob_store_id UUID PK FK`, `blob_count BIGINT`, `total_size_bytes BIGINT`, `upload_bytes BIGINT`, `download_bytes BIGINT`, `updated_at`.
3. **`soft_deleted_blobs`**: `id BIGSERIAL PK`, `blob_store_id UUID FK`, `blob_id VARCHAR(255)`, `date_path_ref TIMESTAMPTZ`, `deleted_reason TEXT`, `deleted_at TIMESTAMPTZ`. Индекс `(blob_store_id, deleted_at)`.
4. **`routing_rules`**: `id UUID PK`, `name VARCHAR(200) UNIQUE`, `description TEXT`, `mode VARCHAR(16)` (`ALLOW`/`BLOCK`), `matchers JSONB`, `created_at`, `updated_at`.
5. **`repositories`**: `id UUID PK`, `name VARCHAR(200) UNIQUE`, `format VARCHAR(50)`, `type VARCHAR(32)` (`hosted`/`proxy`), `online BOOLEAN`, `blob_store_id UUID FK`, `routing_rule_id UUID FK NULL`, `config JSONB` (write policy, proxy URL/TTL/auth, форматные настройки: `distribution`, `gpgKeySecretID`, `repodataDepth`, `ociPort` и др.), `cache_token VARCHAR(64)`, `created_at`, `updated_at`.
6. **`components`**: `id UUID PK`, `repository_id UUID FK`, `format VARCHAR(50)`, `namespace VARCHAR(512)`, `name VARCHAR(512)`, `version VARCHAR(256)`, `normalized_version VARCHAR(512)`, `base_version VARCHAR(256)`, `kind VARCHAR(100)`, `prerelease BOOLEAN`, `attributes JSONB`, `entity_version BIGINT DEFAULT 1`, `created_at`, `updated_at`.  
   *Unique:* `(repository_id, namespace, name, version)`.
7. **`asset_blobs`**: `id UUID PK`, `blob_store_id UUID FK`, `blob_ref VARCHAR(512) UNIQUE`, `blob_size BIGINT`, `content_type VARCHAR(255)`, `checksums JSONB` (`sha1`, `sha256`, `sha512`, `md5`), `created_by VARCHAR(200)`, `created_by_ip INET`, `created_at TIMESTAMPTZ`.
8. **`assets`**: `id UUID PK`, `repository_id UUID FK`, `component_id UUID FK NULL`, `asset_blob_id UUID FK NULL`, `path VARCHAR(2048)`, `kind VARCHAR(100)`, `blob_size BIGINT`, `attributes JSONB` (cache `etag`, `last_modified`, `last_verified`, `cache_token`, форматные поля `oci.digest`, `npm.dist_tags` и т.д.), `last_downloaded TIMESTAMPTZ NULL`, `created_at`, `updated_at`.  
   *Unique:* `(repository_id, path)`.
9. **`browse_nodes`**: `id BIGSERIAL PK`, `repository_id UUID FK ON DELETE CASCADE`, `parent_id BIGINT DEFAULT 0`, `display_name VARCHAR(512)`, `request_path VARCHAR(2048)`, `component_id UUID NULL ON DELETE SET NULL`, `asset_id UUID NULL ON DELETE SET NULL`, `package_url VARCHAR(1024)`.  
   *Unique:* `(repository_id, parent_id, display_name)` и `(repository_id, request_path)`.
10. **`search_index`**: денормализованная таблица поиска (`component_id UUID PK`, `repository_id UUID`, `repository_name VARCHAR(200)`, `format VARCHAR(50)`, `namespace VARCHAR(512)`, `name VARCHAR(512)`, `version VARCHAR(256)`, `normalized_version VARCHAR(512)`, `prerelease BOOLEAN`, `checksums_text TEXT`, `paths_text TEXT`, `format_attrs JSONB`, `search_vector TSVECTOR` [GIN], `entity_version BIGINT`, `last_modified TIMESTAMPTZ`) + `pg_trgm` GIN-индексы по `name`/`namespace`/`paths_text`.
11. **`format_kv`**: `(repository_id, category, key)` → `value TEXT` (кэш control-файлов APT, XML-фрагментов RPM, OCI upload sessions, npm dist-tags).
12. **Безопасность:** `users`, `roles`, `privileges`, `user_roles`, `role_roles`, `role_privileges`, `api_tokens` (SHA-256 хэши PAT), `realms_config`, `content_selectors`, `revoked_jwts`, `secrets` (AES-256-GCM с `key_id`), `ssl_certificates`.
13. **Операционные таблицы:** `cleanup_policies`, `repository_cleanup_policies`, `scheduled_tasks`, `task_executions`, `webhooks`, `system_settings` (SMTP, HTTP proxy, Anonymous, Freeze state, Branding, UI settings), `audit_logs`.

---

### 4.4 Подсистема хранения бинарных данных (`BlobStore`)

#### Единый Go-интерфейс
```go
type BlobStore interface {
    Name() string
    Type() string
    Create(ctx context.Context, r io.Reader, headers BlobHeaders) (*BlobInfo, error)
    Open(ctx context.Context, blobID BlobID) (io.ReadCloser, *BlobInfo, error)
    OpenRange(ctx context.Context, blobID BlobID, offset, length int64) (io.ReadCloser, *BlobInfo, error)
    Stat(ctx context.Context, blobID BlobID) (*BlobInfo, error)
    SoftDelete(ctx context.Context, blobID BlobID, reason string) error
    Undelete(ctx context.Context, blobID BlobID) error
    HardDelete(ctx context.Context, blobID BlobID) error
    Compact(ctx context.Context, olderThan time.Duration, inUse CheckInUseFunc) (*CompactStats, error)
    Metrics(ctx context.Context) (*Metrics, error)
}
```

#### Версия 1 (v1 — фокус на файловую реализацию)
- **Локальное файловое хранилище (`FileBlobStore`):**
  - Произвольное число именованных файловых BlobStore (у каждого своя корневая директория на диске/томе, например `data/blobs/default`, `/mnt/storage/docker-blobs`).
  - Date-based раскладка: `content/yyyy/MM/dd/HH/mm/<uuid>.{bytes,meta.json}`.
  - **Атомарная запись:** потоковая запись в `tmp/<uuid>.<rand>.bytes` с одновременным подсчётом `SHA-1`/`SHA-256`/`SHA-512`/`MD5` и размера → запись `meta.json` → опциональный `fsync` → `os.Rename`.
  - **Chunked / Resumable uploads (для Docker/OCI):** потоковая дозапись в `tmp/uploads/<upload-uuid>` с контролем `Content-Range` и финальной проверкой `sha256` digest перед атомарным переносом в `content/...`.
  - **Soft-Delete и Compaction:** запись в `soft_deleted_blobs` + пометка `meta.json`; задача `Compact BlobStore` удаляет файлы старше N дней после проверки `CheckInUseFunc` по БД и подчищает пустые каталоги.
  - **Квоты и метрики:** Soft Quotas (`spaceUsedQuota`, `spaceRemainingQuota` с учётом `statfs`) + периодический сброс счётчиков в `blob_store_metrics`.
  - **Задачи обслуживания:** `Compact BlobStore`, `Recalculate BlobStore Metrics`, `Clean Unused Asset Blobs`, `Reconcile BlobStore`.

#### Дальнейшая разработка (v2)
- **`S3BlobStore`** (`internal/blobstore/s3`): AWS S3, MinIO, Ceph RGW, Yandex Object Storage (multipart upload, SSE-S3 / SSE-KMS, STS AssumeRole, batch `DeleteObjects`). Контейнер **MinIO** в `deploy/dev/docker-compose.yml` закладывается сразу.

---

### 4.5 Поиск, навигация, политики очистки и Content Selectors

1. **Поиск (`/api/v1/search`, `/api/v1/search/assets`, `/api/v1/search/assets/download`):**
   - Полнотекстовый поиск PostgreSQL (`websearch_to_tsquery` + `pg_trgm`), фильтрация по `repository`, `format`, `namespace`, `name`, `version`, `prerelease`, хэшам (`md5`, `sha1`, `sha256`, `sha512`) и форматным полям (`apt.architecture`, `rpm.arch`, `oci.tag`, `oci.digest`, `npm.scope`, `pypi.classifier`, в v2 — `maven.classifier`, `nuget.id`).
   - Сортировка и курсорная пагинация по `continuationToken`, фильтрация по RBAC и Content Selectors непосредственно в SQL.
2. **Дерево обзора (`BrowseNode`):**
   - Асинхронная пакетная индексация (flush каждые 100 ассетов или 2 сек) + задача `Rebuild Browse Nodes`; ленивая подгрузка в UI.
3. **Content Selectors (CSEL → PostgreSQL SQL):**
   - Безопасный парсер: поля `format`, `path`, `coordinate.group`, `coordinate.name`, `coordinate.version`, операторы `==`, `!=`, `=^`, `=~` (RE2 — без риска ReDoS), `&&`, `||`, `(...)`.
   - Компиляция AST в параметризованный PostgreSQL `WHERE` + интерактивный Preview.
4. **Cleanup Policies:**
   - Критерии: формат (`ALL` или конкретный), возраст публикации (`lastBlobUpdated`), давность последнего скачивания (`lastDownloaded`), тип версий (`RELEASES`/`PRERELEASES`), regex пути ассета, удержание последних N версий (`retain`).
   - Привязка к репозиториям + интерактивный **Preview** и **Dry-Run (CSV)**.

---

### 4.6 Безопасность, RBAC и криптография

1. **Аутентификация (Pluggable `AuthRealm` pipeline):**
   - **Версия 1 (v1 — локальная авторизация):**
     - **Local Realm:** локальная БД пользователей PostgreSQL, хэширование паролей **`Argon2id`**, политика сложности паролей, статусы (`active`/`disabled`).
     - **Personal Access Tokens (PAT):** именованные токены пользователя с опциональным TTL и scope (CI/CD, `npm`, `twine`, `docker login`, `curl`, в v2 `nuget`/`mvn`); хранятся в БД как SHA-256 хэш.
     - **HTTP Basic Auth & Docker/OCI Bearer Token:** нативная поддержка для всех клиентов.
     - **Web UI сессии:** `HttpOnly`, `Secure` (на HTTPS), `SameSite=Lax` cookie с подписанным JWT + таблица отзыва (`revoked_jwts`) + скользящее продление и автовыход по неактивности.
     - **Anonymous Access:** опционально включаемый анонимный доступ с назначением роли (`anonymous`).
   - **Версия 2 (v2):**
     - **OpenLDAP / LDAPv3 Realm:** подключение к OpenLDAP / FreeIPA / Active Directory (Simple/StartTLS/LDAPS, Bind DN, фильтры пользователей и групп, маппинг групп на роли, тестирование соединения/маппинга/логина в UI).
2. **Авторизация (RBAC):**
   - 5 типов привилегий (действия BREAD: `browse`, `read`, `edit`, `add`, `delete`, `*`): `wildcard` (`ar:domain:action`), `application`, `repository-view`, `repository-admin`, `repository-content-selector`.
   - Иерархические роли (с защитой от циклов), встроенные роли `admin` и `anonymous`.
3. **Хранение секретов и веб-защита:**
   - Шифрование секретов (пароли proxy-upstream, SMTP, приватные GPG-ключи APT/RPM, в v2 — S3/LDAP) алгоритмом **`AES-256-GCM`** с версионированием ключей (`key_id`) и онлайн-перешифрованием (`POST /api/v1/security/secrets/re-encrypt`).
   - CSRF (`Sec-Fetch-Site` + `X-CSRF-Token`), настраиваемый CORS, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Strict-Transport-Security`, строгий `CSP`.
   - **Аудит-лог (`audit_logs` + JSON-файл):** фиксация всех административных действий, изменений прав, удалений и неудачных входов.

---

### 4.7 Обслуживание, задачи и эксплуатация

1. **Планировщик задач (`Scheduler`):**
   - Расписания: `Manual`, `Once`, `Interval`, `Cron`.
   - Задачи **v1:** `blobstore.compact`, `blobstore.recalculate`, `blobstore.cleanup-unused`, `repository.cleanup`, `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `oci.gc-unreferenced-blobs`, `logs.cleanup`. *(В v2 добавляются `maven.rebuild-metadata`, `maven.remove-snapshots`, `helm.rebuild-index`.)*
   - История запусков, live-стриминг лога задачи по SSE, кнопка отмены (`Stop`).
2. **Read-Only Mode (Freeze):** перевод в режим «только чтение» для бэкапов с мгновенным баннером в UI по SSE.
3. **Outbound HTTP Client & Custom SSL TrustStore:** таймауты, ретраи, HTTP/HTTPS-прокси, `nonProxyHosts`, импорт SSL-сертификатов (PEM или получение по `host:port`).
4. **Email (SMTP) & Webhooks:** настройка SMTP с тестовым письмом; вебхуки с подписью `X-ArtifactRegistry-Signature-256` (`HMAC-SHA256`), ограниченной очередью и ретраями.
5. **Diagnostics & Observability:** `/metrics` (Prometheus), `/healthz`, `/readyz`, генератор **Support ZIP**, live-просмотр логов (SSE) и смена уровня `slog` на лету.

---

### 4.8 REST API (единый контракт OpenAPI 3.1)

Единый REST API `/api/v1/...` для Web UI, CLI и CI/CD-автоматизации:
- **Auth & Onboarding:** `POST /api/v1/auth/login`, `POST /api/v1/auth/logout`, `GET /api/v1/auth/me`, `POST /api/v1/auth/onboarding/*`.
- **Repositories:** `GET/POST /api/v1/repositories`, `GET/PUT/DELETE /api/v1/repositories/{name}`, `POST /api/v1/repositories/{name}/invalidate-cache`, `POST /api/v1/repositories/{name}/rebuild-index`, `GET /api/v1/repositories/{name}/browse`, `GET /api/v1/repositories/{name}/gpg-key` (публичный GPG-ключ для APT/RPM).
- **Components & Assets:** `GET/POST /api/v1/components`, `GET/DELETE /api/v1/components/{id}`, `GET/DELETE /api/v1/assets/{id}`, `GET /api/v1/search`, `GET /api/v1/search/assets`, `GET /api/v1/search/assets/download`.
- **Blob Stores:** `GET/POST /api/v1/blobstores`, `GET/PUT/DELETE /api/v1/blobstores/{name}`, `GET /api/v1/blobstores/{name}/quota-status`.
- **Policies & Rules:** `/api/v1/cleanup-policies` (+ `/preview`, `/dry-run`), `/api/v1/routing-rules` (+ `/preview`), `/api/v1/content-selectors` (+ `/preview`).
- **Security:** `/api/v1/security/users`, `/api/v1/security/roles`, `/api/v1/security/privileges`, `/api/v1/security/realms`, `/api/v1/security/anonymous`, `/api/v1/security/tokens`, `/api/v1/security/ssl-certificates`, `/api/v1/security/secrets/re-encrypt`, `/api/v1/security/audit`.
- **Operations:** `/api/v1/tasks` (+ `/{id}/run`, `/{id}/stop`, `/{id}/executions`, `/{id}/logs`), `/api/v1/system/status`, `/api/v1/system/read-only`, `/api/v1/system/info`, `/api/v1/system/support-zip`, `/api/v1/system/email`, `/api/v1/system/http`, `/api/v1/system/webhooks`, `/api/v1/system/logging`, `/api/v1/system/logs`, `/api/v1/events/stream` (SSE).
- **Документация:** `/api/openapi.json`, `/api/openapi.yaml`, `/api/schemas`, `/api/docs` (автономный OpenAPI UI).
- **Формат ошибок:** **RFC 7807 (`application/problem+json`)**.

---

### 4.9 Требования к Frontend-интерфейсу (React 19 + TS + Tailwind v4 / shadcn/ui)

Интерфейс ориентирован на инженеров, привыкших к структуре и сценариям Sonatype Nexus Repository, но выполнен на современном стеке **без ExtJS**, на **русском языке (RU)** и в фирменной **сине-бежевой цветовой палитре**.

#### 4.9.1 Визуальный стиль и сине-бежевая палитра
- **Светлая тема (по умолчанию):**
  - Основной фон рабочей области: тёплый светло-бежевый / слоновая кость (`#F7F3EC`).
  - Вторичные поверхности, карточки, таблицы, панели: чистый белый (`#FFFFFF`) и мягкий песочный (`#EFE8DC`) с деликатными границами (`#DDD4C4`).
  - Левая навигационная панель (Sidebar) и фирменные акценты: глубокий благородный синий (`#1B365D`), активные пункты и основные кнопки — насыщенный синий (`#2563EB` / `#1D4ED8`), hover-состояния — мягкий голубой (`#DBEAFE`) и тёплый беж (`#EAE1D2`).
  - Типографика: глубокий графитово-синий основной текст (`#14213D`), приглушённый тёплый серо-коричневый вторичный текст (`#5C564C`).
  - Семантические цвета: успех (`#15803D`), предупреждение (`#B45309`), ошибка (`#B91C1C`).
- **Тёмная тема (переключаемая в шапке):**
  - Глубокий ночной синий фон (`#0E1A2B`), карточки тёмно-синего оттенка (`#15253D`), тёплые бежево-кремовые тексты (`#F2EAE0` / `#C5B9A5`) и спокойные синие акценты (`#60A5FA`).

#### 4.9.2 Компоновка App Shell и UX
- Верхние системные баннеры (Read-Only Freeze, предупреждения Soft Quota, ошибки Health Checks — обновляются по SSE).
- Глобальная шапка: логотип **Artifact Registry**, быстрый поиск (`Ctrl/Cmd + K`), индикатор состояния системы, переключатель светлой/тёмной темы, меню пользователя (`Профиль`, `API-токены`, `Выйти`).
- Сворачиваемое левое меню (`Главная`, `Поиск`, `Обзор`, `Загрузка`, разделитель, `Администрирование`).
- Вторичное боковое меню администрирования (`Репозитории`, `Безопасность`, `Поддержка`, `Система`).
- Чистые URL (History API), защита несохранённых форм (`useBlocker`), автоматическое сокрытие/Read-Only кнопок по правам RBAC, мастер первого входа (Onboarding).

#### 4.9.3 Матрица экранов интерфейса
| Группа | Маршруты | Функционал |
|---|---|---|
| **Вход и старт** | `/login`, `/onboarding` | Авторизация, подсказка пути `admin.password`, мастер первичной настройки (`admin` пароль, анонимный доступ, Base URL). |
| **Обзор и артефакты** | `/welcome`, `/search`, `/browse`, `/browse/:repo/*`, `/upload`, `/upload/:repo` | Дашборд с метриками хранилищ; умный поиск по форматам и контрольным суммам; виртуализированное дерево репозитория + детальная карточка компонента/ассета (хэши, URL, готовые сниппеты `apt`/`dnf`/`pip`/`npm`/`docker`/`curl`, удаление); загрузка артефактов для hosted-форматов. |
| **Админ → Репозитории** | `/admin/repositories`, `/admin/blobstores`, `/admin/cleanup-policies`, `/admin/routing-rules`, `/admin/content-selectors` | Мастер создания репозитория (форматы v1 × `hosted`/`proxy`, настройка GPG-ключей для APT/RPM и опционального порта для Docker/OCI); файловые BlobStore с квотами; Cleanup Policies (+ Preview и CSV Dry-Run); Routing Rules (+ тестер); редактор CSEL (+ Preview). |
| **Админ → Безопасность** | `/admin/security/users`, `/admin/security/roles`, `/admin/security/privileges`, `/admin/security/realms`, `/admin/security/anonymous`, `/admin/security/ssl-certificates`, `/admin/security/audit` | CRUD пользователей, ролей (dual-list), привилегий; порядок Realms (с заделом под OpenLDAP в v2); анонимный доступ; SSL TrustStore (PEM + импорт с `host:port`); журнал аудита. |
| **Админ → Поддержка** | `/admin/support/status`, `/admin/support/logging`, `/admin/support/logs`, `/admin/support/support-zip`, `/admin/support/system-info` | Health Checks, метрики, управление уровнями `slog`, live-просмотрщик логов (SSE), генератор Support ZIP, системная информация. |
| **Админ → Система** | `/admin/system/tasks`, `/admin/system/http`, `/admin/system/email`, `/admin/system/webhooks`, `/admin/system/api`, `/admin/system/read-only` | Планировщик задач (cron, ручной запуск, отмена, live-логи); HTTP-прокси, SMTP, Webhooks; встроенная OpenAPI 3.1 документация; режим Read-Only Freeze. |
| **Профиль** | `/user/profile`, `/user/tokens` | Редактирование профиля, смена пароля, управление Personal Access Tokens (PAT). |

---

## 5. Нефункциональные требования (НФТ)

| Категория | Целевой показатель |
|---|---|
| **Производительность** | ≥ 1 500 RPS на чтение кэшированных мелких артефактов (4 vCPU / 2 ГБ RAM); потоковая передача файлов ≥ 10 ГБ при расходе RAM ≤ 16 МБ на поток. |
| **Холодный старт** | ≤ 2 секунд (включая миграции на существующей БД). |
| **Потребление памяти** | ≤ 150 МБ RAM в простое; ≤ 1 ГБ при 500 одновременных соединениях. |
| **Надёжность** | Атомарность записи `FileBlobStore` (`tmp → rename`), транзакционность PostgreSQL, Graceful Shutdown (дожидается активных загрузок/скачиваний). |
| **Безопасность** | Параметризованный SQL (`pgx/v5`), защита от ReDoS (Go `regexp` O(n)), Anti-SSRF в `DialContext`, Argon2id, AES-256-GCM, CSRF/CSP/HSTS, встроенный TLS. |
| **Поставка (Prod)** | Единый статический бинарник Linux (`amd64`/`arm64`) со встроенным SPA (`//go:embed`) + `systemd` unit + `config.yaml` (без обязательного Docker). |
| **Окружение разработки (Dev)** | Kali Linux 2026.02 + JetBrains GoLand + `deploy/dev/docker-compose.yml` (PostgreSQL 16 + MinIO) + `Makefile`. |

---

## 6. План поэтапной реализации (Roadmap) и тестирование

Подробный живой план реализации со статусами стадий ведётся в файле `/home/nmv/Project/artifact-registry/docs/ROADMAP.md`.

- **Фаза 1 — Фундамент и инфраструктура (v1):**
  - Аудит и рефакторинг существующего каркаса в `/home/nmv/Project/artifact-registry` под текущее ТЗ (Go 1.27+, конфиг, `slog`, `LifecycleManager`, `chi`, OpenAPI 3.1 `huma/v2`, `deploy/dev/docker-compose.yml` PostgreSQL 16 + MinIO, миграции `goose` + `pgx/v5`).
  - `FileBlobStore` (атомарная запись, chunked upload для OCI, soft-delete, compaction, квоты, метрики).
  - Локальная безопасность (Users, Roles, Privileges, PAT, Basic Auth, JWT cookie, CSRF, Secrets `AES-256-GCM`, Onboarding).
  - Frontend SPA каркас (React 19 + TS + Vite + Tailwind v4 / shadcn/ui, сине-бежевая палитра, русский язык, App Shell, Login, Onboarding, `//go:embed`).
- **Фаза 2 — Ядро репозиториев (`hosted`/`proxy`) и базовые форматы (`raw`, `apt`, `rpm`) (v1):**
  - Движок `Hosted` / `Proxy` (`singleflight`, TTL, `304`, Negative Cache, Auto-Block, Anti-SSRF, Routing Rules).
  - Форматы **`raw`**, **`apt`** (парсер `.deb`, `Packages`/`Release`/`InRelease` + GPG), **`rpm`** (парсер `.rpm`, `repodata` + GPG) + `BrowseNode` + PostgreSQL Search (`tsvector`/`pg_trgm`).
  - UI: Repositories, BlobStores, Browse Tree, Search, Upload, Users/Roles/Privileges/Anonymous.
- **Фаза 3 — Приоритетные форматы (`pypi`, `npm`, `docker / oci`) (v1):**
  - Формат **`pypi`** (PEP 503/691 + `twine` upload + `.whl`/`.tar.gz` парсер).
  - Формат **`npm`** (`@scope/pkg`, packument, tarballs, dist-tags, `npm login`/`publish`).
  - Единый движок **`docker / oci`** (OCI Distribution v1.1 + Docker Registry v2, Path-routing + опциональные порты, chunked uploads, Bearer Auth `/v2/token`, OCI artifacts/Helm OCI/referrers, proxy Docker Hub/GHCR).
  - Расширение UI-форм создания, загрузки, поиска и сниппетов для всех 6 форматов v1.
- **Фаза 4 — Политики, Планировщик и Эксплуатация (v1 — релиз v1.0):**
  - Content Selectors (CSEL → PG SQL + Preview), Routing Rules (+ Preview), Cleanup Policies (+ Preview и CSV Dry-Run).
  - Планировщик задач (`robfig/cron` + PG advisory locks + SSE live-логи), Read-Only Freeze, Custom SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks (HMAC-SHA256), Audit Log, Support ZIP, Log Viewer, встроенный OpenAPI UI.
- **Фаза 5 — Версия 2 (v2 — расширение):**
  - **OpenLDAP / LDAPv3 Realm** (авторизация и маппинг групп).
  - **`S3BlobStore`** (AWS S3 / MinIO / Ceph / Yandex OS) + кластерный HA-режим (PostgreSQL `LISTEN/NOTIFY`).
  - Дополнительные форматы (в произвольном порядке): **`maven2`**, **`helm`** *(классический `index.yaml`)*, **`nuget`**.

### Стратегия тестирования
- **Unit-тесты (Go, `-race`):** покрытие ядра (CSEL-парсер, парсеры `.deb`/`.rpm`/`.whl`/tarball/OCI, RBAC, Proxy TTL/Anti-SSRF, `FileBlobStore`) ≥ 80%.
- **Integration-тесты:** прогон против PostgreSQL 16 из `docker-compose` / `testcontainers-go`.
- **Протокольные E2E-тесты (v1):** реальные клиенты `curl`, `apt-get`, `dnf/yum`, `pip/twine`, `npm`, `docker/podman` против `hosted` и `proxy` репозиториев.
- **Frontend-тесты:** Vitest + React Testing Library + Playwright E2E для критических пользовательских сценариев.

---

## 7. Итоги согласования (зафиксированные решения)

| Параметр | Утверждённое решение |
|---|---|
| **Название / Go-модуль / Лицензия** | **Artifact Registry** / локальный модуль `artifact-registry` (Go **1.27+**) / **MIT** |
| **Типы репозиториев** | Только **`hosted`** и **`proxy`** (групповые репозитории `group` исключены) |
| **Приоритет форматов v1** | **`raw`**, **`apt`**, **`rpm`**, **`pypi`**, **`npm`**, единый **`docker / oci`** |
| **Форматы v2** | **`maven2`**, **`helm`** *(classic `index.yaml`)*, **`nuget`** *(очерёдность не критична; Helm OCI работает уже в v1)* |
| **Маршрутизация Docker / OCI** | **Вариант 1:** Path-routing (`<host>/<repo-name>/<image>:<tag>`) по умолчанию + опциональный выделенный порт на репозиторий |
| **База данных** | Только **PostgreSQL 16+** (в dev — через `deploy/dev/docker-compose.yml`) |
| **Хранение артефактов** | **v1:** `FileBlobStore` (локальная ФС) за интерфейсом `BlobStore`; **v2:** `S3BlobStore` (MinIO в dev `docker-compose.yml` закладывается сразу) |
| **Аутентификация** | **v1:** Local DB (`Argon2id`) + PAT + Basic Auth + JWT + Anonymous; **v2:** OpenLDAP / LDAPv3 |
| **Frontend** | **React 19 + TypeScript + Vite 6 + Tailwind CSS v4 + shadcn/ui**, встроенный в бинарник (`//go:embed`), **русский язык (RU)**, **сине-бежевая палитра** |
| **Поставка и среда разработки** | Prod: единый статический бинарник + `systemd` (без обязательного Docker); Dev: Kali Linux 2026.02, JetBrains GoLand, каталог `/home/nmv/Project/artifact-registry` |
