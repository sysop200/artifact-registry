# Дорожная карта разработки (Roadmap) — Artifact Registry

> **Текущий статус:** **Фаза 3 завершена и проверена (все 6 форматов v1 активны: `raw`, `apt`, `rpm`, `pypi`, `npm`, `docker / oci`; unit `-race` + live PostgreSQL E2E `twine`/`npm`/`oci` + единый бинарник 20 МБ с React SPA).**  
> **Следующая фаза:** **Фаза 4 — Политики, Планировщик и Эксплуатация (Релиз v1.0)**  
> **Техническое задание:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0)  
> **Целевой стек:** Go 1.27+, PostgreSQL 16+, `chi`, `huma/v2` (OpenAPI 3.1), `pgx/v5` + `goose`, `FileBlobStore`, React 19 + TS + Vite 6 + Tailwind v4 (`//go:embed`, сине-бежевая палитра, RU)

---

## Обзор стадий реализации

| Фаза | Область | Статус | Ключевой результат |
|---|---|---|---|
| **Фаза 0** | Аудит, очистка репозитория, перенос ТЗ и планирование | ✅ Завершена | Старый несоответствующий прототип очищен (`.git` сохранён), перенесено ТЗ v2.0, создан `ROADMAP.md`, `LICENSE` (MIT), `.gitignore`. |
| **Фаза 1** | Фундамент Backend, БД, `FileBlobStore`, Local Security и каркас Frontend SPA | ✅ Завершена | Собран единый статический бинарник `bin/artifact-registry` с React 19 SPA, миграциями `goose`, `FileBlobStore`, RBAC/JWT/PAT/CSRF/Onboarding, OpenAPI 3.1, Prometheus, SSE. |
| **Фаза 2** | Движок `Hosted`/`Proxy`, форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search | ✅ Завершена | Единый `format.Plugin`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block, Anti-SSRF), `raw`, `apt` (GPG), `rpm` (GPG), `BrowseNode`, PostgreSQL FTS + UI (`Repositories`, `Browse`, `Search`, `Upload`). |
| **Фаза 3** | Приоритетные форматы `pypi`, `npm`, единый `docker / oci` | ✅ Завершена | Все 6 форматов v1 готовы: `pypi` (PEP 503/691 + `twine` + proxy), `npm` (`@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`, proxy), единый `docker / oci` (Path-routing + выделенные порты, chunked uploads, `/v2/token` Bearer Auth, OCI Artifacts / `referrers`, Docker Hub/GHCR proxy) + обновлённый UI. |
| **Фаза 4** | Политики, Планировщик и Эксплуатация (Релиз **v1.0**) | 🟡 Запланирована (следующая) | CSEL Content Selectors, Routing Rules, Cleanup Policies (+ Preview/CSV), Cron Scheduler + SSE live-логи, SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks, Audit Log UI, Support ZIP, Log Viewer. |
| **Фаза 5** | Расширения версии **v2.0** | ⚪ Бэклог v2 | OpenLDAP / LDAPv3 Realm, `S3BlobStore` (MinIO/AWS/Ceph/Yandex OS), кластерный HA, форматы `maven2`, `helm` (classic `index.yaml`), `nuget`. |

---

## Журнал выполненных фаз

### ✅ Фаза 0 — Подготовка и инициализация (Завершена)
- [x] Аудит и очистка прототипа с сохранением `.git` и remote `origin`.
- [x] Перенос согласованного ТЗ (`docs/TECHNICAL_SPEC_GO.md`), создание `docs/ROADMAP.md`, `LICENSE` (MIT), `.gitignore`.

### ✅ Фаза 1 — Фундамент и инфраструктура (Завершена)
- [x] Окружение Kali Linux (`Go 1.27.4`, `Node.js v22.23.5`, локальный PostgreSQL 18 + `deploy/dev/docker-compose.yml`), `Makefile`, `deploy/systemd/artifact-registry.service`, `configs/config.example.yaml`.
- [x] `internal/config` (`koanf/v2`), `log/slog`, 9-фазный `LifecycleManager`, `pgx/v5` + `goose` (4 встроенных миграции), `FileBlobStore`, Local Security (`Argon2id`, `AES-256-GCM`, PAT, RBAC, JWT Cookie, CSRF, Onboarding, `audit_logs`), `EventBus` + SSE, `huma/v2` OpenAPI 3.1, каркас React 19 SPA (`//go:embed`, сине-бежевая тема, RU).

