# Дорожная карта разработки (Roadmap) — Artifact Registry

> **Текущий статус:** **Фаза 1 завершена и проверена (unit `-race` + live PostgreSQL E2E + единый бинарник 17 МБ с React SPA).**  
> **Следующая фаза:** **Фаза 2 — Ядро репозиториев (`hosted`/`proxy`), форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search**  
> **Техническое задание:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0)  
> **Целевой стек:** Go 1.27+, PostgreSQL 16+, `chi`, `huma/v2` (OpenAPI 3.1), `pgx/v5` + `goose`, `FileBlobStore`, React 19 + TS + Vite 6 + Tailwind v4 (`//go:embed`, сине-бежевая палитра, RU)

---

## Обзор стадий реализации

| Фаза | Область | Статус | Ключевой результат |
|---|---|---|---|
| **Фаза 0** | Аудит, очистка репозитория, перенос ТЗ и планирование | ✅ Завершена | Старый несоответствующий прототип очищен (`.git` сохранён), перенесено ТЗ v2.0, создан `ROADMAP.md`, `LICENSE` (MIT), `.gitignore`. |
| **Фаза 1** | Фундамент Backend, БД, `FileBlobStore`, Local Security и каркас Frontend SPA | ✅ Завершена | Собран единый статический бинарник `bin/artifact-registry` (17 МБ) с React 19 SPA, миграциями `goose`, `FileBlobStore`, RBAC/JWT/PAT/CSRF/Onboarding, OpenAPI 3.1, Prometheus, SSE. Пройдены `go test -race` и live E2E с PostgreSQL. |
| **Фаза 2** | Движок `Hosted`/`Proxy`, форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search | 🟡 Запланирована (следующая) | Единый `format.Plugin`, `ProxyEngine` (`singleflight`, TTL, `304`, Negative Cache, Auto-Block, Anti-SSRF), `raw`, `apt` (GPG), `rpm` (GPG), дерево `BrowseNode`, PostgreSQL FTS + UI (`Repositories`, `Browse`, `Search`, `Upload`). |
| **Фаза 3** | Приоритетные форматы `pypi`, `npm`, единый `docker / oci` | ⚪ Ожидает | Работа `pip`/`twine`, `npm`, `docker`/`podman`/`helm oci://` (Path-routing + опциональные порты, chunked uploads, Bearer Auth `/v2/token`). |
| **Фаза 4** | Политики, Планировщик и Эксплуатация (Релиз **v1.0**) | ⚪ Ожидает | CSEL Content Selectors, Routing Rules, Cleanup Policies (+ Preview/CSV), Cron Scheduler + SSE live-логи, SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks, Audit Log UI, Support ZIP, Log Viewer. |
| **Фаза 5** | Расширения версии **v2.0** | ⚪ Бэклог v2 | OpenLDAP / LDAPv3 Realm, `S3BlobStore` (MinIO/AWS/Ceph/Yandex OS), кластерный HA, форматы `maven2`, `helm` (classic `index.yaml`), `nuget`. |

---

## Журнал выполненных фаз

### ✅ Фаза 0 — Подготовка и инициализация (Завершена)
- [x] Ревью предыдущего кода в `/home/nmv/Project/artifact-registry`.
- [x] Очистка несоответствующего ТЗ кода с сохранением `.git` и remote `origin`.
- [x] Перенос согласованного ТЗ (`docs/TECHNICAL_SPEC_GO.md`), создание `docs/ROADMAP.md`, `LICENSE` (MIT), `.gitignore`.

