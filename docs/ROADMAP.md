# Дорожная карта разработки (Roadmap) — Artifact Registry

> **Текущий статус:** **Релиз `v1.1.10-2` (11 форматов: `raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`, `maven2`, `helm` classic, `nuget` v3, `go` `GOPROXY` и `cargo` Sparse Registry; `409` на дубль PAT, `DEBUG` для `404` на `GET /repository/*`, `final_url`/`502` при ошибках/редиректах upstream, проверка доступности контента upstream из Web UI/API, `favicon` и заголовок «Портал корпоративного репозитория») реализован, прошёл Security Gate и проверен на лабораторном стенде (`172.31.6.8` ↔ `172.31.6.9`).**  
> **Ближайший план:** **Завершение приёмочного тестирования на лабораторном стенде (`172.31.6.8` ↔ `172.31.6.9` / `172.31.6.10`) по [docs/PREPROD_TESTING_PLAN.md](PREPROD_TESTING_PLAN.md), проверка на prod и продолжение Фазы 5 (`v2.0`).**  
> **Следующая крупная фаза (`v2.0`):** **Фаза 5 — OpenLDAP / LDAPv3 Realm (+ ролевая фильтрация SSE), `S3BlobStore`, кластерный HA, Air-Gap Transfer и документация `manuals/`** *(форматы `maven2`, `helm`, `nuget` уже реализованы в `v1.1.9`; Docker-образ для ZimaOS перенесён в бэклог до реализации основного функционала).*  
> **Техническое задание:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0)  
> **Целевой стек:** Go 1.27+, PostgreSQL 16+, `chi`, `huma/v2` (OpenAPI 3.1), `pgx/v5` + `goose`, `FileBlobStore`, React 19 + TS + Vite 6 + Tailwind v4 (`//go:embed`, сине-бежевая палитра, RU)

---

## Обзор стадий реализации