### ✅ Фаза 2 — Ядро репозиториев (`hosted`/`proxy`), форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search (Завершена)
- [x] Единый `format.Plugin`, `Manager`, `ContentService`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block + stale fallback), `httpclient` с `DialContext` Anti-SSRF, `HTTPBridge` (`/repository/{repo}/*`, `Range` 206, `304`, `?describe=json`).
- [x] Форматы `raw`, `apt` (чистый Go `.deb` + `Packages{,.gz,.bz2}` + `Release` + GPG `InRelease`/`Release.gpg`), `rpm` (чистый Go `.rpm` + `repodata/*` + GPG `repomd.xml.asc`), `BrowseNode`, PostgreSQL FTS (`TSVECTOR` + `pg_trgm`) + экраны `Repositories`, `Browse`, `Search`, `Upload`.

### ✅ Фаза 3 — Приоритетные форматы `pypi`, `npm` и единый `docker / oci` (Завершена)
- [x] **Формат `pypi` (`internal/formats/pypi`):**
  - Чистый Go-парсер `.whl` (`*.dist-info/METADATA`) и `.tar.gz`/`.zip` (`PKG-INFO`), нормализация имён PEP 503.
  - `hosted`: PEP 503 HTML Simple API (`/simple/`, `/simple/{pkg}/`), PEP 691 JSON Simple API (`application/vnd.pypi.simple.v1+json`), загрузка через `twine upload` (`POST /` multipart с проверкой `sha256_digest`/`md5_digest`), загрузка через Web UI.
  - `proxy`: проксирование `pypi.org`/upstream с переписыванием ссылок Simple API на локальный URL прокси и кэшированием файлов с внешних хостов (`files.pythonhosted.org`).
- [x] **Формат `npm` (`internal/formats/npm`):**
  - Обычные и scoped-пакеты (`@scope/pkg` и `@scope%2fpkg`), packument JSON, `dist-tags` (`GET`/`PUT`/`DELETE /-/package/<pkg>/dist-tags`), скачивание tarball, публикация (`PUT /<pkg>` с извлечением base64 `_attachments` и валидацией `shasum`/`integrity` SRI), unpublish (`DELETE`), `npm login` (`PUT /-/user/org.couchdb.user:<name>` → выпуск PAT), `/-/v1/search`, `/-/ping`, `/-/whoami`.
  - `proxy`: переписывание `dist.tarball` на локальный URL и кэширование tarball. Загрузка `.tgz` через Web UI с разбором `package/package.json`.
- [x] **Единый формат `docker / oci` (`internal/formats/oci`):**
  - OCI Distribution v1.1 + Docker Registry HTTP API v2: Docker Manifest v2 Schema 2, Manifest List, OCI Image Manifest v1, OCI Image Index v1, OCI Artifacts / Helm OCI (`artifactType` и `GET /v2/<name>/referrers/<digest>` с фильтрацией `?artifactType=`).
  - **Маршрутизация (Вариант 1):** Path-routing на основном порту (`<host>:8081/<repo>/<image>:<tag>`) по умолчанию + динамический `ListenerManager` для опциональных выделенных HTTP/HTTPS портов на репозиторий (`config.oci.http_port`/`https_port`).
  - Chunked blob uploads (`POST`/`GET`/`PATCH`/`PUT`/`DELETE /v2/<name>/blobs/uploads/...` поверх `FileBlobStore.ChunkedUploader`), монолитный upload `?digest=`, cross-repo mount `?mount=&from=` через `ContentService.LinkExistingBlob`, `tags/list`, `_catalog`.
  - Bearer Auth challenge + `GET/POST /v2/token` (обмен Basic/PAT/Anonymous на scoped JWT с RBAC-проверкой `pull`/`push`/`delete`).
  - `proxy`: автоматический обмен upstream Bearer-токенов (Docker Hub `registry-1.docker.io` + `auth.docker.io` + авто-префикс `library/`, GHCR, Quay) + `singleflight` и кэширование манифестов и блобов.
