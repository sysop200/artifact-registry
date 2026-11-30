# Дорожная карта разработки (Roadmap) — Artifact Registry

> **Текущий статус:** **Релиз v1.0.0 полностью завершён и проверен (Фазы 0–4 ✅; 13 пакетов unit `-race` + live PostgreSQL E2E по всем форматам и подсистемам + единый статический бинарник 21 МБ с React 19 SPA).**  
> **Следующая фаза (v2.0):** **Фаза 5 — OpenLDAP / LDAPv3 Realm, `S3BlobStore`, кластерный HA, форматы `maven2`, `helm` (classic `index.yaml`), `nuget`**  
> **Техническое задание:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0)  
> **Целевой стек:** Go 1.27+, PostgreSQL 16+, `chi`, `huma/v2` (OpenAPI 3.1), `pgx/v5` + `goose`, `FileBlobStore`, React 19 + TS + Vite 6 + Tailwind v4 (`//go:embed`, сине-бежевая палитра, RU)

---

## Обзор стадий реализации

| Фаза | Область | Статус | Ключевой результат |
|---|---|---|---|
| **Фаза 0** | Аудит, очистка репозитория, перенос ТЗ и планирование | ✅ Завершена | Старый прототип очищен (`.git` сохранён), перенесено ТЗ v2.0, создан `ROADMAP.md`, `LICENSE` (MIT), `.gitignore`. |
| **Фаза 1** | Фундамент Backend, БД, `FileBlobStore`, Local Security и каркас Frontend SPA | ✅ Завершена | Единый статический бинарник со встроенным React 19 SPA, миграциями `goose`, `FileBlobStore`, RBAC/JWT/PAT/CSRF/Onboarding, OpenAPI 3.1, Prometheus, SSE. |
| **Фаза 2** | Движок `Hosted`/`Proxy`, форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search | ✅ Завершена | Единый `format.Plugin`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block, Anti-SSRF), `raw`, `apt` (GPG), `rpm` (GPG), `BrowseNode`, PostgreSQL FTS + UI (`Repositories`, `Browse`, `Search`, `Upload`). |
| **Фаза 3** | Приоритетные форматы `pypi`, `npm`, единый `docker / oci` | ✅ Завершена | Все 6 форматов v1 готовы: `pypi` (PEP 503/691 + `twine` + proxy), `npm` (`@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`, proxy), единый `docker / oci` (Path-routing + выделенные порты, chunked uploads, `/v2/token` Bearer Auth, OCI Artifacts / `referrers`, Docker Hub/GHCR proxy). |
| **Фаза 4** | Политики, Планировщик и Эксплуатация (**Релиз v1.0.0**) | ✅ Завершена | CSEL Content Selectors, Routing Rules (`ALLOW`/`BLOCK`), Cleanup Policies (+ Preview & CSV Dry-Run), Cron Scheduler + 10 задач v1 + SSE live-логи, SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks (HMAC-SHA256), Audit Log UI, Support ZIP, Log Viewer + динамический `slog`. |
| **Фаза 5** | Расширения версии **v2.0** | 🟡 Бэклог v2 | OpenLDAP / LDAPv3 Realm, `S3BlobStore` (MinIO/AWS/Ceph/Yandex OS), кластерный HA (`LISTEN/NOTIFY`), форматы `maven2`, `helm` (classic `index.yaml`), `nuget`. |

---

## Журнал выполненных фаз (Релиз v1.0.0)

### ✅ Фаза 0 — Подготовка и инициализация (Завершена)
- [x] Аудит и очистка прототипа, перенос согласованного ТЗ (`docs/TECHNICAL_SPEC_GO.md`), `LICENSE` (MIT), `.gitignore`.

### ✅ Фаза 1 — Фундамент и инфраструктура (Завершена)
- [x] Конфигурация `koanf/v2`, 9-фазный `LifecycleManager`, PostgreSQL `pgx/v5` + 4 встроенные миграции `goose`, `FileBlobStore` (атомарная запись, chunked uploads, soft-delete, compaction, квоты), Local Security (`Argon2id`, `AES-256-GCM`, PAT, RBAC, JWT Cookie, CSRF, Onboarding, `audit_logs`), `EventBus`/SSE, OpenAPI 3.1 (`huma/v2`), каркас React 19 SPA (сине-бежевая тема, RU, `//go:embed`).

### ✅ Фаза 2 — Ядро репозиториев (`hosted`/`proxy`), форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search (Завершена)
- [x] `format.Plugin`, `Manager`, `ContentService`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block + stale fallback), `httpclient` с `DialContext` Anti-SSRF, `HTTPBridge` (`Range` 206, `304`, `?describe=json`), `raw`, `apt` (`.deb` + GPG `InRelease`/`Release.gpg`), `rpm` (`.rpm` + `repodata` + GPG `repomd.xml.asc`), `BrowseNode`, PostgreSQL FTS (`TSVECTOR` + `pg_trgm`), экраны `Repositories`, `Browse`, `Search`, `Upload`.

### ✅ Фаза 3 — Приоритетные форматы `pypi`, `npm` и единый `docker / oci` (Завершена)
- [x] `pypi` (PEP 503/691, `twine`, `.whl`/`.tar.gz` парсер, proxy с перезаписью ссылок), `npm` (`@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`/`unpublish`, proxy), единый `docker / oci` (OCI Distribution v1.1 + Docker Registry v2, Path-routing + выделенные порты, chunked uploads, cross-repo mount, `/v2/token` Bearer JWT, OCI Artifacts / Helm OCI / `referrers`, Docker Hub/GHCR proxy) + обновлённый UI.