| Фаза | Область | Статус | Ключевой результат |
|---|---|---|---|
| **Фаза 0** | Аудит, очистка репозитория, перенос ТЗ и планирование | ✅ Завершена | Старый прототип очищен (`.git` сохранён), перенесено ТЗ v2.0, создан `ROADMAP.md`, `LICENSE` (`EPL-2.0`), `.gitignore`. |
| **Фаза 1** | Фундамент Backend, БД, `FileBlobStore`, Local Security и каркас Frontend SPA | ✅ Завершена | Единый статический бинарник со встроенным React 19 SPA, миграциями `goose`, `FileBlobStore`, RBAC/JWT/PAT/CSRF/Onboarding, OpenAPI 3.1, Prometheus, SSE. |
| **Фаза 2** | Движок `Hosted`/`Proxy`, форматы `raw`, `apt`, `rpm`, `BrowseNode` и Search | ✅ Завершена | Единый `format.Plugin`, `ProxyEngine` (`singleflight`, TTL, `304`, `otter` Negative Cache, Auto-Block, Anti-SSRF), `raw`, `apt` (GPG), `rpm` (GPG), `BrowseNode`, PostgreSQL FTS + UI (`Repositories`, `Browse`, `Search`, `Upload`). |
| **Фаза 3** | Приоритетные форматы `pypi`, `npm`, единый `docker / oci` | ✅ Завершена | Все 6 форматов v1 готовы: `pypi` (PEP 503/691 + `twine` + proxy), `npm` (`@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`, proxy), единый `docker / oci` (Path-routing + выделенные порты, chunked uploads, `/v2/token` Bearer Auth, OCI Artifacts / `referrers`, Docker Hub/GHCR proxy). |
| **Фаза 4** | Политики, Планировщик и Эксплуатация (**Релиз v1.0.0**) | ✅ Завершена | CSEL Content Selectors, Routing Rules (`ALLOW`/`BLOCK`), Cleanup Policies (+ Preview & CSV Dry-Run), Cron Scheduler + встроенные задачи + SSE live-логи, SSL TrustStore, Outbound HTTP Proxy, SMTP, Webhooks (HMAC-SHA256), Audit Log UI, Support ZIP, Log Viewer + динамический `slog`. |
| **Фаза 4.5** | **Mirroring репозиториев ОС (`rpm`, `apt`) — `v1.1.0`..`v1.1.8-8`** | ✅ Завершена | Самостоятельный тип `mirroring` (только чтение для клиентов), режимы `upstream_verbatim` и `re_sign`, переключатель `prune`, Dry-Run, SSE live-прогресс, задача `repository.mirror-sync` (итого 11 встроенных задач), пакеты `.deb`/`.rpm`, SSL TrustStore с цепочкой CA и проверкой TLS, автономный `/api/docs`, редактирование квот `BlobStore`, security hardening, цикл аудита/рефакторинга `1.1.8-1`..`1.1.8-6` и хотфиксы SSE `1.1.8-7`/`1.1.8-8`. |
| **Этап 5.4 (`v1.1.9`–`v1.1.10-2`)** | **Форматы `maven2`, `helm` (classic), `nuget` v3, `go`, `cargo` + диагностика upstream** | ✅ Завершена | `maven2` (GAV/SNAPSHOT, `pom.xml`, `maven-metadata.xml`, checksum sidecars, `maven.rebuild-metadata`, `maven.remove-snapshots`), `helm` classic (`Chart.yaml`, `index.yaml`, ChartMuseum API, `helm.rebuild-index`), `nuget` v3 (Service Index, FlatContainer, Registration, Search, Push/Delete, `X-NuGet-ApiKey`, `.nuspec`), `go` (`GOPROXY`, case-encoding, `go.rebuild-index`), `cargo` (Sparse HTTP Registry, `yank`/`unyank`, `Authorization: ar_pat_...`, `cargo.rebuild-index`), патчи `1.1.10-1` (`409` на дубль PAT, `DEBUG` для `404` на `GET/HEAD /repository/*`) и `1.1.10-2` (`final_url` + `502` при `302 → 403` CDN, реальная проверка контента upstream по всем 11 форматам + UI, `favicon` и title «Портал корпоративного репозитория»). |
| **Фаза 5** | Расширения версии **v2.0** + **Air-Gap Transfer** | 🟡 Бэклог v2 | OpenLDAP / LDAPv3 Realm (+ ролевая фильтрация SSE), `S3BlobStore` (MinIO/AWS/Ceph/Yandex OS), кластерный HA (`LISTEN/NOTIFY`), **а также Air-Gap Transfer (перенос ПО и обновлений репозиториев в закрытые контура)**. |
| **Бэклог (после основного функционала)** | **Контейнеризация и деплой на локальный сервер `ZimaOS`** | 🟡 Бэклог | Production `Dockerfile` (non-root, `HEALTHCHECK`), конфигурирование через `AR_*` ENV и `deploy/zimaos/docker-compose.yml` + автопубликация образа в CI (перенесено из ближайшего плана до реализации основного функционала). |
| **Фаза 6** | **Supply Chain Security & Dependency Firewall** | 🟡 Бэклог v3 | Превентивный `Security Gate` на пути запроса (`Audit` / `Block 403` / мягкая фильтрация версий), база угроз (`OSV`/`NVD`/`БДУ ФСТЭК`/`EPSS`/`OpenSSF` + Air-Gap фиды), защита от `Dependency Confusion` и `Typosquatting`, проверка install-скриптов/лицензий/секретов и слоёв OCI, учёт сборок CI, экспорт SBOM и перепроверка при обновлении фида ([ADR-001](adr/ADR-001-dependency-firewall.md)). |

---

## Журнал выполненных фаз (Релиз v1.0.0 → v1.1.0)

