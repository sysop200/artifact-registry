# Artifact Registry

**Artifact Registry** — универсальный корпоративный менеджер артефактов и пакетных репозиториев, написанный на **Go** со встроенным веб-интерфейсом на **React 19**.

Поставляется в виде **единого статического бинарного файла** (`CGO_ENABLED=0`, ~21 МБ) без внешних runtime-зависимостей и использует **PostgreSQL 16+** в качестве единого хранилища метаданных, поисковых индексов и настроек безопасности.

> **Текущая версия:** `v1.1.10-1` (11 форматов: `raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`, `maven2`, `helm` classic, `nuget` v3, `go`, `cargo`; Фазы 0–4.5 + Этап 5.4 + аудит `1.1.8-1`–`1.1.8-6`)  
> **Лицензия:** [Eclipse Public License 2.0 (EPL-2.0)](LICENSE)  
> **Документация:** [История изменений](CHANGELOG.md) · [Техническое задание](docs/TECHNICAL_SPEC_GO.md) · [Дорожная карта](docs/ROADMAP.md) · [Установка (общая)](docs/INSTALLATION.md) · [Установка (RHEL + удалённая БД)](docs/standalone_install/README.md) · [План тестирования](docs/PREPROD_TESTING_PLAN.md) · [Лабораторный стенд](docs/setup_laboratory_stend.md)

---

## Содержание

