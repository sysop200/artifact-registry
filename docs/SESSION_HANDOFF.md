# Срез состояния разработки (Session Handoff) — Artifact Registry

> **Дата среза:** 2026-11-27  
> **Проект:** `/home/nmv/Project/artifact-registry` (модуль `artifact-registry`, Go `1.27.4`, лицензия MIT)  
> **Git:** ветка `main`, remote `origin → https://git.cisec.ru/admin/artifact-registry.git` (локальные коммиты, без push)  
> **Текущая точка:** **Фаза 2 полностью завершена и проверена (unit `-race` + live PostgreSQL E2E `curl`/`dpkg-deb`/`rpmbuild`/`gpg --verify` + бинарник 20 МБ). Готовы к немедленному старту Фазы 3.**

---

## 1. Какие файлы перечитать в новой сессии (обязательный минимум)

Чтобы полностью восстановить контекст за 1 ход, прочитайте из каталога `/home/nmv/Project/artifact-registry`:

1. **[docs/SESSION_HANDOFF.md](SESSION_HANDOFF.md)** *(этот файл)* — краткий срез состояния, окружения, решений и точки входа в Фазу 3.
2. **[docs/ROADMAP.md](ROADMAP.md)** — живая дорожная карта с журналом выполненных фаз (Фаза 0, 1, 2) и детальным чек-листом **Фазы 3**.
3. **[docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md)** — согласованное ТЗ (Редакция v2.0).

Ключевые точки интеграции кода для Фазы 3:
- `internal/repository/plugin.go` и `internal/formats/registry.go` — единый интерфейс `FormatPlugin` и реестр плагинов (сейчас зарегистрированы `raw`, `apt`, `rpm`).
- `internal/repository/content.go` и `internal/repository/proxy.go` — `ContentService` и `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block, `ProxyFetchOptions.Transform` для переписывания ссылок PyPI/npm).
- `internal/blobstore/blobstore.go` и `internal/blobstore/file/file.go` — готовый `ChunkedUploader` для OCI chunked blob uploads (`POST`/`PATCH`/`PUT`).
- `internal/api/server.go` и `internal/api/repositories.go` — роутер `chi` + `huma/v2` (`/v2` уже зарезервирован свободным от SPA fallback для OCI Registry v2!).
- `internal/app/app.go` — 9-фазный `LifecycleManager` (`PhaseRepositories` инициализирует все плагины, `ProxyEngine`, `BrowseService`, `SearchService`).

---

## 2. Ключевые зафиксированные решения (не нарушать!)

1. **Без групповых репозиториев (`group`):** поддерживаются только **`hosted`** и **`proxy`**.
2. **БД:** только **PostgreSQL 16+** (`pgx/v5` + `goose`), без SQLite.
3. **Хранение в v1:** только **`FileBlobStore`** (локальная ФС) за интерфейсом `blobstore.BlobStore`; `S3BlobStore` перенесён в **Фазу 5 (v2)**.
4. **Приоритет форматов v1 (6 форматов):**
   - **Фаза 2 (выполнено):** `raw`, `apt` (с GPG `InRelease`/`Release.gpg`), `rpm` (с `repodata` + GPG `repomd.xml.asc`).
   - **Фаза 3 (следующая):** `pypi`, `npm`, единый **`docker / oci`** (`oci` — Path-routing `<host>:8081/<repo>/<image>:<tag>` по умолчанию + опциональный выделенный порт; для `oci`-репозиториев имена строго в нижнем регистре).
   - **Фаза 5 (v2):** `maven2`, `helm` (classic `index.yaml`), `nuget` + **OpenLDAP / LDAPv3** + **`S3BlobStore`**.
5. **Поставка prod:** единый статический бинарник `bin/artifact-registry` (`CGO_ENABLED=0`) со встроенным SPA (`//go:embed`) + `systemd` (без обязательного Docker в prod).
6. **Frontend:** **React 19 + TypeScript + Vite 6 + Tailwind CSS v4**, **русский язык (RU)**, **сине-бежевая палитра** (светлая `#F7F3EC` + синий сайдбар `#1B365D` / тёмная `#0E1A2B`).
7. **Правило ведения проекта:** после завершения каждой фазы — проверка работоспособности (unit `-race` + build + E2E), обновление `docs/ROADMAP.md` и **локальный `git commit`** (без push, если пользователь отдельно не просил).

---

## 3. Среда разработки на хосте (Kali Linux 2026.3)

- **Go:** `1.27.4` (`/home/nmv/.local/bin/go`)
- **Node.js / npm:** `v22.23.5` / `10.9.9` (`/home/nmv/.local/node/bin`, симлинки в `/home/nmv/.local/bin`)
- **PostgreSQL:** локальный `PostgreSQL 18` (`/usr/lib/postgresql/18/bin`, `make dev-pg-start` без `sudo`) **+** `deploy/dev/docker-compose.yml` (`PostgreSQL 16 + MinIO`).
- **Docker / Compose:** `Docker 28.5.2` + `Docker Compose v2.40.3`, доступ без `sudo` проверен и работает.
- **Утилиты для E2E:** `curl`, `dpkg-deb`, `apt-get`, `rpm`, `rpmbuild`, `gpg`, `python3`, `pip`, `twine 7.0.0`, `npm`, `docker`, `psql`.
- **Локальные данные пользователя:** `.pgdata-dev` и `./data/` содержат локальную БД пользователя (пароль `admin` = `12345678`). Автотесты обязаны использовать временные каталоги `/tmp/ar-...` и изолированные порты/БД.

---

## 4. Точка старта в новой сессии — Фаза 3

Начинаем сразу с **Фазы 3** по чек-листу из [docs/ROADMAP.md](ROADMAP.md):
1. `internal/formats/pypi/` — PEP 503/691 Simple API, `twine` upload, `.whl`/`.tar.gz` парсер, proxy с перезаписью URL.
2. `internal/formats/npm/` — packument JSON, `@scope/pkg`, tarballs, dist-tags, `npm login`/`publish`/`unpublish`, proxy с перезаписью `dist.tarball`.
3. `internal/formats/oci/` + `/v2/*` OCI Bridge — Docker v2 + OCI Distribution v1.1 + OCI Artifacts / Helm OCI / `referrers`, Path-routing + опциональные порты на репозиторий, chunked uploads (`ChunkedUploader`), `/v2/token` Bearer Auth, proxy Docker Hub/GHCR.
4. Расширение UI (`Repositories`, `Upload`, `Search`, `Browse`, сниппеты) + unit `-race` + E2E (`pip`/`twine`, `npm`, `docker`) + обновление `docs/ROADMAP.md` и локальный коммит Фазы 3.
