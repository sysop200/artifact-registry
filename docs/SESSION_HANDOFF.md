# Срез состояния разработки (Session Handoff) — Artifact Registry

> **Дата среза:** 2026-11-27  
> **Проект:** `/home/nmv/Project/artifact-registry` (модуль `artifact-registry`, Go `1.27.4`, лицензия MIT)  
> **Git:** ветка `main`, remote `origin → https://git.cisec.ru/admin/artifact-registry.git` (локальные коммиты, без push)  
> **Текущая точка:** **Фаза 3 полностью завершена и проверена (все 6 форматов v1 работают: `raw`, `apt`, `rpm`, `pypi`, `npm`, `docker / oci`). Готовы к старту Фазы 4 (Релиз v1.0).**

---

## 1. Какие файлы перечитать в новой сессии (обязательный минимум)

Чтобы полностью восстановить контекст за 1 ход, прочитайте из каталога `/home/nmv/Project/artifact-registry`:

1. **[docs/SESSION_HANDOFF.md](SESSION_HANDOFF.md)** *(этот файл)* — срез состояния, окружения, решений и точки входа в Фазу 4.
2. **[docs/ROADMAP.md](ROADMAP.md)** — живая дорожная карта с журналом выполненных фаз (Фаза 0–3) и детальным чек-листом **Фазы 4 (Релиз v1.0)**.
3. **[docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md)** — согласованное ТЗ (Редакция v2.0).

Ключевые точки интеграции кода для Фазы 4:
- `internal/database/migrations/00004_operations.sql` и `00002_repositories.sql` / `00003_security.sql` — таблицы `routing_rules`, `content_selectors`, `cleanup_policies`, `repository_cleanup_policies`, `scheduled_tasks`, `task_executions`, `webhooks`, `ssl_certificates`, `system_settings`, `audit_logs` **уже созданы в БД**.
- `internal/app/app.go` и `internal/app/lifecycle.go` — зарезервированная фаза `PhaseScheduler` для подключения планировщика задач.
- `internal/httpclient/client.go` — точка подключения Custom SSL TrustStore и Outbound HTTP Proxy.
- `internal/repository/bridge.go` — точка подключения проверки `Routing Rules` для proxy-репозиториев и `Content Selectors` в RBAC.

---

## 2. Ключевые зафиксированные решения (не нарушать!)

1. **Без групповых репозиториев (`group`):** только **`hosted`** и **`proxy`**.
2. **БД:** только **PostgreSQL 16+** (`pgx/v5` + `goose`), без SQLite.
3. **Хранение в v1:** только **`FileBlobStore`**; `S3BlobStore` запланирован на **Фазу 5 (v2)**.
4. **Форматы v1 (все 6 готовы):** `raw`, `apt`, `rpm`, `pypi`, `npm`, `oci` (Docker + Helm OCI). Форматы v2 (`maven2`, `helm` classic, `nuget`) + **OpenLDAP** — **Фаза 5 (v2)**.
5. **Поставка prod:** единый статический бинарник `bin/artifact-registry` (`CGO_ENABLED=0`) со встроенным React 19 SPA (`//go:embed`) + `systemd`.
6. **Frontend:** **React 19 + TS + Vite 6 + Tailwind CSS v4**, **русский язык (RU)**, **сине-бежевая палитра**.
7. **Правило ведения проекта:** после каждой фазы — unit (`-race`) + build + E2E, обновление `docs/ROADMAP.md` и **локальный `git commit`** (без push).

---

## 3. Среда разработки на хосте (Kali Linux 2026.3)

- **Go:** `1.27.4` (`/home/nmv/.local/bin/go`)
- **Node.js / npm:** `v22.23.5` / `10.9.9` (`/home/nmv/.local/node/bin`)
- **PostgreSQL:** локальный `PostgreSQL 18` (`/usr/lib/postgresql/18/bin`) + `deploy/dev/docker-compose.yml` (`PostgreSQL 16 + MinIO`).
- **Docker / Compose:** `Docker 28.5.2` + `Docker Compose v2.40.3` (без `sudo`).
- **Локальные данные пользователя:** `.pgdata-dev` и `./data/` содержат локальную БД пользователя (пароль `admin` = `12345678`). Автотесты обязаны использовать временные каталоги `/tmp/ar-...` и изолированные порты/БД.

---

## 4. Точка старта в новой сессии — Фаза 4 (Релиз v1.0)

1. `internal/selector/` — парсер CSEL → AST → безопасный параметризованный PostgreSQL `WHERE` + `/api/v1/content-selectors` (+ `/preview`).
2. `internal/repository/routing/` — Routing Rules (`ALLOW`/`BLOCK` RE2) в `HTTPBridge` + `/api/v1/routing-rules` (+ `/preview`).
3. `internal/cleanup/` — Cleanup Policies (возраст, lastDownloaded, prerelease, regex, retain) + `/api/v1/cleanup-policies` (+ `/preview`, `/dry-run` CSV).
4. `internal/scheduler/` — `robfig/cron/v3` + PG advisory locks + 10 встроенных задач v1 + SSE live-логи + `/api/v1/tasks/*`.
5. `internal/ssl/`, `internal/email/`, `internal/webhook/`, `internal/support/` — Custom SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks (HMAC-SHA256), Audit Log API/UI, Support ZIP, live Log Viewer + динамический `slog`.
6. Frontend UI для всех разделов Фазы 4 + unit `-race` + E2E + обновление `ROADMAP.md` и локальный коммит **v1.0**.