1. [Описание программного продукта](#1-описание-программного-продукта)
2. [Скриншоты интерфейса](#2-скриншоты-интерфейса)
3. [Архитектура системы](#3-архитектура-системы)
4. [Автоматизированная установка (Linux / systemd)](#4-автоматизированная-установка-linux--systemd)
5. [Ручная установка и запуск для разработчиков (локальный ПК)](#5-ручная-установка-и-запуск-для-разработчиков-локальный-пк)
6. [Локальная проверка возможностей после запуска](#6-локальная-проверка-возможностей-после-запуска)
7. [CLI-команды, конфигурация и тестирование](#7-cli-команды-конфигурация-и-тестирование)
8. [Дорожная карта (v2.0)](#8-дорожная-карта-v20)

---

## 1. Описание программного продукта

**Artifact Registry** предназначен для централизованного хранения, публикации, кэширования и контроля распространения программных пакетов, контейнерных образов и бинарных артефактов в контурах разработки, CI/CD и промышленной эксплуатации.

### Ключевые особенности

- **Единый бинарник со встроенным UI:** фронтенд (React 19 + TypeScript + Vite 6 + Tailwind v4) компилируется и встраивается прямо в Go-исполняемый файл через `//go:embed`. Для запуска на сервере требуется только сам бинарник и доступ к PostgreSQL 16+.
- **Поддерживаемые типы репозиториев:**
  - `hosted` — собственные приватные/корпоративные репозитории для публикации артефактов;
  - `proxy` — кэширующие прокси-репозитории к внешним upstream-источникам (PyPI, npmjs, Docker Hub, GHCR, Debian/Ubuntu/Astra/RHEL/RED OS-зеркала и др.) с защитой от «громового стада» (`singleflight`), ETag/304 ревалидацией, отрицательным кэшем (`otter`), автоблокировкой недоступного upstream, отдачей stale-кэша и **staggered Happy Eyeballs** (`250 мс`) при недоступности части CDN IP;
  - `mirroring` *(для `rpm` и `apt`)* — полноценные локальные зеркала удалённых ОС-репозиториев (только чтение для клиентов, наполнение по кнопке или по расписанию Cron): поддержка двух режимов подписи (**`re_sign`** с фильтрами и переподписью локальным GPG-ключом и **`upstream_verbatim`** 1-в-1 с оригинальными подписями вендора), переключатель очистки устаревших пакетов (**`prune`**), предварительная оценка объёма (**Dry-Run**), пул воркеров (`1..16`), ограничение скорости (МБ/с), проверка `SHA-256` и квот диска, live-прогресс по SSE.
- **Поддерживаемые форматы артефактов (`v1.1.10-1`, 11 форматов):**

| Формат | Возможности (`hosted`, `proxy`, `mirroring`) |
|---|---|
| **`raw`** | `hosted` / `proxy`: произвольные файлы и иерархические каталоги, `PUT`/`GET`/`HEAD`/`DELETE`, HTTP `Range` (`206`), `ETag`/`304`, `?describe=json`. |
| **`apt`** | `hosted` / `proxy` / **`mirroring`**: пакеты `.deb`, автоматическая генерация индексов `Packages` (`.gz`/`.xz`), `Release`, криптографическая подпись **GPG** (`InRelease`, `Release.gpg`), проксирование (включая объединённый прокси с `subpaths` и автообнаружением из `InRelease`/`Release`) и полное локальное зеркалирование Debian/Ubuntu/Astra/Kali. |
| **`rpm`** | `hosted` / `proxy` / **`mirroring`**: пакеты `.rpm`, генерация `repodata` (`repomd.xml`, `primary.xml.gz`, `filelists.xml.gz`, `other.xml.gz`), подпись **GPG** (`repomd.xml.asc`), проксирование (включая `subpaths` и автообнаружение `*/repodata/repomd.xml`) и полное локальное зеркалирование RHEL/Rocky/AlmaLinux/RED OS. |
| **`pypi`** | `hosted` / `proxy`: совместимость с **PEP 503** (Simple HTML), **PEP 691** (Simple JSON) и **PEP 658** (`.whl.metadata`), публикация через `twine upload`, разбор метаданных `.whl` и `.tar.gz`, проксирование PyPI с перезаписью ссылок на локальный реестр. |
| **`npm`** | `hosted` / `proxy`: обычные и `@scope/package` пакеты, packument JSON, `dist-tags`, `npm login` / `npm publish` / `npm unpublish`, поиск, кэширующее проксирование `registry.npmjs.org`. |
| **`docker` / `oci`** | `hosted` / `proxy`: единый реестр **Docker Registry v2 + OCI Distribution v1.1**: path-routing на основном порту и динамические выделенные порты (`OCIListenerManager`), встроенный Bearer JWT-эндпоинт `/v2/token`, chunked uploads, cross-repo mount, OCI Artifacts / **Helm OCI** / `referrers`, проксирование Docker Hub / GHCR / Quay. |
| **`maven2`** | `hosted` / `proxy`: координаты GAV и timestamped `SNAPSHOT`, политики версий (`RELEASE` / `SNAPSHOT` / `MIXED`) и структуры (`STRICT` / `PERMISSIVE`), разбор `pom.xml` с наследованием `<parent>`, генерация `maven-metadata.xml`, `archetype-catalog.xml` и контрольных сумм `.md5`/`.sha1`/`.sha256`/`.sha512`, задачи `maven.rebuild-metadata` и `maven.remove-snapshots`. |
| **`helm`** *(classic)* | `hosted` / `proxy`: классический `index.yaml` + архивы `.tgz`, парсер корневого `Chart.yaml`, `SHA-256` `digest`, `PUT`, ChartMuseum-совместимый `POST /api/charts`, `GET /api/charts`, `DELETE /api/charts/{name}/{version}`, перезапись upstream URL при проксировании, задача `helm.rebuild-index`. *(Helm OCI работает в формате `oci`.)* |
| **`nuget`** *(v3)* | `hosted` / `proxy`: NuGet Server API v3 (`/v3/index.json`, `PackageBaseAddress/3.0.0`, `RegistrationsBaseUrl`, `SearchQueryService`, `PackagePublish/2.0.0`), парсер `.nuspec` внутри `.nupkg`, аутентификация **`X-NuGet-ApiKey`** (PAT), проксирование `api.nuget.org`. |
| **`go`** | `hosted` / `proxy`: протокол **`GOPROXY`** (`@v/list`, `@v/<ver>.info/.mod/.zip`, `@latest`), case-encoding (`!a` ↔ `A`), валидация `go.mod` и ZIP-архива `<module>@<ver>/...`, задача `go.rebuild-index`. |
| **`cargo`** | `hosted` / `proxy`: **Sparse HTTP Registry (RFC 2789)** (`config.json` с `auth-required` и перезаписью `dl`, JSONL-индекс, `.crate` download, бинарная публикация `PUT /api/v1/crates/new`, `yank`/`unyank`, поиск), прямой токен `Authorization: ar_pat_...`, задача `cargo.rebuild-index`. |

- **Безопасность и разграничение доступа:**
  - Пароли хэшируются алгоритмом **Argon2id**;
  - Все конфиденциальные данные в БД (GPG-ключи, пароли upstream-прокси/зеркал, SMTP-пароли и др.) шифруются **AES-256-GCM** (`SecretBox`, мастер-ключ `master.key`);
  - Ролевая модель **RBAC** с гранулярными правами `ar:<domain>:<format>:<repo>:<action>`, описанием назначения каждой привилегии/роли и **Content Selectors (CSEL)**;
  - Строгий **анонимный доступ**: по умолчанию выключен; при включении открывает **только просмотр и скачивание из явно отмеченных репозиториев** (`FilterAnonymousReadOnlyPermissions`), без какого-либо доступа к созданию/редактированию/администрированию;
  - Аутентификация через JWT-сессии (HttpOnly Cookie + таблица отозванных токенов `revoked_jwts`), CSRF-защита, персональные **User Tokens / PAT** для CI/CD, обязательная смена начального пароля `admin` (Onboarding);
  - **Anti-SSRF** на уровне `DialContext` (адрес облачных метаданных `169.254.169.254` заблокирован всегда; приватные подсети открываются через статический `config.yaml` или динамический whitelist CIDR в Web UI без рестарта);
  - Полный журнал аудита действий (`audit_logs`) с автоматической фиксацией **IP-адреса клиента**.
- **Политики управления контентом и автоматизация:**
  - **Content Selectors (CSEL):** язык фильтрации (`format`, `path`, `coordinate.*`, операторы `==`, `!=`, `=^`, `=~`, `&&`, `||`) с безопасной компиляцией в параметризованный SQL и предпросмотром;
  - **Routing Rules:** правила `ALLOW` / `BLOCK` на базе RE2-выражений для фильтрации запросов к proxy-репозиториям (`403 Forbidden`);
  - **Cleanup Policies:** автоматическая очистка по возрасту публикации, давности скачивания, regex пути и удержанию последних `N` версий (`retain_last_n`), с предпросмотром и CSV Dry-Run;
  - **Cron-планировщик задач:** `robfig/cron/v3` + распределённая блокировка `pg_try_advisory_lock`, расписания `manual`/`once`/`interval`/`cron`, отмена выполняемых задач, live-логи по SSE и **16 встроенных задач обслуживания** (`blobstore.compact`, `blobstore.recalculate`, `blobstore.cleanup-unused`, `repository.cleanup`, `repository.mirror-sync`, `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `oci.gc-unreferenced-blobs`, `maven.rebuild-metadata`, `maven.remove-snapshots`, `helm.rebuild-index`, `go.rebuild-index`, `cargo.rebuild-index`, `logs.cleanup`).
- **Корпоративные интеграции и наблюдаемость:**
  - **Custom SSL TrustStore** (загрузка PEM и импорт сертификатов с `host:port`, горячее обновление `RootCAs`);
  - **Outbound HTTP/HTTPS Proxy** с `nonProxyHosts` и горячим применением без рестарта;
  - **SMTP-уведомления** (`none`/`starttls`/`tls`) и **Webhooks** (асинхронная очередь с ретраями и подписью `X-ArtifactRegistry-Signature-256` HMAC-SHA256);
  - **REST API OpenAPI 3.1** (автономный `/api/docs`, `/api/openapi.json` / `/api/openapi.yaml`, `/api/schemas`, ошибки RFC 7807), **Prometheus** (`/metrics`), пробы `/healthz` и `/readyz`, события реального времени **SSE** (`/api/v1/events/stream`);
  - **Log Viewer** со сквозным структурированным логированием HTTP-запросов/ошибок (`5xx`→`ERROR`, `4xx`→`WARN`), динамическим переключением уровня `slog` на лету и генератором санитизированного **Support ZIP** (с автоматическим маскированием секретов `***REDACTED***`);
  - **Веб-интерфейс (SPA):** локализация на русском языке, светлая сине-бежевая и тёмная темы, навигация по всем 11 форматам (`RAW`, `APT`, `RPM`, `PyPI`, `npm`, `OCI`, `Maven 2`, `Helm`, `NuGet`, `Go`, `Cargo`) в подменю «Обзор», древовидный просмотр (`BrowseNode`) с **мгновенной генерацией и автоопределением конфигурации подключения репозитория в ОС** (включая подсказки аутентификации), полнотекстовый поиск (`PostgreSQL FTS + pg_trgm`) с фильтрацией по RBAC на уровне SQL, загрузка артефактов, редактирование репозиториев и полное администрирование.

---

## 2. Скриншоты интерфейса

### Главная страница и работа с репозиториями

**Главная страница (сводка по репозиториям, BlobStore и активным форматам):**

![Главная страница Artifact Registry](docs/images/basic.png)

**Обзор репозиториев — автоматическая генерация конфигурации подключения в ОС (YUM/DNF, APT, pip, npm, Docker/OCI):**

![Обзор репозитория и сниппеты подключения в ОС](docs/images/browse_repo.png)

**Обзор дерева файлов — метаданные, контрольные суммы (SHA-256/SHA-1/MD5/SHA-512) и команды скачивания:**

![Карточка файла в дереве Browse](docs/images/browse_file.png)

**Администрирование репозиториев (`hosted` / `proxy`, редактирование, пересборка индексов, GPG):**

![Управление репозиториями](docs/images/admin_pages.png)

<details>
<summary><strong>Безопасность, RBAC, анонимный доступ и журнал аудита (4 скриншота)</strong></summary>

<br>

**Роли RBAC (выбор привилегий и наследуемых ролей с описанием назначения):**

![Роли RBAC](docs/images/RBAC-page.png)

**Привилегии RBAC (маски прав и назначение):**

![Привилегии RBAC](docs/images/Privelege-page.png)

**Анонимный доступ (явная выдача прав просмотра только на выбранные репозитории):**

![Настройка анонимного доступа](docs/images/anonymous_page.png)

**Журнал аудита (Audit Log с датой/временем, пользователем, IP, действием, объектом и статусом):**

![Журнал аудита](docs/images/audit_journal.png)

</details>

<details>
<summary><strong>Планировщик задач, корпоративные интеграции и диагностика (5 скриншотов)</strong></summary>

<br>

**Планировщик задач (Cron Scheduler и встроенные задачи обслуживания):**

![Планировщик задач Cron](docs/images/cron_page.png)

**Custom SSL TrustStore (доверенные сертификаты для upstream-серверов):**

![SSL TrustStore](docs/images/trustssl_page.png)

**Исходящий корпоративный HTTP/HTTPS Proxy:**

![Настройка HTTP Proxy](docs/images/proxy_page.png)

**Настройка почтовых уведомлений (SMTP):**

![Настройка SMTP](docs/images/postoffice_page.png)

**Системные логи в реальном времени, динамический уровень `slog` и Support ZIP:**

![Системные логи и Support ZIP](docs/images/diagnostic_log.png)

</details>

---

## 3. Архитектура системы

### 3.1. Высокоуровневая схема компонентов

```mermaid
flowchart TB
    subgraph Clients["Клиенты и пакетные менеджеры"]
        UI["Браузер (Web UI)"]
        CLI["curl / apt / dnf / pip / twine / npm / docker / helm"]
        OPS["CI/CD, Prometheus, Webhooks"]
    end

    subgraph Binary["Единый статический бинарник artifact-registry (Go)"]
        subgraph Edge["Сетевой и HTTP-слой (chi/v5 + huma/v2)"]
            MW["Middleware: RequestID, RealIP, CORS, Metrics, Auth (JWT/Basic/PAT), CSRF"]
            REST["REST API OpenAPI 3.1 (/api/v1/*, /api/docs)"]
            SSE["SSE Stream (/api/v1/events/stream)"]
            SPA["Встроенный React 19 SPA (//go:embed web/dist)"]
            BRIDGE["HTTPBridge (/repository/{name}/*)"]
            OCIL["OCIListenerManager (/v2/*, path-routing + выделенные порты)"]
        end

        subgraph Domain["Доменное ядро"]
            REPO["Repository Manager & ContentService"]
            FORMATS["Format Plugins: raw · apt · rpm · pypi · npm · oci"]
            PROXY["ProxyEngine (singleflight · TTL/ETag · otter Negative Cache · Auto-Block)"]
            RULES["Routing Rules (RE2) · Content Selectors (CSEL->SQL) · Cleanup Policies"]
            SEARCH["Search Service (PG TSVECTOR + pg_trgm + RBAC) & BrowseNode"]
            SEC["Security Service (RBAC · Argon2id · SecretBox AES-256-GCM · Audit)"]
            SCHED["Cron Scheduler (robfig/cron + pg_try_advisory_lock + 11 задач)"]
            MIRROR["Mirror Engine (RPM/APT · Dry-Run · Worker Pool · Rate Limit · SHA-256 · Prune)"]
            SUPP["Integrations: SSL TrustStore · Outbound HTTP Client (Anti-SSRF) · SMTP · Webhooks · LogHub · Support ZIP"]
        end

        subgraph StorageLayer["Слой хранения"]
            DBMOD["Database Pool (pgx/v5) + Embedded Migrations (goose/v3)"]
            BLOB["BlobStore Manager -> FileBlobStore (атомарная запись, chunked uploads, soft-delete, compact)"]
        end
    end

    subgraph External["Внешняя инфраструктура"]
        PG[("PostgreSQL 16+\nМетаданные, FTS, RBAC, задачи, аудит")]
        FS[("Дисковое хранилище\nFileBlobStore + master.key")]
        UP["Upstream-репозитории\n(PyPI, npmjs, Docker Hub, APT/RPM зеркала)"]
    end

    UI --> MW
    CLI --> MW
    CLI --> OCIL
    OPS --> MW

    MW --> REST & SSE & SPA & BRIDGE
    BRIDGE --> RULES --> REPO
    OCIL --> REPO
    REPO --> FORMATS
    REPO --> PROXY
    PROXY & MIRROR --> SUPP --> UP
    REST --> REPO & MIRROR & SEARCH & SEC & SCHED & SUPP
    REPO & MIRROR & SEARCH & SEC & SCHED --> DBMOD --> PG
    REPO & MIRROR & SCHED --> BLOB --> FS
```

### 3.2. Технологический стек

| Слой | Технологии и библиотеки |
|---|---|
| **Backend** | Go `1.27+` (`go.mod`: `1.27.5`, сборка `CGO_ENABLED=0`), `chi/v5`, `huma/v2` (OpenAPI 3.1, RFC 7807), `koanf/v2` (YAML + ENV) |
| **База данных** | PostgreSQL `16+`, драйвер `pgx/v5`, встроенные SQL-миграции `goose/v3` (`00001_core_storage` … `00006_ssl_cert_metadata`) |
| **Криптография и кэш** | `golang.org/x/crypto` (`Argon2id`), стандартный `crypto/aes` (`AES-256-GCM`), `golang-jwt/jwt/v5`, `gopenpgp/v3` (GPG), `maypok86/otter` (Negative Cache), `golang.org/x/sync/singleflight` |
| **Планировщик и метрики** | `robfig/cron/v3`, `prometheus/client_golang`, структурированное логирование `log/slog` |
| **Frontend SPA** | React `19`, TypeScript `5.7`, Vite `6`, Tailwind CSS `v4`, React Router `v7`, TanStack React Query, `i18next`, `lucide-react` |

### 3.3. Жизненный цикл приложения (9 фаз)

Управление запуском и корректной остановкой (graceful shutdown) реализовано в [`internal/app/lifecycle.go`](internal/app/lifecycle.go) через `LifecycleManager`. Компоненты стартуют строго последовательно, а при получении `SIGINT`/`SIGTERM` останавливаются в обратном порядке:

1. **`PhaseConfig`** — загрузка и валидация конфигурации (`Defaults → YAML → AR_* ENV`), инициализация `slog` и `LogHub`.
2. **`PhaseDatabase`** — подключение к PostgreSQL (`pgxpool`) и автоматическое применение встроенных миграций `goose`.
3. **`PhaseCrypto`** — загрузка или генерация 32-байтного ключа `master.key` (`0600`) и инициализация `SecretBox` (AES-256-GCM).
4. **`PhaseBlobStores`** — инициализация `BlobStore Manager` и `FileBlobStore` (проверка/создание `default`, восстановление метрик).
5. **`PhaseEventBus`** — запуск шины событий (`EventBus`) для внутренних подписчиков, SSE и вебхуков.
6. **`PhaseSecurity`** — инициализация `Security Service` (RBAC, локальные пользователи, создание `admin` + `admin.password` при первом запуске, SSL TrustStore).
7. **`PhaseRepositories`** — регистрация формат-плагинов (`raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`), загрузка репозиториев, `ProxyEngine`, Routing Rules, Search Service, запуск выделенных OCI-портов (`OCIListenerManager`).
8. **`PhaseScheduler`** — запуск движка `MirrorService` (восстановление прерванных синхронизаций) и Cron-планировщика с регистрацией 11 встроенных задач обслуживания.
9. **`PhaseHTTP`** — запуск основного HTTP/HTTPS-сервера (`chi` + `huma/v2` + встроенный SPA), перевод `/readyz` в состояние `ready`.

### 3.4. Внутреннее устройство ключевых подсистем

- **Движок репозиториев и плагинов (`internal/repository`, `internal/formats`):** каждый формат реализует интерфейс `format.Plugin`. Единый `HTTPBridge` обслуживает `/repository/{name}/*`, проверяет RBAC, read-only защиту для `mirroring` и Routing Rules, поддерживает потоковую отдачу с `Range 206` и `ETag 304`.
- **ProxyEngine (`internal/repository/proxy.go`, `internal/httpclient`):** дедуплицирует конкурентные запросы к одному и тому же внешнему артефакту через `singleflight`, кэширует 404-ответы в памяти (`otter`), автоматически блокирует упавший upstream с фоновой проверкой восстановления и отдачей устаревшего кэша, а все исходящие соединения проходят через Anti-SSRF `DialContext`, корпоративный HTTP Proxy и Custom SSL TrustStore.
- **Mirror Engine (`internal/mirror`, `internal/formats/{rpm,apt}/mirror.go`):** потоково парсит `repomd.xml`/`primary.xml.{gz,zst,xz,bz2}` (RPM) и `InRelease`/`Release`/`Packages.{xz,gz,bz2}` (APT), выполняет инкрементальный diff по `(path, sha256)`, проверяет квоту и свободное место на `BlobStore`, загружает пакеты пулом воркеров с ограничением скорости и проверкой `SHA-256`, поддерживает режимы `upstream_verbatim` (1-в-1 с подписями вендора) и `re_sign` (фильтры + локальная переподпись GPG), а также опциональный `prune` и оценку объёма **Dry-Run**.
- **Хранилище блобов (`internal/blobstore/file`):** контент хранится адресно на диске с атомарной записью (`temp -> rename`, опциональный `fsync`), поддержкой чанкованных загрузок (для Docker/OCI и крупных файлов), мягким удалением (`soft-delete`) и фоновым освобождением места (`compaction`) с контролем дисковых квот.
- **Поиск и навигация (`internal/search`, `internal/repository/browse.go`):** дерево `BrowseNode` поддерживается синхронно при загрузке/удалении артефактов; поиск использует PostgreSQL `TSVECTOR` + триграммы `pg_trgm` с фильтрацией по правам RBAC прямо внутри SQL-запроса.

### 3.5. Структура репозитория

```text
artifact-registry/
├── cmd/artifact-registry/         # Точка входа CLI (serve, migrate, reset-password, version)
├── configs/
│   └── config.example.yaml        # Пример конфигурации сервера
├── deploy/
│   ├── dev/docker-compose.yml     # PostgreSQL 16 + MinIO для локальной разработки
│   ├── packaging/                 # Сборка пакетов .deb/.rpm, config.yaml.example, setup-instance.sh
│   └── systemd/                   # Юнит-файл systemd (artifact-registry.service)
├── docs/
│   ├── adr/                       # Архитектурные решения (ADR-001: Dependency Firewall)
│   ├── audit/                     # Отчёт аудита кода, план рефакторинга и трекер этапов
│   ├── images/                    # Скриншоты веб-интерфейса
│   ├── TECHNICAL_SPEC_GO.md       # Полное техническое задание (редакция v2.0)
│   ├── ROADMAP.md                 # Дорожная карта разработки
│   ├── INSTALLATION.md            # Подробное руководство по установке, Nginx TLS и бэкапам
│   ├── standalone_install/        # Конфиги и инструкция для RHEL/РЕД ОС + удалённый PostgreSQL
│   ├── setup_laboratory_stend.md  # Документация лабораторного стенда и результатов приёмки
│   ├── PREPROD_TESTING_PLAN.md    # Приёмочный план тестирования всех 6 форматов
│   ├── SESSION_HANDOFF.md         # Срез состояния разработки
│   └── install-artifact-registry.sh # Скрипт автоматической установки, обновления и очистки
├── manuals/                       # Шаблон автономной HTML-инструкции администратора (к доработке в v2.0)
├── CHANGELOG.md                   # История изменений по версиям
├── internal/
│   ├── api/                       # HTTP-сервер, middleware, OpenAPI 3.1 (huma/v2), SSE
│   ├── app/                       # Сборка зависимостей и 9-фазный LifecycleManager
│   ├── blobstore/                 # Интерфейс BlobStore, Manager и FileBlobStore
│   ├── cleanup/                   # Политики очистки, предпросмотр, CSV Dry-Run
│   ├── config/                    # Загрузка конфигурации (koanf/v2: YAML + AR_* ENV)
│   ├── database/                  # Подключение pgx/v5 и встроенные SQL-миграции goose
│   ├── email/                     # SMTP-сервис
│   ├── events/                    # Шина событий и SSE
│   ├── formats/                   # Плагины форматов: raw, apt (+mirror), rpm (+mirror), pypi, npm, oci
│   ├── gpg/                       # Работа с OpenPGP-ключами и подписями (gopenpgp/v3)
│   ├── httpclient/                # Outbound HTTP-клиент (Anti-SSRF, TrustStore, Proxy)
│   ├── mime/                      # Определение MIME-типов
│   ├── mirror/                    # Движок Mirroring (Dry-Run, worker pool, rate limit, SHA-256, SSE)
│   ├── repository/                # Движок репозиториев, ProxyEngine, BrowseNode, Routing Rules
│   ├── scheduler/                 # Cron-планировщик (PG advisory locks) и 11 встроенных задач
│   ├── search/                    # Полнотекстовый поиск PostgreSQL + RBAC
│   ├── security/                  # Argon2id, SecretBox AES-256-GCM, RBAC, JWT, PAT, Audit
│   ├── selector/                  # CSEL-парсер и компилятор в параметризованный SQL
│   ├── ssl/                       # Custom SSL TrustStore
│   ├── support/                   # LogHub (динамический slog) и генератор Support ZIP
│   └── webhook/                   # Асинхронные вебхуки с подписью HMAC-SHA256
├── web/                           # React 19 + TypeScript + Vite 6 + Tailwind v4 SPA (embed.go)
├── Makefile                       # Автоматизация сборки, тестов и локального запуска
└── LICENSE                        # Лицензия Eclipse Public License 2.0 (EN + RU)
```

---

## 4. Автоматизированная установка (Linux / systemd)

Для быстрого развёртывания, обновления и полной очистки (переустановки с нуля) на Linux-серверах (Debian 12+, Ubuntu 22.04+, RHEL/Rocky 9+) с `systemd` в каталоге `./docs` предусмотрен готовый скрипт [`docs/install-artifact-registry.sh`](docs/install-artifact-registry.sh).

### Поддерживаемые команды скрипта

| Команда | Назначение |
|---|---|
| `install` | Полная установка: системный пользователь `artifact-registry`, каталоги, конфиг, (опционально) БД PostgreSQL, миграции, systemd-сервис и проверка `/healthz` + `/readyz`. |
| `upgrade` | Обновление бинарника с резервной копией предыдущей версии, применением миграций и перезапуском сервиса. |
| `clean` | Полная очистка установки (остановка и удаление systemd-юнита, бинарника, конфигов, данных, логов и пользователя; с флагом `--drop-db` также удаляются локальная БД и роль PostgreSQL). |
| `reinstall` | Полная очистка (`clean`) с последующей чистой установкой (`install`). |
| `status` | Проверка состояния systemd-сервиса, установленной версии и проб `/healthz`, `/readyz`. |

### Типовые сценарии запуска

```bash
# Показать полную справку по всем флагам скрипта
./docs/install-artifact-registry.sh --help

# 1. Чистая установка на сервере с локальным PostgreSQL 16+ и автосозданием роли/БД
#    (скрипт сам найдёт ./bin/artifact-registry или можно добавить --build для сборки из исходников)
sudo ./docs/install-artifact-registry.sh install \
  --build \
  --setup-pg \
  --base-url https://registry.example.com

# 2. Установка с внешней БД PostgreSQL
sudo ./docs/install-artifact-registry.sh install \
  --build \
  --db-dsn "postgres://registry:STRONG_PASSWORD@pg.internal:5432/artifact_registry?sslmode=require" \
  --base-url https://registry.example.com

# 3. Проверка статуса установленного сервиса
./docs/install-artifact-registry.sh status

# 4. Обновление бинарника существующей инсталляции
sudo ./docs/install-artifact-registry.sh upgrade --build

# 5. Полная очистка системы (включая удаление БД и роли PostgreSQL)
sudo ./docs/install-artifact-registry.sh clean --drop-db

# 6. Полная переустановка «с нуля» без интерактивных вопросов
sudo ./docs/install-artifact-registry.sh reinstall --drop-db --setup-pg --yes
```

### Основные опции скрипта

- `--build` — выполнить `make build` (сборка SPA + Go-бинарника) перед установкой;
- `--binary <PATH>` — указать путь к заранее собранному бинарнику;
- `--setup-pg` — автоматически создать роль и БД в локальном PostgreSQL (если `--db-pass` не задан, пароль генерируется автоматически);
- `--db-dsn <DSN>` — готовая строка подключения к PostgreSQL (имеет приоритет над `--db-host/--db-port/--db-name/--db-user/--db-pass/--db-sslmode`);
- `--host <ADDR>` / `--port <PORT>` — адрес и порт HTTP-сервера (по умолчанию `0.0.0.0:8081`);
- `--base-url <URL>` — внешний URL (например `https://registry.example.com`);
- `--cookie-secure <auto|true|false>` — режим Secure-cookie (`auto` включает `true` для `https://`);
- `--fsync <true|false>` — гарантированная синхронизация записи блобов на диск (по умолчанию `true`);
- `--force-config` — перезаписать `/etc/artifact-registry/config.yaml` (с сохранением резервной копии).

### Размещение файлов после установки

| Путь | Описание |
|---|---|
| `/usr/local/bin/artifact-registry` | Установленный статический бинарник |
| `/etc/artifact-registry/config.yaml` | Конфигурация сервиса (права `0640`, `root:artifact-registry`) |
| `/var/lib/artifact-registry/` | Каталог данных (`blobs/default`, `master.key`, одноразовый `admin.password`) |
| `/var/log/artifact-registry/registry.log` | Журнал работы приложения |
| `/etc/systemd/system/artifact-registry.service` | Юнит-файл `systemd` |

После завершения установки получите одноразовый пароль администратора и смените его при первом входе в Web UI:

```bash
sudo cat /var/lib/artifact-registry/admin.password
```

> Подробные инструкции по ручному развёртыванию на сервере, настройке **Nginx Reverse Proxy с TLS 1.3 / Docker OCI / SSE** и резервному копированию приведены в [docs/INSTALLATION.md](docs/INSTALLATION.md).

---

## 5. Ручная установка и запуск для разработчиков (локальный ПК)

Этот раздел описывает сборку из исходников и запуск **Artifact Registry** на локальном рабочем компьютере для разработки, отладки и проверки функциональности.

### 5.1. Предусловия

На локальной машине должны быть установлены:
- **Go** `1.27+` (по `go.mod` — Go `1.27.5`);
- **Node.js** `20+` и **npm** (тестировалось на Node.js `v22`);
- **PostgreSQL 16+** — либо **Docker + Docker Compose** (для запуска БД в контейнере);
- **GNU Make** и **Git**.

### 5.2. Клонирование репозитория

```bash
git clone https://git.cisec.ru/admin/artifact-registry.git
cd artifact-registry
```

### 5.3. Подготовка PostgreSQL 16+ (выберите один из вариантов)

По умолчанию `configs/config.example.yaml` ожидает локальный PostgreSQL со следующими параметрами:
```text
postgres://registry:registry_dev_password@127.0.0.1:5432/artifact_registry?sslmode=disable
```

#### Вариант A — Через Docker Compose (самый быстрый способ)

Запустит контейнеры `postgres:16-alpine` (порт `5432`) и `minio` (порты `9000`/`9001`, зарезервирован для S3 в v2):

```bash
make dev-up
# Проверить готовность PostgreSQL:
docker compose -f deploy/dev/docker-compose.yml ps
```

*(Остановить контейнеры позже: `make dev-down`.)*

#### Вариант B — Локальный PostgreSQL на хосте (без Docker)

Если на ПК установлен локальный PostgreSQL 16+, создайте роль и базу данных:

```bash
sudo -u postgres psql <<'SQL'
CREATE ROLE registry WITH LOGIN PASSWORD 'registry_dev_password';
CREATE DATABASE artifact_registry
  WITH OWNER = registry
       ENCODING = 'UTF8'
       TEMPLATE = template0;
GRANT ALL PRIVILEGES ON DATABASE artifact_registry TO registry;
SQL
```

> Также в `Makefile` есть таргет `make dev-pg-start` / `make dev-pg-stop`, поднимающий изолированный user-space инстанс PostgreSQL в каталоге `.pgdata-dev` без `sudo` и без Docker (при необходимости переопределите путь к бинарникам через `PG_BIN=/usr/lib/postgresql/16/bin make dev-pg-start`).

### 5.4. Сборка Frontend SPA и Go-бинарника

```bash
# 1. Установить зависимости фронтенда (один раз или после обновления package.json)
make web-install

# 2. Собрать фронтенд (web/dist) и статический Go-бинарник (bin/artifact-registry)
make build

# 3. Проверить собранный бинарник
./bin/artifact-registry version
# Ожидаемый вывод: artifact-registry 1.1.10-1
```

> **Примечание для разработчиков:** `vite build` очищает каталог `web/dist/` (включая `web/dist/.gitkeep`). Перед `git commit` убедитесь, что `web/dist/.gitkeep` присутствует (`touch web/dist/.gitkeep`).

### 5.5. Запуск системы на локальном ПК

#### Режим 1 — Полный собранный бинарник (как в production, Web UI встроен)

```bash
# (Опционально) явно применить миграции БД — при старте serve они также применяются автоматически
./bin/artifact-registry migrate -c configs/config.example.yaml

# Запустить сервер (Web UI + REST API + протоколы репозиториев на http://localhost:8081)
./bin/artifact-registry serve -c configs/config.example.yaml
```

> Для локального тестирования прокси-репозиториев на mock-серверы `127.0.0.1` можно временно разрешить loopback-соединения через переменную окружения:
> ```bash
> AR_OUTBOUND__ALLOW_LOOPBACK=true ./bin/artifact-registry serve -c configs/config.example.yaml
> ```

#### Режим 2 — Разработка с Hot Reload фронтенда (Vite Dev Server + Go Backend)

Откройте два терминала:

```bash
# Терминал 1 — Backend API на :8081
make run
```

```bash
# Терминал 2 — Frontend Vite Dev Server на :5173 (проксирует /api, /healthz, /readyz, /metrics на :8081)
make web-dev
```

После запуска откройте в браузере:
- `http://localhost:8081` — встроенный Web UI (в Режиме 1);
- `http://localhost:5173` — Web UI с HMR (в Режиме 2);
- `http://localhost:8081/api/docs` — интерактивная документация OpenAPI 3.1.

---

## 6. Локальная проверка возможностей после запуска

Ниже приведён короткий пошаговый сценарий, позволяющий за 5 минут убедиться в работоспособности всех основных подсистем на локальном ПК.

### Шаг 1. Проверка системных проб и метрик

```bash
curl -fsS http://localhost:8081/healthz && echo
# {"status":"ok"}

curl -fsS http://localhost:8081/readyz && echo
# {"status":"ready"}

curl -fsS http://localhost:8081/metrics | head -n 10
```

### Шаг 2. Первый вход в Web UI и смена пароля администратора

1. Получите одноразовый пароль пользователя `admin`, сгенерированный при первом старте:
   ```bash
   cat ./data/admin.password
   ```
2. Откройте `http://localhost:8081` в браузере.
3. Войдите под логином `admin` и скопированным паролем.
4. Завершите мастер первого входа (смените пароль — после этого `./data/admin.password` удалится автоматически).

### Шаг 3. Проверка хранилища и репозиториев (`raw`, `pypi`, `npm`, `docker/oci`)

1. **Создайте репозиторий `raw-hosted`** в Web UI (*Репозитории → Создать репозиторий*): формат `raw`, тип `hosted`, BlobStore `default`.
2. **Загрузите и скачайте тестовый артефакт через `curl`:**
   ```bash
   export AR_PASS='ВашНовыйПарольАдмина'
   echo "hello artifact registry" > /tmp/hello.txt

   # Публикация (PUT)
   curl -fsS -u "admin:${AR_PASS}" -T /tmp/hello.txt \
     http://localhost:8081/repository/raw-hosted/demo/1.0.0/hello.txt

   # Скачивание (GET) и метаданные (?describe=json)
   curl -fsS -u "admin:${AR_PASS}" \
     http://localhost:8081/repository/raw-hosted/demo/1.0.0/hello.txt
   curl -fsS -u "admin:${AR_PASS}" \
     "http://localhost:8081/repository/raw-hosted/demo/1.0.0/hello.txt?describe=json"
   ```
3. **Проверьте дерево и полнотекстовый поиск:**
   - В Web UI откройте *Просмотр (Browse)* → `raw-hosted/demo/1.0.0/hello.txt`.
   - Откройте *Поиск (Search)* и найдите `hello.txt`.
4. **Проверьте проксирование внешнего репозитория (например, `pypi-proxy` или `raw-proxy`):**
   - Создайте `raw-proxy` (формат `raw`, тип `proxy`, `Remote URL`: `https://ftp.gnu.org/gnu/hello/`).
   - Скачайте файл через прокси — он закэшируется в локальном `FileBlobStore` и появится в *Browse* и *Search*:
     ```bash
     curl -fsS -u "admin:${AR_PASS}" \
       http://localhost:8081/repository/raw-proxy/hello-2.12.tar.gz -o /tmp/hello-2.12.tar.gz
     ```
5. **Проверьте политики, планировщик и диагностику в Web UI:**
   - *Селекторы контента (CSEL):* протестируйте выражение `format == "raw" && path =^ "/demo/"` кнопкой **Предпросмотр**.
   - *Политики очистки (Cleanup Policies):* создайте политику, выполните **Предпросмотр** и скачайте **Dry-Run CSV**.
   - *Планировщик задач (Tasks):* запустите вручную `blobstore.recalculate` или `blobstore.compact` и наблюдайте live-лог выполнения.
   - *Безопасность → Аудит:* убедитесь, что все действия зафиксированы в журнале аудита.
   - *Система → Логи и Support ZIP:* переключите уровень логирования на лету и скачайте диагностический архив `Support ZIP` (пароли и ключи в нём автоматически замаскированы).

> Расширенные сценарии проверки **всех 6 форматов** (`raw`, `apt` + GPG, `rpm` + GPG, `pypi` + `twine`, `npm`, `docker/oci` + Helm OCI + выделенные порты) описаны в [docs/PREPROD_TESTING_PLAN.md](docs/PREPROD_TESTING_PLAN.md).

---

## 7. CLI-команды, конфигурация и тестирование

### Команды бинарника `artifact-registry`

```bash
artifact-registry serve [-c config.yaml]           # Запуск сервера и Web UI
artifact-registry migrate [-c config.yaml]         # Применение миграций PostgreSQL
artifact-registry reset-password [-c config.yaml]  # Сброс пароля admin (запись в admin.password)
artifact-registry version                          # Вывод версии приложения
```

### Переопределение конфигурации через переменные окружения (`AR_*`)

Приоритет загрузки настроек: `Defaults → YAML → ENV`. Для вложенных ключей используется двойное подчёркивание `__`:

| Переменная окружения | Ключ в `config.yaml` | Пример значения |
|---|---|---|
| `AR_SERVER__HOST` | `server.host` | `0.0.0.0` |
| `AR_SERVER__PORT` | `server.port` | `8081` |
| `AR_SERVER__BASE_URL` | `server.base_url` | `https://registry.example.com` |
| `AR_DATABASE__DSN` | `database.dsn` | `postgres://registry:pass@127.0.0.1:5432/artifact_registry?sslmode=disable` |
| `AR_STORAGE__DATA_DIR` | `storage.data_dir` | `/var/lib/artifact-registry` |
| `AR_SECURITY__MASTER_KEY` | `security.master_key` | 64 hex-символа (32 байта) |
| `AR_SECURITY__COOKIE_SECURE` | `security.cookie_secure` | `true` / `false` |
| `AR_OUTBOUND__ALLOW_LOOPBACK` | `outbound.allow_loopback` | `true` (только для локальных тестов) |
| `AR_LOGGING__LEVEL` | `logging.level` | `debug` / `info` / `warn` / `error` |

### Основные цели `Makefile` и запуск тестов

```bash
make build           # Полная сборка (web-build + build-backend)
make build-backend   # Сборка статического Go-бинарника (CGO_ENABLED=0)
make web-build       # Сборка TypeScript + Vite SPA
make test            # Запуск unit-тестов (go test -v ./...)
make test-race       # Запуск unit-тестов с детектором гонок (go test -race -count=1 ./...)
make lint            # Проверка go vet и golangci-lint (при наличии)
make package         # Полная сборка и упаковка .deb / .rpm в ./dist
make dev-up          # Запуск Docker Compose (PostgreSQL 16 + MinIO)
make dev-down        # Остановка Docker Compose
make clean           # Очистка ./bin и ./web/dist (с сохранением .gitkeep)
```

---

## 8. Дорожная карта (`v2.0`)

Текущий релиз **`v1.1.10-1`** (Фазы 0–4.5, Этап 5.4 — все **11 форматов** `raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`, `maven2`, `helm` classic, `nuget` v3, `go`, `cargo`, аудит `v1.1.8-1`–`v1.1.8-6`, хотфиксы SSE `v1.1.8-7`/`v1.1.8-8` и патч `v1.1.10-1`) полностью завершён и проверен на лабораторном стенде (`172.31.6.8` ↔ `172.31.6.9` / `172.31.6.10`). В следующей мажорной версии (**Фаза 5 / `v2.0`**, см. [docs/ROADMAP.md](docs/ROADMAP.md)) запланированы:

- **OpenLDAP / LDAPv3 Realm:** интеграция с OpenLDAP / FreeIPA / Active Directory (`ldap`, `StartTLS`, `ldaps` через Custom TrustStore), маппинг LDAP-групп на роли RBAC, тест подключения и входа в UI, а также ролевая фильтрация событий SSE на общей шине `EventBus`.
- **`S3BlobStore`:** объектное хранилище (AWS S3, MinIO, Ceph RGW, Yandex Object Storage) с Multipart Upload, SSE-S3/KMS и пакетным удалением.
- **Кластерный HA-режим:** синхронизация кэшей и настроек между несколькими узлами Artifact Registry через PostgreSQL `LISTEN/NOTIFY`.
- **Air-Gap Transfer (перенос в закрытые контура):** глобальный режим `outbound.air_gapped: true`, автономные `mirroring`-репозитории без выхода в интернет, потоковый транспортный пакет `.arbundle.tar` (FULL / DELTA по дате или `inventory.json`, `--split-size`, GPG-подпись и проверка `SHA-256`), CLI `export`/`import`/`inventory`, Web UI и офлайн-поставка `make release-offline`.
- **Полноценная документация `manuals/` с нуля** по свежим скриншотам всех экранов и модалок `https://repo.cisec.local`.
- **Бэклог (после основного функционала):** Docker-образ и `deploy/zimaos/docker-compose.yml` для развёртывания на ZimaOS; **Фаза 6 (`v3.0`)** — Supply Chain Security & Dependency Firewall ([ADR-001](docs/adr/ADR-001-dependency-firewall.md)).
