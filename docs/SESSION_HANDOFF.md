# Срез состояния разработки (Session Handoff) — Artifact Registry

> **Дата среза:** 2026-11-27  
> **Проект:** `/home/nmv/Project/artifact-registry` (модуль `artifact-registry`, Go `1.27.4`, лицензия MIT)  
> **Git:** ветка `main`, remote `origin → https://git.cisec.ru/admin/artifact-registry.git` (локальные коммиты, без push)  
> **Текущая точка:** **Фаза 1 полностью завершена, проверена и закоммичена (`1f14529`). Готовы к немедленному старту Фазы 2.**

---

## 1. Какие файлы перечитать в новой сессии (обязательный минимум)

Чтобы полностью восстановить контекст за 1 ход, прочитайте в новой сессии из каталога `/home/nmv/Project/artifact-registry`:

1. **[docs/SESSION_HANDOFF.md](SESSION_HANDOFF.md)** *(этот файл)* — краткий срез состояния, окружения, решений и точки входа в Фазу 2.
2. **[docs/ROADMAP.md](ROADMAP.md)** — живая дорожная карта с журналом выполненных фаз (Фаза 0, Фаза 1) и детальным чек-листом **Фазы 2**.
3. **[docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md)** — согласованное ТЗ (Редакция v2.0).

При необходимости быстро сверить ключевые точки интеграции кода:
- `internal/app/app.go` и `internal/app/lifecycle.go` — 9-фазный `LifecycleManager` (фазы `PhaseRepositories` и `PhaseScheduler` уже зарезервированы под Фазы 2 и 4).
- `internal/api/server.go` — роутер `chi` + `huma/v2` OpenAPI 3.1 + SSE + SPA fallback (уже оставляет `/repository/` и `/v2` свободными для HTTP Bridge и OCI).
- `internal/database/migrations/00002_repositories.sql` — таблицы `routing_rules`, `repositories`, `components`, `asset_blobs`, `assets`, `browse_nodes`, `search_index`, `format_kv` **уже созданы в БД!**
- `internal/blobstore/blobstore.go` и `internal/blobstore/manager.go` — готовый `FileBlobStore` + `Manager`.
- `internal/security/service.go` и `internal/security/rbac.go` — готовый RBAC (`ar:repository-view:<format>:<repo>:<action>`, `ar:repository-admin:<format>:<repo>:<action>`), `SecretBox` (`AES-256-GCM`) для хранения приватных GPG-ключей и паролей proxy-upstream.
- `web/src/App.tsx` и `web/src/components/Layout.tsx` — каркас React 19 SPA с заглушками `PhasePlaceholder` для `/admin/repositories`, `/browse`, `/search`, `/upload`.

---

## 2. Ключевые зафиксированные решения (не нарушать!)

1. **Без групповых репозиториев (`group`):** поддерживаются только **`hosted`** и **`proxy`**.
2. **БД:** только **PostgreSQL 16+** (`pgx/v5` + `goose`), без SQLite.
3. **Хранение в v1:** только **`FileBlobStore`** (локальная ФС) за интерфейсом `blobstore.BlobStore`; `S3BlobStore` перенесён в **Фазу 5 (v2)**.
4. **Приоритет форматов v1 (6 форматов):**
   - **Фаза 2 (сейчас):** `raw`, `apt` (с GPG `InRelease`/`Release.gpg`), `rpm` (с `repodata` + GPG `repomd.xml.asc`).
   - **Фаза 3 (далее):** `pypi`, `npm`, единый **`docker / oci`** (`oci` — Path-routing `<host>:8081/<repo>/<image>:<tag>` по умолчанию + опциональный выделенный порт; для `oci`-репозиториев имена строго в нижнем регистре).
   - **Фаза 5 (v2):** `maven2`, `helm` (classic `index.yaml`), `nuget` + **OpenLDAP / LDAPv3** + **`S3BlobStore`**.