- [x] **Frontend UI и верификация Фазы 3:**
  - Расширены формы и фильтры `Repositories` (включая `oci.http_port`, `index_type`, `force_basic_auth`), `Search`, `Upload`, `Welcome` (все 6 форматов v1 активны), добавлены сниппеты `pip`/`twine`/`npm`/`docker`/`helm oci://`.
  - `go vet ./...` + `go test -race -count=1 ./...` (PASS по всем 10 тестовым пакетам), `tsc` + `vite build` (`136.9 КБ` gzip JS), статический бинарник `bin/artifact-registry` (`20 МБ`, `CGO_ENABLED=0`), live PostgreSQL E2E (`twine upload`, PEP 503/691, PyPI proxy, `npm login` + `@demo/hello` publish + `dist-tags`, Docker/OCI v2 Path-routing + выделенный порт `:18500` + chunked upload + `/v2/token` + `referrers` + кросс-форматный Search).

---

## 🟡 План следующей фазы: Фаза 4 — Политики, Планировщик и Эксплуатация (Релиз v1.0)

### 4.1 Политики контента и маршрутизации (`internal/selector`, `internal/repository/routing`, `internal/cleanup`)
- [ ] **Content Selectors (CSEL → PostgreSQL SQL):** лексер/парсер выражений (`format`, `path`, `coordinate.group`, `coordinate.name`, `coordinate.version`, операторы `==`, `!=`, `=^`, `=~` RE2, `&&`, `||`, `(...)`), безопасная компиляция в параметризованный `WHERE`, REST API `/api/v1/content-selectors` (+ `/preview`) и интеграция с RBAC-привилегией `repository-content-selector`.
- [ ] **Routing Rules:** движок `ALLOW`/`BLOCK` regex-правил в `HTTPBridge` для proxy-репозиториев, REST API `/api/v1/routing-rules` (+ `/preview`) и привязка `routing_rule_id` в репозиториях.
- [ ] **Cleanup Policies:** критерии возраста публикации (`lastBlobUpdated`), давности скачивания (`lastDownloaded`), `RELEASES`/`PRERELEASES`, regex пути, удержание последних N версий (`retain`), REST API `/api/v1/cleanup-policies` (+ `/preview`, `/dry-run` CSV).

### 4.2 Планировщик задач (`internal/scheduler`)
- [ ] Планировщик поверх `robfig/cron/v3` + PostgreSQL (`scheduled_tasks`, `task_executions`, advisory locks), расписания `Manual`/`Once`/`Interval`/`Cron`, отмена (`context.CancelFunc`), per-task live-логи по SSE.
- [ ] Встроенные задачи v1: `blobstore.compact`, `blobstore.recalculate`, `blobstore.cleanup-unused`, `repository.cleanup`, `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `oci.gc-unreferenced-blobs`, `logs.cleanup`.
- [ ] REST API `/api/v1/tasks` (`/{id}/run`, `/{id}/stop`, `/{id}/executions`, `/{id}/logs`).

### 4.3 Эксплуатация, Интеграции и Диагностика (`internal/ssl`, `internal/email`, `internal/webhook`, `internal/support`)
- [ ] **Custom SSL TrustStore:** управление PEM-сертификатами (`ssl_certificates`), импорт с `host:port`, подключение в `httpclient.Client` и SMTP; **Outbound HTTP Proxy** (`system_settings` + `nonProxyHosts`).
- [ ] **Email (SMTP)** с тестовой отправкой и **Webhooks** (асинхронная очередь, ретраи, подпись `X-ArtifactRegistry-Signature-256` HMAC-SHA256).
- [ ] **Diagnostics & Audit UI:** генератор **Support ZIP** (`/api/v1/system/support-zip`), live-просмотрщик логов + смена уровня `slog` на лету (`/api/v1/system/logging`, `/api/v1/system/logs`), журнал аудита (`/api/v1/security/audit`).
- [ ] **Frontend UI Фазы 4:** экраны `Cleanup Policies`, `Routing Rules`, `Content Selectors`, `Tasks` (+ live-логи), `SSL Certificates`, `Audit Log`, `HTTP Proxy`, `SMTP`, `Webhooks`, `Logs` & `Support ZIP`.
- [ ] Финальная проверка v1.0 (unit `-race` + E2E) + обновление `docs/ROADMAP.md` и локальный коммит релиза **v1.0**.
