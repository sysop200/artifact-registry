# Дорожная карта разработки (Roadmap) — Artifact Registry

> **Текущий статус:** **Фаза 2 завершена и проверена (unit `-race` + live PostgreSQL E2E `curl`/`dpkg-deb`/`rpmbuild`/`gpg --verify` + единый бинарник 20 МБ с React SPA).**  
> **Следующая фаза:** **Фаза 3 — Приоритетные форматы `pypi`, `npm` и единый `docker / oci`**  
> **Техническое задание:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0)  
> **Целевой стек:** Go 1.27+, PostgreSQL 16+, `chi`, `huma/v2` (OpenAPI 3.1), `pgx/v5` + `goose`, `FileBlobStore`, React 19 + TS + Vite 6 + Tailwind v4 (`//go:embed`, сине-бежевая палитра, RU)

---

## Обзор стадий реализации

| Фаза | Область | Статус | Ключевой результат |
|---|---|---|---|
| **Фаза 0** | Аудит, очистка репозитория, перенос ТЗ и планирование | ✅ Завершена | Старый несоответствующий прототип очищен (`.git` сохранён), перенесено ТЗ v2.0, создан `ROADMAP.md`, `LICENSE` (MIT), `.gitignore`. |
| **Фаза 1** | Фундамент Backend, БД, `FileBlobStore`, Local Security и каркас Frontend SPA | ✅ Завершена | Собран единый статический бинарник `bin/artifact-registry` с React 19 SPA, миграциями `goose`, `FileBlobStore`, RBAC/JWT/PAT/CSRF/Onboarding, OpenAPI 3.1, Prometheus, SSE. Пройдены `go test -race` и live E2E с PostgreSQL. |
| **Фаза 2** | Движок `Hosted`/`Proxy`, форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search | ✅ Завершена | Единый `format.Plugin`, `Manager`, `ContentService`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block, Anti-SSRF), `raw`, `apt` (`.deb` + GPG `InRelease`/`Release.gpg`), `rpm` (`.rpm` + `repodata` + GPG `repomd.xml.asc`), `BrowseNode`, PostgreSQL FTS + UI (`Repositories`, `Browse`, `Search`, `Upload`). |
| **Фаза 3** | Приоритетные форматы `pypi`, `npm`, единый `docker / oci` | 🟡 Запланирована (следующая) | Работа `pip`/`twine`, `npm`, `docker`/`podman`/`helm oci://` (Path-routing + опциональные порты, chunked uploads, Bearer Auth `/v2/token`). |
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
- [x] **Верификация Фазы 1:** `go test -race ./...` (PASS), `npm run build` (125 КБ gzip JS, 0 ошибок TS), `make build-backend` (17 МБ `CGO_ENABLED=0`), live PostgreSQL E2E smoke test.

### ✅ Фаза 2 — Ядро репозиториев (`hosted`/`proxy`), форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search (Завершена)
- [x] **Ядро репозиториев и HTTP Bridge (`internal/repository`, `internal/formats`, `internal/mime`):**
  - Единый интерфейс `format.Plugin` / `repository.FormatPlugin` и реестр `internal/formats/registry.go`.
  - `repository.Manager`: CRUD `hosted`/`proxy` репозиториев, валидация имён (включая строгий lowercase для `oci`), `WritePolicy` (`ALLOW`/`ALLOW_ONCE`/`DENY`/`READ_ONLY`), `cache_token`, шифрование паролей proxy и приватных GPG-ключей в таблице `secrets` (`AES-256-GCM`), `format_kv`.
  - `repository.ContentService`: транзакционное сохранение/чтение/удаление `components`, `assets`, `asset_blobs`, строгая проверка MIME по magic bytes, мягкое удаление перезаписанных/удалённых блобов, асинхронный батчинг `last_downloaded`.
  - `repository.HTTPBridge` (`/repository/{repoName}/{path...}`): path-нормализация, защита от path traversal, `CSP: sandbox`, RBAC `ar:repository-view:<format>:<repo>:<action>`, проверки `online`/Freeze, `ETag`/`Last-Modified` (`304`/`412`), `Range` (`206 Partial Content`), диагностика `?describe=json`.
- [x] **Proxy Engine и Anti-SSRF (`internal/httpclient`, `internal/repository/proxy.go`):**
  - `httpclient.Client` с `DialContext` **Anti-SSRF** (безусловная блокировка `169.254.169.254` / cloud metadata + блокировка приватных/loopback подсетей с настраиваемым CIDR whitelist).
  - `ProxyEngine`: `singleflight.Group`, двухуровневый TTL (`content_max_age_minutes` / `metadata_max_age_minutes`, `-1` = бесконечно), условный upstream fetch (`304 Not Modified`), Negative Cache на базе `maypok86/otter`, Auto-Block с экспоненциальным backoff (40 с – 1 ч) + graceful fallback на stale-кэш, ручной `invalidate-cache`.
- [x] **Форматы Волны №1 (`raw`, `apt`, `rpm`) + OpenPGP (`internal/gpg`):**
  - `raw` (`hosted`/`proxy`): произвольные пути, `Content-Disposition` (`INLINE`/`ATTACHMENT`), редирект `/` → `/index.html`, upload через `PUT` и REST/UI.
  - `apt` (`hosted`/`proxy`): чистый Go-парсер `.deb` (`ar` + `control.tar.{,gz,xz,zst}`), размещение в `pool/...`, кэш control-секций в `format_kv`, генерация `Packages{,.gz,.bz2}`, `Release`, GPG-подпись `Release.gpg` и `InRelease` (`gopenpgp/v3`, RFC 4880), автогенерация или загрузка своего ключа, экспорт `GET /api/v1/repositories/{name}/gpg-key`.
  - `rpm` (`hosted`/`proxy`): чистый Go-парсер бинарного заголовка `.rpm`, кэш XML-фрагментов в `format_kv`, глубина `repodata_depth` (0..5), генерация `repodata/{repomd.xml,primary.xml.gz,filelists.xml.gz,other.xml.gz}` + GPG-подпись `repomd.xml.asc`.