5. **Поставка prod:** единый статический бинарник `bin/artifact-registry` (`CGO_ENABLED=0`) со встроенным SPA (`//go:embed`) + `systemd` (без обязательного Docker в prod).
6. **Frontend:** **React 19 + TypeScript + Vite 6 + Tailwind CSS v4**, **русский язык (RU)**, **сине-бежевая палитра** (светлая бежево-кремовая тема `#F7F3EC` с глубоким синим сайдбаром `#1B365D` + тёмная синяя тема `#0E1A2B`). Заказчик проверил и одобрил визуальный стиль.
7. **Правило ведения проекта:** после завершения каждой фазы — проверка работоспособности (unit `-race` + build + E2E), обновление `docs/ROADMAP.md` и **локальный `git commit`** (без push, если пользователь отдельно не просил).

---

## 3. Среда разработки на хосте (Kali Linux 2026.3)

- **Go:** `1.27.4` (`/home/nmv/.local/bin/go`)
- **Node.js / npm:** `v22.23.5` / `10.9.9` (`/home/nmv/.local/bin/node`, установлено в `~/.local/node`)
- **PostgreSQL:** локальный `PostgreSQL 18` (`/usr/lib/postgresql/18/bin`, запуск через `make dev-pg-start` без `sudo`) **+** `deploy/dev/docker-compose.yml` (`PostgreSQL 16 + MinIO`).
- **Docker / Compose:** `Docker 28.5.2` + `Docker Compose v2.40.3`, `docker.service` активен, `nmv` в группе `docker` (после перелогина доступен без `sudo`).
- **Утилиты для E2E:** `curl`, `dpkg-deb`, `apt-get`, `rpm`, `rpmbuild`, `gpg`, `python3`, `pip`, `twine 7.0.0`, `psql`.
- **Git:** `Nekhoroshev Mikhail <sysop200@bk.ru>`.
- **Локальные данные пользователя:** заказчик уже запустил локальный экземпляр и прошёл Onboarding с паролем `admin` = `12345678` (в `.pgdata-dev` и `./data/`). Автотесты должны использовать временные каталоги `/tmp/ar-...` и отдельные тестовые БД/схемы, чтобы не затирать локальные данные пользователя.

---

## 4. Точка старта в новой сессии — Фаза 2

Начинаем сразу с **Фазы 2** по чек-листу из [docs/ROADMAP.md](ROADMAP.md):
1. `internal/formats/plugin.go` + `registry.go` — единый интерфейс `format.Plugin` для всех форматов v1/v2.
2. `internal/httpclient/` — outbound HTTP-клиент с `DialContext` **Anti-SSRF** (безусловная блокировка `169.254.169.254` + приватные сети).
3. `internal/repository/` — `Manager` (CRUD `hosted`/`proxy`), `ContentService` (`components`/`assets`/`asset_blobs`), `ProxyEngine` (`singleflight`, двухуровневый TTL, `304`, Negative Cache, Auto-Block + stale fallback), `BrowseNode` генератор, HTTP Bridge `/repository/{repo}/{path...}`.
4. `internal/formats/{raw,apt,rpm}` — полная реализация `hosted`/`proxy` + чистый Go-парсинг `.deb`/`.rpm` + GPG-подпись (`gopenpgp`) + экспорт публичного GPG-ключа.
5. `internal/search/` — PostgreSQL FTS (`TSVECTOR` + `pg_trgm`) с RBAC-фильтрацией.
6. REST API `/api/v1/repositories`, `/api/v1/components`, `/api/v1/assets`, `/api/v1/search*` + Frontend экраны `Repositories`, `Browse`, `Search`, `Upload`.
7. Проверка unit (`-race`) + E2E (`curl`, `dpkg-deb`, `apt`, `rpmbuild`, `gpg --verify`) + обновление `docs/ROADMAP.md` + локальный коммит Фазы 2.