### ✅ Фаза 0 — Подготовка и инициализация (Завершена)
- [x] Аудит и очистка прототипа, перенос согласованного ТЗ (`docs/TECHNICAL_SPEC_GO.md`), `LICENSE` (`EPL-2.0`), `.gitignore`.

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
- [x] **Планировщик задач (`internal/scheduler`):** `robfig/cron/v3` + PostgreSQL advisory locks (`pg_try_advisory_lock`), расписания `manual`/`once`/`interval`/`cron`, отмена (`context.CancelFunc`), история `task_executions`, per-task лог-файлы + live-стрим по SSE, 10 встроенных задач в `tasks_v1.go` (`blobstore.compact`, `blobstore.recalculate`, `blobstore.cleanup-unused`, `repository.cleanup`, `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `oci.gc-unreferenced-blobs`, `logs.cleanup`) + 11-я задача `repository.mirror-sync` (добавлена в Фазе 4.5).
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

## ✅ Фаза 4.5 (`v1.1.0`) — Mirroring репозиториев ОС (`rpm`, `apt`) (Завершена)

- [x] Миграция `00005_mirroring.sql` (`type = 'mirroring'`, таблица `mirror_sync_runs`).
- [x] Ядро синхронизации `internal/mirror/` (lock по репозиторию, отмена `context.CancelFunc`, пул воркеров `concurrency`, ограничение скорости МБ/с, retry, верификация SHA-256, контроль свободного места и квот `BlobStore`, оценка объёма **Dry-Run**, SSE live-прогресс).
- [x] Драйверы `rpm` (`repomd.xml` + потоковый `primary.xml`) и `apt` (`InRelease`/`Release` + потоковый `Packages`): оба режима подписи (`upstream_verbatim` 1-в-1 и `re_sign` с локальной переподписью GPG), переключатель `prune`, фильтры (архитектуры, компоненты, исключение `debuginfo`/`dbgsym`/`src.rpm`, regex, `keep_last_n_versions`).
- [x] REST API (`/mirror/dry-run`, `/mirror/sync`, `/mirror/stop`, `/mirror/runs`), Cron-задача `repository.mirror-sync`, Web UI (мастер создания/редактирования `mirroring`, Dry-Run, Синхронизировать/Стоп, live прогресс-бар и история запусков, OS-сниппеты в `Browse`). Пройдены `go test -race` (все 14 пакетов) и live PostgreSQL E2E (RPM & APT `re_sign` + `upstream_verbatim` + Dry-Run + Prune + PUT 403 + incremental re-sync).

---

## 🟡 Бэклог (после реализации основного функционала) — Docker-образ для развёртывания на ZimaOS

- [ ] **Production `Dockerfile`:** лёгкий образ (статический бинарник `CGO_ENABLED=0` со встроенным SPA на базе `alpine` или `debian-slim` с `ca-certificates` и `tzdata`, непривилегированный пользователь `artifact-registry`, `HEALTHCHECK` по `/healthz`, тома `/opt/artifact-registry/data` и `/opt/artifact-registry/logs`).
- [ ] **Стек для локального сервера `ZimaOS` (`deploy/zimaos/`):** готовый `docker-compose.yml` (`artifact-registry` + `postgres:16-alpine`, проброс каталогов в `/DATA/AppData/artifact-registry/`, проброс прокси и портов `8081` + опционально выделенных OCI-портов) и краткая инструкция по импорту/обновлению в ZimaOS.
- [ ] **CI/CD публикация образа:** сборка и публикация Docker-образа (`linux/amd64`) в `.gitea/workflows/release.yml` (Registry / экспорт `.tar` при необходимости).

---

## 🟡 Бэклог следующей версии: Фаза 5 (v2.0)

- [ ] **OpenLDAP / LDAPv3 Realm:** подключение к OpenLDAP / FreeIPA / Active Directory (Simple/StartTLS/LDAPS, маппинг групп на роли, тест соединения и логина в UI), а также **ролевая фильтрация событий SSE (`/api/v1/events/stream`)** на общей шине `EventBus` (ограничение `log.entry`, `task.log` и системных событий по правам RBAC для не-административных пользователей).
- [ ] **`S3BlobStore` (`internal/blobstore/s3`):** AWS S3, MinIO, Ceph RGW, Yandex Object Storage (multipart upload, SSE-S3/KMS, batch `DeleteObjects`) + кластерный HA-режим через PostgreSQL `LISTEN/NOTIFY`.
- [x] **Дополнительные форматы (`v1.1.9`, Этап 5.4):** `maven2` (GAV/SNAPSHOT, `maven-metadata.xml`, `maven.rebuild-metadata`, `maven.remove-snapshots`), `helm` *(классический `index.yaml`; Helm OCI уже работает в v1)*, `nuget` (NuGet v3 Service Index + `X-NuGet-ApiKey` + `.nuspec`).
- [ ] **ToDo — Декомпозиция крупных файлов ядра (по итогам аудита `2026-12-24`):** планово разбить по ответственностям файлы >950 строк без изменения поведения (`internal/security/service.go`, `internal/api/server.go`, `internal/api/operations.go`, `internal/repository/upstream_check.go`, `internal/repository/content.go`, `internal/repository/manager.go`, `internal/mirror/service.go`).
- [ ] **ToDo — Перенос Artifact Registry и обновлений репозиториев в закрытые / Air-Gapped контура предприятий:**
  - **Топология:** внешний узел AR в DMZ (`mirroring` синхронизация с интернетом → проверка ИБ/АВ → экспорт бандла) → перенос через сменные носители (USB/HDD/DVD), буферный шлюз или однонаправленный оптический диод (Data Diode) → изолированный внутренний узел AR без выхода в интернет.
  - **Глобальная изоляция:** параметр `outbound.air_gapped: true` в `config.yaml` (жёсткий программный запрет всех исходящих соединений) + режим автономного `mirroring`-репозитория без `remote_url` (наполняется исключительно импортом).
  - **Транспортный пакет (`.arbundle.tar` + `manifest.json` + GPG `manifest.json.asc`):** потоковый несжатый `.tar` (опционально `.tar.zst`) с content-addressed дедупликацией `blobs/<sha256>`, метаданными, списком удалений (`prune`), опциональной нарезкой на тома (`--split-size`, например `4G`/`20G`) и обязательной проверкой GPG-подписи манифеста и `SHA-256` каждого файла до записи в `FileBlobStore` и БД.
  - **3 режима экспорта:** `FULL` (полный), `DELTA` по дате/прошлому снапшоту `--since` (совместим со строго однонаправленным оптическим диодом), `DELTA` по лёгкому `inventory.json` (~1–2 МБ путей и `SHA-256`, выгружаемому с закрытого узла для точного расчёта недостающих пакетов).
  - **3 способа импорта + контроль:** CLI (`artifact-registry export / import / inventory` для пакетов 10–200 ГБ), серверный каталог обмена (`/var/lib/artifact-registry/transfer/`) в Web UI с кнопкой **Dry-Run проверки** (подпись, новые/дубликаты, свободное место) и live-прогрессом по SSE, браузерная загрузка для небольших дельт; полная запись всех операций в Журнал аудита.
  - **Офлайн-доставка самого ПО (`make release-offline`):** сборка самодостаточного архива (статический бинарник со встроенным SPA и миграциями + `install-artifact-registry.sh` + конфиг + `systemd`-юнит + `SHA256SUMS`).
- [ ] **ToDo — Написание полноценной документации и руководства администратора заново с нуля (на базе скриншотов живого сервера `https://repo.cisec.local` после Фазы 5):**
  - Не дорабатывать старый черновик `manuals/`, а написать сайт документации (`manuals/index.html`, `manuals/styles.css`, `manuals/images/`) **заново с нуля** под актуальный финальный интерфейс.
  - Снять актуальные скриншоты **со всех страниц** и **всех возможных открывающихся окон / форм / модалок** живого сервера `https://repo.cisec.local` (формы создания и редактирования для каждого типа — `hosted`, `proxy`, `mirroring` — и каждого формата, панель `Mirroring` с Dry-Run / прогрессом / историей, модалка лицензии EPL-2.0, предпросмотры `Content Selectors` и `Cleanup Policies`, `BlobStore`, `Upload`, `Search`, `Routing Rules`, `Webhooks`, `Users/Roles/Tokens/Anonymous`, настройки прокси/`SSL`/`SMTP`/`Live Logs`/`Support ZIP`/`Read-Only Freeze`, диалоги подтверждения, а также все новые экраны и окна Фазы 5 — LDAP, S3, новые форматы).
  - Подробно описать в документации **каждую страницу, каждое открывающееся окно и каждое поле** (назначение, допустимые значения, примеры заполнения) и дать пошаговые иллюстрированные сценарии настройки и клиентской проверки для каждого типа и формата репозитория.
  - **Вынесение `BlobStore` на отдельные диски / нестандартные пути (вне `/opt/artifact-registry`):** подробно описать настройку `systemd` drop-in (`override.conf`) с `ReadWritePaths=` (обход ошибки `read-only file system` при `ProtectSystem=strict`) и `RequiresMountsFor=`, выдачу прав `chown` после монтирования, `restorecon` для SELinux и проверку через `systemctl show artifact-registry -p ReadWritePaths -p RequiresMountsFor` (дополнительно в `INSTALLATION.md` и `manuals/`).
  - **Штатная очистка «хвостов» `BlobStore` после удаления репозитория:** подробно расписать двухэтапное удаление (soft-delete + `asset_blobs`), порядок запуска задач в *Система → Задачи* (`blobstore.cleanup-unused` → `blobstore.compact` → `blobstore.recalculate`, настройку Cron и повторный прогон при >5000 блобов), предупреждение о запрете ручного `rm -rf` внутри `content/` и порядок удаления пустого `BlobStore` без ошибки `ErrStoreInUse`.
  - **Ссылка на сайт документации в футере (`AppFooter.tsx`):** после готовности сайта документации (`manuals/`) добавить в футер веб-интерфейса (и экрана входа) кликабельную ссылку на него.

---

## 🟡 Бэклог v3: Фаза 6 — Supply Chain Security & Dependency Firewall (ToDo)

> **Архитектурная заметка:** [docs/adr/ADR-001-dependency-firewall.md](adr/ADR-001-dependency-firewall.md) *(черновик исследования; к детальной архитектурной проработке, выбору состава MVP и проектированию схемы БД вернёмся после завершения Фазы 5).*

- [ ] **Feeder угроз (онлайн и Air-Gap):** агрегация и локальная индексация в PostgreSQL баз `OSV.dev`, `NVD`, `БДУ ФСТЭК`, `EPSS`, `OpenSSF Malicious Packages`, а также импорт офлайн-бандлов угроз для закрытых контуров.
- [ ] **Встроенный `Security Gate` в конвейере AR (`ProxyEngine`, `HTTPBridge`, `OCI Bridge`, `Mirroring`):** иерархические политики компании/команд с режимами `Audit` (логирование без запрета), `Block (403)` (с номером политики и карточкой блокировки) и **мягкой блокировкой** (исключение запрещённых версий из манифестов `npm`/`pypi`/индексов).
- [ ] **Превентивные проверки пакетов и образов:** защита от `Dependency Confusion` (приоритет/резервация имён внутренних `hosted`-пакетов), `Typosquatting`, проверка лицензий (SPDX), поиск install-скриптов (`preinstall`/`postinstall`, `setup.py`, `%pre`/`%post`), послойный анализ Docker/OCI-образов (ОС-пакеты и утечки секретов; опционально выносимый воркер `ar-inspector`).
- [ ] **Контекст сборок CI, SBOM и перепроверка:** привязка скачиваемых прямых/транзитивных зависимостей и публикуемых образов к сборкам CI, API проверки lock-файлов/SBOM без смены адресов, экспорт **SPDX / CycloneDX**, фоновая перепроверка сохранённых сборок при обновлении фида угроз и интеграция с SecOps/ASOC (Webhooks / SARIF).
