# Срез состояния разработки (Session Handoff) — Artifact Registry

> **Дата среза:** 2026-11-27  
> **Проект:** `/home/nmv/Project/artifact-registry` (модуль `artifact-registry`, Go `1.27.4`, лицензия MIT)  
> **Git:** ветка `main`, remote `origin → https://git.cisec.ru/admin/artifact-registry.git` (локальные коммиты, без push)  
> **Текущая точка:** **Релиз v1.0.0 (Фазы 0–4) полностью завершён и проверен! Все требования версии v1 из ТЗ выполнены.**

---

## 1. Итог версии v1.0.0

Собран единый статический нативный бинарник `bin/artifact-registry` (`21 МБ`, `CGO_ENABLED=0`) со встроенным React 19 SPA (`//go:embed`, русский язык, сине-бежевая светлая + ночная тёмная темы):
- **Хранение и БД:** PostgreSQL 16+ (`pgx/v5` + 4 миграции `goose`), `FileBlobStore` (атомарная запись, chunked upload, soft-delete, compaction, квоты, метрики).
- **Репозитории (`hosted` / `proxy`):** 6 приоритетных форматов v1 — **`raw`**, **`apt`** (GPG `InRelease`/`Release.gpg`), **`rpm`** (`repodata` + GPG `repomd.xml.asc`), **`pypi`** (PEP 503/691 + `twine`), **`npm`** (`@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`), единый **`docker / oci`** (Path-routing + опциональные выделенные порты, chunked upload, cross-repo mount, `/v2/token` Bearer JWT, OCI 1.1 `referrers`, Docker Hub/GHCR proxy).
- **Поиск и навигация:** асинхронное дерево `BrowseNode` и полнотекстовый поиск PostgreSQL (`TSVECTOR` + `pg_trgm`) с RBAC-фильтрацией в SQL.
- **Безопасность:** `Argon2id`, `AES-256-GCM` `SecretBox`, PAT, RBAC (5 типов привилегий + иерархия ролей), JWT Cookie + `revoked_jwts`, CSRF, CORS, Onboarding, `audit_logs`, Anti-SSRF на уровне `DialContext`, Custom SSL TrustStore.
- **Политики и эксплуатация:** Content Selectors (CSEL → SQL + Preview), Routing Rules (`ALLOW`/`BLOCK` + тестер), Cleanup Policies (+ Preview и CSV Dry-Run), планировщик задач (`robfig/cron/v3` + PG advisory locks + 10 встроенных задач v1 + live-логи), Read-Only Freeze, Outbound HTTP Proxy, SMTP, Webhooks (HMAC-SHA256), динамический `slog`, Log Viewer, Support ZIP, OpenAPI 3.1 (`/api/docs`) и Prometheus (`/metrics`).

---

## 2. Следующие шаги (Бэклог Фазы 5 — v2.0)

Подробности см. в [docs/ROADMAP.md](ROADMAP.md) и [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md):
1. **OpenLDAP / LDAPv3 Realm** (подключение, StartTLS/LDAPS, маппинг групп на роли, тест в UI).
2. **`S3BlobStore`** (`internal/blobstore/s3`: AWS S3 / MinIO / Ceph / Yandex OS) + кластерный HA (`LISTEN/NOTIFY`).
3. **Форматы v2:** `maven2`, `helm` (classic `index.yaml`), `nuget`.