- [x] **`BrowseNode`, PostgreSQL FTS Search, REST API и Frontend SPA:**
  - Асинхронный генератор дерева `BrowseService` (`browse_nodes`) + `GET /api/v1/repositories/{name}/browse`.
  - Сервис поиска `internal/search` (`TSVECTOR` + `pg_trgm`) с RBAC-фильтрацией в SQL + `/api/v1/search`, `/api/v1/search/assets`, `/api/v1/search/assets/download`.
  - REST API `/api/v1/formats`, `/api/v1/repositories/*`, `/api/v1/components/*`, `/api/v1/assets/*`.
  - Frontend SPA: экраны **`Repositories`** (создание/редактирование `hosted`/`proxy`, GPG-ключ, Invalidate Cache, Rebuild Index, сниппеты), **`Browse`** (ленивое дерево + карточка ассета с хэшами, скачиванием, удалением и сниппетами), **`Search`** (компоненты/ассеты, фильтры по формату, репозиторию, версии, SHA-256) и **`Upload`** (`raw`, `apt`, `rpm`).
- [x] **Верификация Фазы 2:** `go test -race -count=1 ./...` (PASS по всем пакетам), `tsc` + `vite build` (136 КБ gzip JS, 0 ошибок), статический бинарник `bin/artifact-registry` (20 МБ, `CGO_ENABLED=0`), live PostgreSQL E2E (`raw` hosted/proxy + Range/304/ALLOW_ONCE/Anti-SSRF, сборка `.deb` через `dpkg-deb` + проверка `Release.gpg`/`InRelease` через реальный `gpg --verify`, сборка `.rpm` через `rpmbuild` + проверка `repomd.xml.asc` через реальный `gpg --verify`, `BrowseNode` и Search).

---

## 🟡 План следующей фазы: Фаза 3 — Приоритетные форматы `pypi`, `npm` и единый `docker / oci`

### 3.1 Формат `pypi` (`internal/formats/pypi`)
- [ ] Парсер `.whl` (ZIP → `*.dist-info/METADATA`) и `.tar.gz`/`.zip` (`PKG-INFO`) на чистом Go, нормализация имён PEP 503.
- [ ] `hosted`: PEP 503 HTML Simple API (`/simple/{name}/`), PEP 691 JSON Simple API (`Accept: application/vnd.pypi.simple.v1+json`), загрузка через `twine` (`POST /` multipart `:action=file_upload`, проверка `sha256_digest`), скачивание пакетов `/packages/...`.
- [ ] `proxy`: проксирование `pypi.org` (или совместимого upstream) с переписыванием ссылок Simple API на локальный URL прокси.

### 3.2 Формат `npm` (`internal/formats/npm`)
- [ ] Поддержка обычных и scoped-пакетов (`@scope/pkg` и `@scope%2fpkg`), packument JSON (`GET /<pkg>`), dist-tags (`GET/PUT/DELETE /-/package/<pkg>/dist-tags`), скачивание tarball (`GET /<pkg>/-/<tarball>.tgz`).
- [ ] `hosted`: публикация `PUT /<pkg>` (извлечение base64 `_attachments` в BlobStore, проверка `shasum`/`integrity` SRI), unpublish (`DELETE`), `npm login` (`PUT /-/user/org.couchdb.user:<name>` → PAT/Bearer), `/-/v1/search`, `/-/ping`.
- [ ] `proxy`: проксирование `registry.npmjs.org` с перезаписью `dist.tarball` URL на локальный адрес прокси.

### 3.3 Единый формат `docker / oci` (`internal/formats/oci` + `/v2/*` OCI Bridge)
- [ ] Поддержка Docker Manifest v2 Schema 2, Manifest List, OCI Image Manifest v1, OCI Image Index v1, OCI Artifacts (Helm OCI, Cosign, SBOM — `artifactType` + `referrers` API).
- [ ] Маршрутизация **Вариант 1**: Path-routing на основном порту (`<host>:8081/<repo>/<image>:<tag>`) по умолчанию + опциональный выделенный HTTP/HTTPS порт на репозиторий (`httpPort` / `httpsPort`).
- [ ] Эндпоинты `/v2/`, `/v2/<name>/manifests/<ref>`, `/v2/<name>/blobs/<digest>`, chunked uploads (`POST`/`PATCH`/`PUT` поверх `blobstore.ChunkedUploader` + cross-repo mount `?mount=&from=`), `/v2/<name>/tags/list`, `/v2/_catalog`, `/v2/<name>/referrers/<digest>`.
- [ ] Docker/OCI Bearer Auth challenge + `GET /v2/token` (обмен Basic Auth / PAT на scoped JWT).
- [ ] `proxy`: проксирование Docker Hub (`registry-1.docker.io` + `auth.docker.io` + `library/`), GHCR, Quay и корпоративных реестров.

### 3.4 UI, тесты и завершение Фазы 3
- [ ] Расширение UI (`Repositories`, `Upload`, `Search`, `Browse`, сниппеты `pip`/`twine`/`npm`/`docker`/`podman`/`helm oci://`) для всех 6 форматов v1.
- [ ] Unit (`-race`) + протокольные E2E-тесты (`pip`/`twine`, `npm`, `docker`/`podman`) + обновление `docs/ROADMAP.md` и локальный коммит Фазы 3.