### ✅ Фаза 1 — Фундамент и инфраструктура (Завершена)
- [x] **Среда разработки (Kali Linux):** проверен Go `1.27.4`, локально в `~/.local/node` установлен Node.js `v22.23.5` (npm `10.9.9`) с проверкой SHA-256, настроены `Makefile` (`dev-pg-start` на локальном PostgreSQL 18 без sudo и `dev-up` на `deploy/dev/docker-compose.yml` с PostgreSQL 16 + MinIO), `deploy/systemd/artifact-registry.service`, `configs/config.example.yaml`.
- [x] **Конфигурация и жизненный цикл:** `internal/config` (`koanf/v2`: Defaults → YAML → `AR_*` ENV), `log/slog`, 9-фазный `LifecycleManager` с обратным graceful shutdown (`internal/app`), CLI (`serve`, `migrate`, `reset-password`, `version`).
- [x] **PostgreSQL и миграции:** `internal/database` (`pgx/v5`, `FreezeGuard`, `WithTx`) + 4 встроенных миграции `goose` (`00001_core_storage.sql`, `00002_repositories.sql`, `00003_security.sql`, `00004_operations.sql`).
- [x] **`FileBlobStore`:** `internal/blobstore` + `internal/blobstore/file` (date-based `content/yyyy/MM/dd/HH/mm/<uuid>.{bytes,meta.json}`, потоковая атомарная запись с MD5/SHA1/SHA256/SHA512, `OpenRange`, `ChunkedUploader`, `SoftDelete`/`Undelete`/`HardDelete`/`Compact`, `SoftQuota` через `statfs`, `Manager` с автосозданием `default` и сбросом метрик в БД) + unit-тесты `-race`.
- [x] **Local Security, RBAC и SSE:** `internal/security` (`Argon2id`, `AES-256-GCM` `SecretBox` с `master.key`, PAT SHA-256, `AuthRealm` + `LocalRealm`, 5 типов BREAD-привилегий, иерархические роли с детектором циклов, JWT Cookie + `revoked_jwts`, CSRF `Sec-Fetch-Site` + `X-CSRF-Token`, CORS, Onboarding + `admin.password`, `audit_logs`) + `internal/events` (`Bus` + SSE Hub) + unit-тесты `-race`.
- [x] **HTTP / OpenAPI 3.1:** `chi` + `huma/v2` (`/api/openapi.json`, `/api/docs`, RFC 7807), `/healthz`, `/readyz`, `/metrics` (Prometheus), `/api/v1/events/stream` (SSE), `/api/v1/auth/*`, `/api/v1/blobstores/*`, `/api/v1/security/*`, `/api/v1/system/*`.
- [x] **Frontend SPA (`web/` + `//go:embed`):** React 19 + TypeScript + Vite 6 + Tailwind CSS v4 (сине-бежевая светлая + тёмная ночная синяя тема, русский язык `i18next`), App Shell в духе Nexus, Login, Onboarding, Welcome Dashboard, BlobStores, Users, Roles, Privileges, Anonymous, Read-Only, API Docs, Profile, PAT Tokens.
- [x] **Верификация Фазы 1:** `go test -race ./...` (PASS), `npm run build` (125 КБ gzip JS, 0 ошибок TS), `make build-backend` (17 МБ `CGO_ENABLED=0`), live PostgreSQL E2E smoke test (health/ready/SPA/OpenAPI/metrics → `admin.password` login → Onboarding → BlobStores CRUD → PAT auth → Read-Only Freeze 503 → SIGTERM graceful shutdown).

---

## 🟡 План следующей фазы: Фаза 2 — Ядро репозиториев (`hosted`/`proxy`) и форматы `raw`, `apt`, `rpm`