### ✅ Фаза 4 — Политики, Планировщик и Эксплуатация — Релиз v1.0.0 (Завершена)
- [x] **Content Selectors (`internal/selector`):** лексер/парсер/AST CSEL (`format`, `path`, `coordinate.group`, `coordinate.name`, `coordinate.version`, операторы `==`, `!=`, `=^`, `=~` RE2, `&&`, `||`, `(...)`) с безопасной компиляцией в параметризованный SQL PostgreSQL + `/api/v1/content-selectors` (+ `/preview`).
- [x] **Routing Rules (`internal/repository/routing`):** движок `ALLOW`/`BLOCK` с RE2-матчерами, кэшем скомпилированных выражений, проверкой в `HTTPBridge` (`403 Forbidden` для proxy-репозиториев) + `/api/v1/routing-rules` (+ `/preview`).
- [x] **Cleanup Policies (`internal/cleanup`):** критерии возраста публикации, давности скачивания, типа релизов, regex пути и удержания последних N версий (`retain_last_n`), привязка к репозиториям, `/api/v1/cleanup-policies` (+ `/preview`, `/dry-run` CSV).
- [x] **Планировщик задач (`internal/scheduler`):** `robfig/cron/v3` + PostgreSQL advisory locks (`pg_try_advisory_lock`), расписания `manual`/`once`/`interval`/`cron`, отмена (`context.CancelFunc`), история `task_executions`, per-task лог-файлы + live-стрим по SSE, все 10 встроенных задач v1 (`blobstore.compact`, `blobstore.recalculate`, `blobstore.cleanup-unused`, `repository.cleanup`, `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `oci.gc-unreferenced-blobs`, `logs.cleanup`).
- [x] **Интеграции и диагностика:**
  - `internal/ssl` — Custom SSL TrustStore (PEM + импорт с `host:port`, горячее обновление `RootCAs` в `httpclient`).
  - `internal/httpclient` — горячее обновление корпоративного Outbound HTTP/HTTPS Proxy + `nonProxyHosts` (`/api/v1/system/http`).
  - `internal/email` — SMTP (`none`/`starttls`/`tls`, Custom TrustStore, шифрование пароля AES-256-GCM, тестовая отправка `/api/v1/system/email/test`).
  - `internal/webhook` — асинхронная очередь вебхуков (512 буфер, ретраи, подпись `X-ArtifactRegistry-Signature-256` HMAC-SHA256).
  - `internal/support` — кольцевой буфер логов `LogHub` + динамическая смена `slog.LevelVar` (`/api/v1/system/logging`, `/api/v1/system/logs`) + генератор санитизированного **Support ZIP** (`/api/v1/system/support-zip`).
  - `GET /api/v1/security/audit` — API журнала аудита.
- [x] **Frontend UI Фазы 4 и верификация v1.0.0:**
  - Реализованы экраны `Cleanup Policies` (+ Preview/CSV Dry-Run), `Routing Rules` (+ тестер), `Content Selectors` (+ SQL Preview), `Tasks` (+ Run/Stop/Logs), `SSL TrustStore`, `Audit Log` (с фиксацией клиентского `IP`), `HTTP Proxy`, `SMTP`, `Webhooks`, `Логи и Support ZIP`.
  - Доработки по итогам локального тестирования (2026-11-30): строгие RBAC route guards во фронтенде, гранулярный анонимный доступ только к явно разрешённым репозиториям (`FilterAnonymousReadOnlyPermissions` + `/api/v1/security/anonymous/repositories`), мгновенный показ OS-конфигурации подключения в `BrowsePage`, редактирование репозиториев в UI, таблицы «Привилегия/Роль — Назначение» со скроллингом и поиском, оформление `readme.md` с галереей скриншотов (`docs/images/`).
  - Пройдены `go vet ./...`, `go test -race -count=1 ./...` (PASS по всем 13 пакетам), `tsc` + `vite build`, сборка статического бинарника `bin/artifact-registry` (`21 МБ`, `v1.0.0`), live PostgreSQL E2E (Webhooks HMAC-SHA256, Routing Rules 403, CSEL Preview, Cleanup Preview + CSV + Cron Task, SSL TrustStore, HTTP Proxy, SMTP, dynamic `slog`, Audit Log с IP, Support ZIP с маскированием секретов).

---

## 🟡 Бэклог следующей версии: Фаза 5 (v2.0)

- [ ] **OpenLDAP / LDAPv3 Realm:** подключение к OpenLDAP / FreeIPA / Active Directory (Simple/StartTLS/LDAPS, маппинг групп на роли, тест соединения и логина в UI).
- [ ] **`S3BlobStore` (`internal/blobstore/s3`):** AWS S3, MinIO, Ceph RGW, Yandex Object Storage (multipart upload, SSE-S3/KMS, batch `DeleteObjects`) + кластерный HA-режим через PostgreSQL `LISTEN/NOTIFY`.
- [ ] **Дополнительные форматы v2:** `maven2` (GAV/SNAPSHOT, `maven-metadata.xml`, `Remove Snapshots`), `helm` *(классический `index.yaml`; Helm OCI уже работает в v1)*, `nuget` (NuGet v3 Service Index + `X-NuGet-ApiKey`).