### 2.1 Движок репозиториев и HTTP Bridge (`internal/repository`, `internal/formats`)
- [ ] Определить интерфейс `format.Plugin` и реестр `internal/formats/registry.go` (единый контракт для всех форматов v1 и v2).
- [ ] Реализовать `RepositoryManager` (CRUD репозиториев `hosted`/`proxy` в PostgreSQL, валидация имён, привязка `BlobStore`, `online`, `cache_token`, `WritePolicy`: `ALLOW`/`ALLOW_ONCE`/`DENY`/`READ_ONLY`).
- [ ] Реализовать `ContentService` (транзакционное сохранение/чтение/удаление `components`, `assets`, `asset_blobs`, подсчёт `last_downloaded`, переиспользование/мягкое удаление блобов).
- [ ] Реализовать общий HTTP Bridge `/repository/{repoName}/{path...}`: path-нормализация, RBAC `repository-view:<format>:<repo>:<action>`, `online`/Freeze проверки, `If-None-Match`/`If-Modified-Since` (`304`), `Range` (`206 Partial Content`), `MIME`-валидация (`internal/mime`), `?describe=json`.

### 2.2 Proxy Engine (`internal/repository/proxy`, `internal/httpclient`)
- [ ] Централизованный `httpclient` с `DialContext` **Anti-SSRF** (безусловная блокировка `169.254.169.254` + приватные сети с белым списком).
- [ ] `ProxyEngine`: `singleflight.Group` (thundering-herd protection), двухуровневый TTL (`contentMaxAge` / `metadataMaxAge`), conditional upstream fetch (`304 Not Modified`), Negative Cache (`otter` 404 TTL), Auto-Block при сбоях upstream + graceful fallback на stale-кэш, ручная инвалидация (`POST /api/v1/repositories/{name}/invalidate-cache`).

### 2.3 Форматы Волны №1 (`raw`, `apt`, `rpm`)
- [ ] **`internal/formats/raw`** (`hosted`/`proxy`): произвольные пути, `Content-Disposition` (`INLINE`/`ATTACHMENT`), редирект `/` → `/index.html`, upload через REST/UI.
- [ ] **`internal/formats/apt`** (`hosted`/`proxy`): чистый Go-парсер `.deb` (`ar` + `control.tar.{gz,xz,zst}`), хранение в `pool/...`, кэш control-секций в `format_kv`, генерация `Packages{,.gz,.bz2}`, `Release`, GPG-подпись `Release.gpg` и `InRelease` (`gopenpgp`, автогенерация + загрузка своего ключа + экспорт `GET /api/v1/repositories/{name}/gpg-key`), debounced и ручная пересборка, проксирование стандартных и flat Debian/Ubuntu/Kali репозиториев.
- [ ] **`internal/formats/rpm`** (`hosted`/`proxy`): чистый Go-парсер бинарного заголовка `.rpm`, кэш XML в `format_kv`, генерация `repodata/{repomd.xml,primary.xml.gz,filelists.xml.gz,other.xml.gz}` + GPG-подпись `repomd.xml.asc`, `PUT` загрузка + проксирование YUM/DNF.

### 2.4 Дерево `BrowseNode`, PostgreSQL Search и Frontend-экраны Фазы 2
- [ ] Асинхронный генератор дерева `BrowseNode` (`internal/repository/browse`) + `GET /api/v1/repositories/{name}/browse`.
- [ ] Асинхронный индексатор и движок поиска (`internal/search`) поверх `search_index` (`TSVECTOR` + `pg_trgm`) + REST `/api/v1/search`, `/api/v1/search/assets`, `/api/v1/search/assets/download`.
- [ ] REST API `/api/v1/repositories`, `/api/v1/components`, `/api/v1/assets`.
- [ ] Frontend SPA: полнофункциональные экраны **`Repositories`** (создание/редактирование `hosted`/`proxy`, GPG-ключ, Invalidate Cache, Rebuild Index), **`Browse`** (дерево репозитория + карточка деталей ассета/компонента со сниппетами `curl`/`apt`/`dnf` и удалением), **`Search`** (фильтры по формату, репозиторию, координатам, хэшам) и **`Upload`** (загрузка для `raw`, `apt`, `rpm`).
- [ ] Unit + Integration + протокольные E2E-тесты (`curl`, `apt`, `rpm`) + обновление `ROADMAP.md` и локальный коммит Фазы 2.
