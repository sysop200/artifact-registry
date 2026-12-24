# Срез состояния разработки (Session Handoff) — Artifact Registry

> **Дата среза:** 2026-12-24  
> **Проект:** `/home/nmv/Project/artifact-registry` (Go-модуль `artifact-registry`, лицензия `EPL-2.0`)  
> **Git:** ветка `main`, remote `origin → https://git.cisec.ru/admin/artifact-registry.git` (**формат объектов Git: `objectformat = sha256`**)  
> **Правило Git:** коммиты делаем **только локально** (`git push` не выполнять без явного указания пользователя). Тег `v1.1.8-6` (`f380788`) уже опубликован на `origin`.  
> **Обязательный Security Gate перед каждым релизом (публичные сети):** перед фиксацией тега релиза обязательно прогонять тесты и проверки безопасности: `govulncheck ./...`, `gosec ./...`, `cd web && npm audit --audit-level=high`, security unit/regression тесты (`go test -race` на Anti-SSRF, Rate Limiting, `.deb` OOM-лимиты, Trusted Proxies/CSP/CORS/Metrics, Path Traversal, RBAC/Anonymous, маскирование секретов, SQLi/ReDoS) и live-проверку заголовков безопасности / авторизации на стенде.  
> **Текущая точка:** **Патч `v1.1.10-6` — закрыты все пункты аудита `bottlenecks.md` (P0/P1/P2), добавлены keyset-индексы `00007_search_keyset_indexes.sql` и `logrotate` в `.deb`/`.rpm` (после `v1.1.10-2`):**
> - **Выявлена причина `HTTP 500` на проде (`redos-proxy` → `https://mirror.yandex.ru/redos`):** крупные `filelists.xml.zst` (`47,6 МБ` / `108,7 МБ`) уходили двойным `302`-редиректом на `*.cdn.yandex.net`, где запрос получал `HTTP 403`; код возвращал `500` вместо `502` и логировал исходный URL вместо конечного `final_url`.
> - **`proxy.go`:** добавлен `final_url` в логи, неожиданные HTTP-статусы upstream и `DeadlineExceeded` оборачиваются в `ErrUpstreamUnavailable` (`502 Bad Gateway`).
> - **Реальная проверка upstream (`POST /api/v1/repositories/{name}/check-upstream` + `UpstreamCheckModal`):** `DoWithRedirectTrace` + пробы реальных метаданных/фрагментов (`Range: bytes=0-63`) для `proxy` и `mirroring` по всем 11 форматам; проверено вживую на стенде `172.31.6.8` (вкл. фикс `DurationMs` и префикса `library/` для Docker Hub).
> - **Портал:** `web/public/favicon.ico` (`16`/`32`/`48`), `web/public/favicon.svg`, `<title>Портал корпоративного репозитория</title>`.
> - Собран RPM-пакет `dist/artifact-registry-1.1.10-2.x86_64.rpm` и `dist/SHA256SUMS-1.1.10-2` (`.deb` для лабы не требовался); стенд `172.31.6.8` обновлён до **`1.1.10-2`**.
> - На лабораторном стенде `172.31.6.8` активны все 20 репозиториев (включая наполненные `maven2`, `helm`, `nuget`, `go`, `cargo` в отдельных BlobStore), бинарник обновлён до **`1.1.10-6`** (`max_conns: 40`, `/etc/logrotate.d/artifact-registry`).
- **Аудит `2026-12-24`:** локальные коммиты `211b5fe` (`v1.1.10-3`, P0), `fffed0e` (`v1.1.10-4`, P1), `0e9f5bf` (`v1.1.10-5`, P2) и `v1.1.10-6` (`00007_search_keyset_indexes.sql`, `logrotate` в `build-packages.sh`). Каталог `docs/audit/` из коммитов исключён.
> - **Ролевая фильтрация событий SSE** на общей шине `EventBus` перенесена в **Этап 5.2 (OpenLDAP / LDAPv3 Realm)**.
> - **Docker-образ / ZimaOS** перенесён в бэклог до реализации основного функционала.
> **Продуктивная среда пользователя (`v45gl0repo01rpm.csd.internal`, `10.227.5.52`):** работает за Nginx TLS и корпоративным прокси `v45mc5srwpprx.csd.internal:1010` (`NN-Sub-CS-Ext.crt`), два физических диска под BlobStore (`/opt/mirror` и `/opt/mirror/RedOS` через `systemd` drop-in `ReadWritePaths=` / `RequiresMountsFor=`). **Текущий шаг пользователя:** переключить `redos-proxy` на `https://repo2.red-soft.ru/redos` (или разрешить `*.cdn.yandex.net` на прокси) и обновить продуктивный сервер до **`v1.1.10-2`** (`artifact-registry-1.1.10-2.x86_64.rpm`).
> **Лабораторный стенд (VMware, 3 ВМ):**
> - **Сервер (`172.31.6.8` / `repo.cisec.local`):** RED OS `8.0.3`, PostgreSQL `18.6` (`:5432`) + Artifact Registry **`v1.1.10-2`** (`127.0.0.1:8081`, установлен в `/opt/artifact-registry` на диске `/dev/nvme0n2p1` `200 ГБ ext4`, 13 BlobStore и 20 репозиториев) + Nginx `1.30.7` (`80→443` TLS, самоподписной RSA 4096 на 100 лет), Web UI **`https://repo.cisec.local`** (`admin` / `12345678`, включён анонимный доступ на чтение ко всем 20 репозиториям). Проверены `/healthz`, `/readyz`, `/favicon.ico`, `/favicon.svg`, `<title>` и `POST /api/v1/repositories/{name}/check-upstream` по всем форматам. Подробности в [docs/setup_laboratory_stend.md](setup_laboratory_stend.md).
> - **Клиентская АРМ №1 (`172.31.6.9`):** RED OS `8.0.3` (обновлена с `8.0` через `redos-8.0-proxy`), SELinux `Disabled`, `firewalld` удалён, очищена до `537`→`574`→`585` пакетов, `/etc/hosts`, доверенный CA `repo.cisec.local`, `python3-pip 25.1.1` (`~/.config/pip/pip.conf` + `~/.netrc` → `pypi-proxy`), `nodejs v26.13.0` + `npm 11.20.0` (`~/.npmrc` + PAT → `npm-proxy`), `docker-ce 29.9.3` + `helm 4.3.0` (`docker login` / `helm registry login repo.cisec.local`). На `1.1.8-6` проверены `dnf makecache --refresh`, `npm ping`, `pip download requests==2.32.3`, `docker pull` (`hello-world:latest`).
> - **Клиентская АРМ №2 (`172.31.6.10` / `astra-funtst`, отключена `poweroff`):** Astra Linux `1.8.7` (`1.8_x86-64`, `se`, обновлена с `1.8.5` через `astralinux-1.8-proxy`, ядро `6.12.95-1-generic`), переведена в `multi-user.target` без GUI (`1998` → `609` пакетов до обновления), `firewalld`/`ufw`/`apparmor` неактивны, `/etc/hosts` + доверенный CA `repo.cisec.local.crt` + `/etc/apt/auth.conf.d/artifact-registry.conf`.
> - **SSH-доступ и разрешение на команды:** `ssh -i /home/nmv/.ssh/id_ed25519 localadmin@<IP>` (`NOPASSWD: ALL`); в [docs/setup_laboratory_stend.md](setup_laboratory_stend.md#L25) зафиксировано разрешение выполнять любые команды на клиентских ВМ `172.31.6.9` и `172.31.6.10` без дополнительных запросов подтверждения.
> - **Важное правило документации:** в `docs/setup_laboratory_stend.md` пишем только структуру стенда (сервер + клиенты) и шаги настройки **сервера Artifact Registry** (действия по инвентаризации/очистке пакетов и пошаговой настройке ОС клиента туда не включаем).
> **Следующая задача:**
> 1. **Приёмочное тестирование оставшихся сценариев на стенде** (`172.31.6.8` ↔ `172.31.6.9` / `172.31.6.10`) и проверка **`v1.1.10-2`** на продуктивном сервере.
> 2. **Фаза 5 (`v2.0`):** OpenLDAP / LDAPv3 Realm (+ ролевая фильтрация SSE), `S3BlobStore`, кластерный HA `LISTEN/NOTIFY`, **Этап 5.6 Air-Gap Transfer**, **Этап 5.7 Полноценная документация `manuals/`**.
> 3. **Бэклог (после реализации основного функционала):** Docker-образ (`Dockerfile`) и `deploy/zimaos/docker-compose.yml` для локального сервера **ZimaOS**.

---

## 1. Полная история проекта (от начала до текущего момента)

### Архитектурные решения и жёсткие ограничения (действуют на весь проект)
1. **Единый статический бинарник** (`CGO_ENABLED=0`, `bin/artifact-registry`, ~21 МБ) со встроенным React 19 SPA (`//go:embed web/dist`).
2. **БД:** только **PostgreSQL 16+** (`pgx/v5` + встроенные SQL-миграции `goose/v3` в `internal/database/migrations/`).
3. **Типы репозиториев:** **`hosted`**, **`proxy`** и **`mirroring`** *(для `rpm` и `apt`; групповые репозитории `group` **не реализуются** по согласованному ТЗ)*.
4. **Безопасность:** `Argon2id` для паролей, `AES-256-GCM` (`SecretBox`, ключ `master.key`) для всех секретов (GPG-ключи, пароли proxy/SMTP/LDAP/S3), JWT Cookie + `revoked_jwts`, CSRF, PAT/User Tokens, RBAC с маской `ar:<domain>:<format>:<repo>:<action>`, Anti-SSRF на уровне `DialContext` (`169.254.169.254` заблокирован всегда).
5. **REST API:** `chi/v5` + `huma/v2` (OpenAPI 3.1 на автономном `/api/docs`, `/api/openapi.json` / `/api/openapi.yaml` и `/api/schemas`, ошибки RFC 7807), пробы `/healthz`, `/readyz`, метрики `/metrics` (Prometheus), события реального времени SSE `/api/v1/events/stream`.
6. **Frontend SPA:** React 19 + TypeScript + Vite 6 + Tailwind v4, **русский язык** по умолчанию (`web/src/i18n/ru.json`), **сине-бежевая светлая + ночная тёмная темы**.
7. **Главный справочник требований:** [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md) (Редакция v2.0) и [docs/ROADMAP.md](ROADMAP.md).

---

### Хронология выполненных фаз и коммитов в `main`

| Коммит | Фаза | Что сделано и проверено |
|---|---|---|
| *(подготовка)* | **Фаза 0** | Полный аудит и очистка старого прототипа (история `.git` сохранена, предыдущий `origin/main` = `2fd7229`), перенесено согласованное ТЗ `docs/TECHNICAL_SPEC_GO.md`, созданы `docs/ROADMAP.md`, `LICENSE` (позднее переведена на `EPL-2.0`), `.gitignore`. |
| `1f14529`, `6b50cdd` | **Фаза 1** | **Фундамент (`v0.1`):** `cmd/artifact-registry/main.go` (`serve`, `migrate`, `reset-password`, `version`), `internal/config` (`koanf/v2`, YAML + `AR_*` ENV), 9-фазный `internal/app/lifecycle.go` (`PhaseConfig → PhaseHTTP`), `internal/database` + 4 миграции SQL (`00001_core_storage` … `00004_operations`), `internal/blobstore/file` (`FileBlobStore` с атомарной записью, chunked uploads, soft-delete, compaction, квотами), `internal/security` (RBAC, Argon2id, SecretBox, JWT, PAT, CSRF, Onboarding, `audit_logs`), `internal/events/bus.go` (SSE), `internal/api/server.go`, базовый React 19 SPA (`Auth`, `Welcome`, `BlobStores`, `Security`, `User`). |
| `c71ed84` | **Фаза 2** | **Движок `hosted`/`proxy`, `raw`/`apt`/`rpm`, `BrowseNode` и Search:** `internal/repository/{types,plugin,manager,content,proxy,browse,bridge}.go`, `ProxyEngine` (`singleflight`, TTL/ETag `304`, `otter` Negative Cache, Auto-Block + stale fallback), `internal/httpclient` (Anti-SSRF `DialContext`), `internal/gpg` (`gopenpgp/v3`), `internal/mime`, форматы `internal/formats/{raw,apt,rpm}` (GPG-подпись `InRelease`/`Release.gpg` и `repomd.xml.asc`), `internal/search` (PostgreSQL `TSVECTOR` + `pg_trgm` + RBAC в SQL), SPA экраны `RepositoriesPage`, `BrowsePage`, `SearchPage`, `UploadPage`. Проверено unit `-race` + live E2E (`curl`, `dpkg-deb`, `rpmbuild`, `gpg --verify`). |
| `372f4fe` | **Фаза 3** | **Форматы `pypi`, `npm` и единый `docker / oci`:** `internal/formats/pypi` (PEP 503 HTML, PEP 691 JSON, `twine upload`, `.whl`/`.tar.gz` парсер, proxy с перезаписью ссылок), `internal/formats/npm` (обычные и `@scope/pkg`, packument, `dist-tags`, `npm login`/`publish`/`unpublish`, search, proxy), `internal/formats/oci` (единый Docker Registry v2 + OCI Distribution v1.1: Path-routing на основном порту + динамические выделенные порты `OCIListenerManager`, `/v2/token` Bearer JWT, chunked upload, cross-repo mount, OCI 1.1 `referrers`, Helm OCI, Docker Hub/GHCR proxy). Обновлён SPA UI. Проверено unit `-race` + live E2E (`twine`, `npm`, `docker`/OCI v2, порт `:18500`). |
| `16360bc` | **Фаза 4 (`v1.0.0`)** | **Политики, Планировщик и Эксплуатация — Релиз `v1.0.0`:** Content Selectors CSEL→SQL + Preview (`internal/selector`), Routing Rules `ALLOW`/`BLOCK` RE2 + 403 в `HTTPBridge` (`internal/repository/routing`), Cleanup Policies + Preview + CSV Dry-Run (`internal/cleanup`), Cron Scheduler `robfig/cron/v3` + `pg_try_advisory_lock` + 10 встроенных задач v1 (+ 11-я `repository.mirror-sync` добавлена в `v1.1.0`) + live-логи (`internal/scheduler`), Custom SSL TrustStore с hot-reload `RootCAs` (`internal/ssl`), Outbound HTTP Proxy (`internal/httpclient`), SMTP (`internal/email`), Webhooks HMAC-SHA256 (`internal/webhook`), `LogHub` + динамический `slog.LevelVar` + Support ZIP с маскированием `***REDACTED***` (`internal/support`), Audit Log API/UI, SPA экраны `PoliciesPages.tsx` и `OperationsPages.tsx`. Проверено: `go test -race` (все 13 пакетов PASS), `tsc + vite build`, `make build-backend` (`21 МБ`, `v1.0.0`), live PostgreSQL E2E по всем подсистемам Фазы 4. |
| `aedbebb` | **Документация и DevOps** | Созданы: [docs/INSTALLATION.md](INSTALLATION.md) (полная инструкция по установке, systemd, Nginx TLS/OCI/SSE, бэкапы), [docs/PREPROD_TESTING_PLAN.md](PREPROD_TESTING_PLAN.md) (план приёмочного тестирования всех 6 форматов на реальных upstream-репозиториях и эксплуатации), [docs/install-artifact-registry.sh](install-artifact-registry.sh) (автоустановка, `upgrade`, полная очистка `clean --drop-db`, `reinstall`, `status`). |
| `90f1770`, `f068cd3` | **Оформление репозитория** | Создан подробный [readme.md](../readme.md) (описание продукта, Mermaid-архитектура, автоматическая и локальная developer-установка, smoke-проверка); в `docs/images/` добавлены 13 скриншотов веб-интерфейса. |
| `af9b1e7` | **Hardening v1.0.1 / UX и `readme.md`** | По итогам локального тестирования на `.pgdata-dev`: жёсткое разграничение анонимного доступа (`FilterAnonymousReadOnlyPermissions`, редактируемая роль `anonymous` без wildcard, `GET/PUT /api/v1/security/anonymous/repositories`, route guards в `App.tsx`, `queryClient.clear()` при logout, проверки в `handleGetGPGKey` и `handleSSE`), показ OS-конфигурации в `BrowsePage.tsx`, редактирование репозиториев в UI, таблицы «Привилегия/Роль — Назначение», захват IP клиента в Audit Log, раздел скриншотов в `readme.md`. |
| `7469561` | **Фаза 4.5 (`v1.1.0`) — Mirroring RPM/APT** | Миграция `00005_mirroring.sql` (`type = 'mirroring'`, `mirror_sync_runs`), движок `internal/mirror/` (lock, cancel, concurrency 1..16, token-bucket rate limit, retry, SHA-256 verify, контроль диска/квот, Dry-Run оценка, SSE live-прогресс), драйверы `internal/formats/rpm/mirror.go` и `internal/formats/apt/mirror.go` (режимы `upstream_verbatim` 1-в-1 и `re_sign` с локальной GPG-подписью, переключатель `prune`, фильтры архитектур/компонентов/`debuginfo`/`src.rpm`/regex/`keep_last_n_versions`), Cron-задача `repository.mirror-sync`, REST API (`/mirror/dry-run`, `/mirror/sync`, `/mirror/stop`, `/mirror/runs`), Web UI в `RepositoriesPage.tsx`, `CHANGELOG.md`, актуализация `readme.md` и `docs/`. Пройдены `go vet`, `go test -race` (все 14 пакетов PASS), `tsc + vite build`, `make build-backend` (`v1.1.0`) и live PostgreSQL E2E. |
| `14e3380` | **Шаблон документации `manuals/`** | Создан черновой шаблон автономной HTML+CSS инструкции администратора (`manuals/index.html`, `manuals/styles.css`, `manuals/images/` — 13 скриншотов + 4 SVG-схемы); оставлен как шаблон, полноценная доработка с недостающими скриншотами и детальными пошаговыми примерами создания каждого типа репозитория вынесена в **Этап 5.7 (ToDo в конце Фазы 5)**. |
| `b59db55` | **UX `Browse` и лицензия `EPL-2.0`** | Убрано выпадающее меню `<select>` в `BrowsePage.tsx` — теперь в левой панели сразу отображается список всех доступных репозиториев (с фильтром и бейджами формата/типа), по клику происходит проваливание в дерево файлов с кнопкой `← Все репозитории` и мгновенным показом OS-конфигурации справа; пересобран SPA + `bin/artifact-registry` и перезапущен локальный сервер. Файл `LICENSE` переписан на **Eclipse Public License v2.0 (`EPL-2.0`)** на двух языках (официальный EN + справочный RU), обновлены ссылки в `readme.md`, `CHANGELOG.md`, `manuals/index.html` и `docs/SESSION_HANDOFF.md`. Подтверждён живой тест реального зеркала `redos-kernel` (`mirror.yandex.ru/redos/8.0/x86_64/kernel/6.18`, `upstream_verbatim`: 128 RPM / 1.14 ГБ, 0 ошибок). |
| `ff55571`, `017c856`, `4833179`, `866f007` | **CI/CD Gitea Actions — Релиз `v1.1.0`** | Настроен и отлажен автоматический релизный пайплайн [`.gitea/workflows/release.yml`](../.gitea/workflows/release.yml) на `zimaos-runner` (`act_runner v0.6.1`): переведён с тяжёлого `catthehacker/ubuntu:act-latest` (таймаут 3ч на pull) на лёгкий `container: node:22-bookworm-slim` (~75 МБ, Node 22 + npm уже внутри, `apt-get` зависимости + прямая установка Go по `go.mod` с `go.dev/dl/`), а шаг `actions/checkout@v4` (падал из-за SHA-1 `git init` на SHA-256 репозитории и fetch по сырому SHA) заменён на прямой `git clone --depth=1 --branch "${REF_NAME}" --single-branch` с автоматическим согласованием `object-format=sha256`. Релиз `v1.1.0` успешно собран и опубликован в Gitea Releases. |
| `5d3c17b` | **Standalone-деплой RHEL** | Добавлен комплект [docs/standalone_install/](standalone_install/README.md) для распределённой установки на RHEL/Rocky/РЕД ОС + удалённый PostgreSQL (`init-db.sql`, `config.yaml`, `artifact-registry.service`, `nginx-artifact-registry.conf`). |
| `5cd76b2` | **Патч `v1.1.1` (Anti-SSRF UI + сквозное логирование)** | По итогам тестирования каскадного проксирования на боевых данных (`10.227.5.52`): добавлен динамический Anti-SSRF whitelist `allow_private_cidrs` в `httpclient` + REST API `GET/PUT /api/v1/system/http` + Web UI (*Исходящий HTTP/HTTPS Прокси и Anti-SSRF*, применяется на лету без рестарта; cloud metadata `169.254.169.254` заблокирован безусловно); добавлены `requestLoggingMiddleware` и `slogRecovererMiddleware` (`5xx`→`ERROR`, `4xx`→`WARN` с текстом ошибки, `2xx`→`DEBUG` без рекурсии), безусловное логирование upstream-ошибок в `ProxyEngine`, `OCI Proxy` и `Mirroring`, корректный `403 Forbidden` при `ErrSSRFBlocked`, исправлена JSON-сериализация `error`-атрибутов в `support.TeeHandler` (вместо `{}`). Пройдены `go vet`, `go test -race` (16 пакетов PASS), `tsc + vite build`, `make build-backend`. |
| `aaa4097`, `2c7552a` | **Патч `v1.1.2` + Лабораторный стенд + Тест №1 (RPM Proxy)** | Добавлен футер Web UI в `Layout.tsx` и `AuthPages.tsx` (`Лицензионная политика: «Eclipse Public License - v 2.0»` + `Разработка проекта: Нехорошев М.В, e-mail: sysop200@cisec.ru`). Развёрнут и задокументирован в [docs/setup_laboratory_stend.md](setup_laboratory_stend.md) лабораторный стенд (`172.31.6.8` сервер + `172.31.6.9` клиент). Создан `redos-8.0-proxy` (`rpm`/`proxy` → `https://repo2.red-soft.ru/redos/8.0`) и выполнен полный тест `sudo dnf upgrade --refresh -y` на клиенте (`RED OS 8.0 → 8.0.3`, `367` RPM / `513 МБ`, `gpgcheck=1`, `383 × HTTP 200 OK`, `0 ERROR / 0 WARN` в `registry.log`, BlobStore `694 МБ` / `375` ассетов). Сервер `172.31.6.8` обновлён до `v1.1.2`. |
| `09979df` | **Тест №2 (APT Proxy Astra Linux) + Патч `v1.1.3`** | Добавлена клиентская АРМ №2 `172.31.6.10` (`astra-funtst`, Astra Linux `1.8.5`), переведена в `multi-user.target` без GUI (`1998` → `609` пакетов), настроен CA truststore `repo.cisec.local.crt`. На `172.31.6.8` созданы BlobStore `astralinux` и единый APT Proxy `astralinux-1.8-proxy` (`https://download.astralinux.ru/astra/stable/1.8_x86-64`), проведено полное обновление `sudo apt-get full-upgrade -y` (`Astra Linux 1.8.5 → 1.8.7`, ядро `6.12.95-1-generic`, `420` обновлено + `17` новых, `880 МБ`, `1095 × HTTP 200`, `2 × HTTP 304`, BlobStore `astralinux`: `447` блобов / `850 МБ`, `0 ERROR / 0 WARN`). Реализован патч **`v1.1.3`**: комбинированная генерация сниппетов APT/RPM с явными `subpaths` и автообнаружением из кэша `InRelease`/`Release` и `repomd.xml` (`format_kv` + fallback по `assets`), подсказки аутентификации при закрытом анонимном доступе, фикс `isAPTMetadataPath` для подпутей, а также подменю форматов (`RAW`, `APT`, `RPM`, `PyPI`, `npm`, `OCI`) в левом меню «Обзор». Пройдены `tsc + vite build`, `go vet`, `go test -race` (все 16 пакетов PASS), `make build-backend`, `v1.1.3` задеплоен на `172.31.6.8` и проверен на живых сниппетах `astralinux-1.8-proxy` и `redos-8.0-proxy`. |
| `27ca628` | **Тест №3 (PyPI Proxy) + Патч `v1.1.4`** | ВМ `172.31.6.10` отключена (`poweroff`), в `docs/setup_laboratory_stend.md` зафиксировано разрешение на команды на `172.31.6.9` и `172.31.6.10`. На `172.31.6.8` созданы BlobStore `pypi` и `pypi-proxy` (`https://pypi.org`); на `172.31.6.9` установлен `python3-pip 25.1.1` и настроены `~/.config/pip/pip.conf` + `~/.netrc`. В ходе тестирования выявлены и исправлены в **`v1.1.4`** два бага: (1) в `internal/httpclient/client.go` добавлен staggered Happy Eyeballs (`250 мс`, IPv4-first) для обхода недоступных IP из DNS-ротации CDN `pypi.org`/`files.pythonhosted.org`; (2) в `internal/formats/pypi/pypi.go` добавлена поддержка PEP 658 (`.whl.metadata`). После деплоя `v1.1.4` (`go test -race` 16/16 PASS) успешно установлены `requests==2.32.3` (`5,89 с`), `rich==13.9.4` + `pyyaml==6.0.2` (`4,78 с`) и повторно `requests==2.32.3` из кэша (`2,50 с`), в Nginx `48 × HTTP 200`, `0 ERROR / 0 WARN`, в BlobStore `pypi` `31` блоб (`5,4 МБ`). Актуализированы `readme.md`, `CHANGELOG.md`, `docs/`. |
| *(стенд)* | **Тест №4 (npm Proxy)** | На `172.31.6.8` созданы BlobStore `npm` и `npm-proxy` (`https://registry.npmjs.org`). На `172.31.6.9` установлены `nodejs v26.13.0` + `npm 11.20.0` (из `redos-8.0-proxy`), настроены `~/.npmrc` + Bearer PAT. Пройдены `npm ping` (`43ms`), `npm whoami` (`admin`), `npm install lodash@4.17.21 @types/node@22.10.0` (`4,06 с`), `axios@1.7.9` (`6,00 с`, 23 пакета), повторный cold-cache install из AR (`1,22 с`). В Nginx `60 × HTTP 200`, `1 × HTTP 201`, `3 × HTTP 405` (`advisories/bulk`), `0 ERROR`, в BlobStore `npm` `52` блоба (`15 МБ`: `26` `npm_metadata` + `26` `npm_tarball`). |
| *(стенд)* | **Тест №5 (Docker / OCI Proxy)** | На `172.31.6.8` создан BlobStore `docker` (`/opt/artifact-registry/data/blobs/docker`) и 3 прокси-репозитория: `dockerhub-proxy` (`registry-1.docker.io`, `HUB`), `ghcr-proxy` (`ghcr.io`, `REGISTRY`) и `quay-proxy` (`quay.io`, `REGISTRY`). Исправлено наследование `proxy_set_header Connection ""` в Nginx (включая шаблоны в `docs/`) и увеличен `timeout_sec` до `300` с (`PUT /api/v1/system/http`). На `172.31.6.9` установлены `docker-ce 29.9.3` и `helm 4.3.0`, пройдены `docker login` / `helm registry login`, pull + run `hello-world:latest` (`2,21 с` / `0,39 с`), `alpine:3.21` (`39,07 с` / `0,56 с`), OCI-образ `ghcr-proxy/stefanprodan/podinfo:6.7.1` (`5,87 с` / `1,55 с`), Helm OCI-чарт `podinfo:6.7.1` (`1,64 с` / `0,30 с`) и `quay-proxy/prometheus/busybox:latest` (`3,08 с` / `0,51 с`). В BlobStore `docker` `30` блобов (`35 МБ`), `0 ERROR` после увеличения `timeout_sec`. |
| `fc34bd2` | **Релиз `v1.1.4` + Тест №6 (`redos-nexus-mirror`)** | Интерактивный футер (`AppFooter.tsx`, `epl2License.ts`: кликабельная лицензия EPL-2.0 с модалкой и кнопкой «Прочитал» + кликабельное имя разработчика с показом `sysop200@cisec.ru`). На `172.31.6.8` создан BlobStore `redos-nexus` и RPM-зеркало `redos-nexus-mirror` (`https://mirror.yandex.ru/redos/8.0/x86_64/3rdparty/nexus/`, `re_sign`: 3 пакета, `903 МБ`, `0` ошибок); на `172.31.6.9` проверена доступность через `dnf makecache` / `repoquery` / `curl`. |
| `aa9e29c` | **Релиз `v1.1.5` (Анонимный доступ + Пакеты `.deb`/`.rpm` + Тест №7)** | Исправлен баг UI при выходе из учётной записи в TanStack Query v5 (`Layout.tsx`, `AuthPages.tsx`: `removeQueries` + `setQueryData(['me'], freshMe)`), авто-включение глобального `anonymous.enabled` при сохранении прав репозиториев (`AnonymousPage` в `SecurityPages.tsx`), `guard` маршрутов (`App.tsx`), `Cache-Control: no-cache` на `index.html` (`server.go`), скрытие карточек статистики для анонимных пользователей (`WelcomePage.tsx`). Добавлены `deploy/packaging/` (`config.yaml.example`, `artifact-registry.service`, `setup-instance.sh`, `build-packages.sh`) и публикация `.deb`/`.rpm` в `.gitea/workflows/release.yml`. На `172.31.6.8` созданы BlobStore `apt-hosted` и `rpm-hosted` с одноимёнными hosted-репозиториями; подтверждена GPG-подпись `InRelease` и сквозная установка `sudo dnf install -y artifact-registry` на `172.31.6.9` с автонастройкой PostgreSQL 16.16 и `systemd`. |
| `157df70` | **Патч `v1.1.6` (Редактирование URL + BlobStore select + Задачи + Browse + PGDG в RPM)** | Исправлена ошибка `422 validation failed` (`unexpected property body.clear_routing`) при редактировании репозиториев (`RepositoriesPage.tsx`, `client.ts`: `clear_routing_rule`), исправлена автосинхронизация выбора `BlobStore` при создании репозитория без `default` (`RepositoriesPage.tsx`), добавлен тест `TestUpdateRepositoryRequestSchemaValidation`. Добавлено редактирование фоновых задач планировщика: `PUT /api/v1/tasks/{id}` (`operations.go`), обновление типа/расписания/свойств (`scheduler.go`), форма и кнопка правки в `TasksPage` (`OperationsPages.tsx`, `client.ts`), тест `TestUpdateTaskRequestSchemaValidation`. Исправлен `BrowseService` (`browse.go`: `is_leaf` в `ListNodes` по наличию дочерних узлов, безопасное удаление в `DeleteAssetNode`, `flushMu` в `flushNow`) и `BrowsePage.tsx` (`staleTime: 0`, `refetchOnWindowFocus: true`, вывод ошибок) — устранена блокировка раскрытия папок (напр. `8.0/`), если по корневому пути был сохранён ассет. В `deploy/packaging/setup-instance.sh` добавлено автоопределение `/usr/pgsql-{18,17,16,15}/bin/{psql,pg_isready}` и исправлена замена `(ident|peer)` в `pg_hba.conf`. В `ROADMAP.md`, `SESSION_HANDOFF.md` и `CHANGELOG.md` актуализирован ToDo по документации `manuals/`. |
| `e810f80` | **Релиз `v1.1.7-2` (TrustStore CA Chain, Автономный API Docs, BlobStore Quota, Security Hardening)** | Добавлено редактирование мягкой квоты `BlobStore` (`PUT /api/v1/blobstores/{name}`, `normalizeAndValidateSoftQuota`, `TestUpdateBlobStoreQuotaSchemaValidation`), полностью автономная страница `/api/docs` + `/api/docs.js` без внешнего CDN + новый раздел «Документация» (`/docs`), объединённый раздел «Журналы системы» с `audit_logs.json` и хвостом `registry.log` в Support ZIP, переименование режима обслуживания системы. Исправлен SSL TrustStore (`ImportFromHost` по URL + корпоративный прокси `CONNECT` + отображение `ENV HTTP(S)_PROXY` в UI, миграция `00006_ssl_cert_metadata.sql` с метаданными сертификатов, `VerifyHostTLS` и проверка цепочки TLS в форме создания/правки репозитория). Зафиксирован `ADR-001` (`Dependency Firewall`) и Фаза 6 в `ROADMAP.md`. По итогам аудита безопасности выполнен hardening перед публичными сетями: `AuthProtector` (rate limit 20/мин, lockout 5 ошибок, семафор Argon2id), лимиты `.deb`/tar от OOM и zip-бомб, `server.trusted_proxies` вместо безусловного `RealIP`, защита `/metrics`, строгий CSP на `/api/docs`, `http.MaxBytesReader` для multipart, Anti-SSRF для SMTP, Security Gate в `.gitea/workflows/release.yml`, поддержка суффиксов релиза (`1.1.7-2`) в `build-packages.sh`, сборка пакетов `1.1.7-2` и обновление стенда `172.31.6.8`. |
| `3b69a21`…`f380788` | **Аудит и рефакторинг (`v1.1.8-1` … `v1.1.8-6`)** | Проведён полный аудит кодовой базы ([AUDIT_REPORT.md](audit/AUDIT_REPORT.md)) и выполнены все 6 этапов исправлений ([REFACTORING_PLAN.md](audit/REFACTORING_PLAN.md), [audittask.md](audit/audittask.md)): Этап 0 (`v1.1.8-1` — синхронный `net.Listen`, `recover()` в планировщике, GC, bounds-check RPM, GPG fail-closed, SHA-256 OCI blob, `AbortSignal`), Этап 1 (`v1.1.8-2` — сверка SHA-256 индексов зеркал, `XFF`/`/metrics`, PAT scopes + PAT-via-Basic + `HS256`, санитизация proxy/email/JWT/GPG), Этап 2 (`v1.1.8-3` — атомарность `AllowOnce`, таймеры `once`, `npm publish` `dist`, OCI upload locks, лимиты `4 GiB` и квот, `ValidateFilters`), Этап 3 (`v1.1.8-4` — сегментный traversal-guard, `url.PathEscape`, `LIKE` escape, `SupportZIP` буфер, `Freeze` в rebuild, `ConfirmDialog`, `Toast`, debounce), Этап 4 (`v1.1.8-5` — `shared/pkghelpers.go`, TTL-кэш `VerifySessionJWT`, `audit-spool.jsonl`, `bodyReadTimeoutMiddleware`, декомпозиция SPA, удаление мёртвого кода) и Этап 5 (`v1.1.8-6` — `go mod tidy`, Go `1.27.5` с `govulncheck` 0 CVE, `Makefile lint`, PR CI [ci.yml](../.gitea/workflows/ci.yml), `noUnusedLocals`/`noUnusedParameters`, синхронизация конфигов/`systemd`, таймаут rollback и 2-й сигнал, `00005` down-миграция, `ar:settings:read` на `GET /api/v1/system/read-only`, актуализация всей документации). Проверено на стенде `172.31.6.8` + `172.31.6.9`. |
| `09622ca` | **Хотфикс SSE `v1.1.8-7` (`/api/v1/events/stream`)** | В `internal/api/middleware.go` восстановлен метод `Flush()` на `errorCaptureWriter` (регрессия из `v1.1.8-5`: интерфейс `chi middleware.WrapResponseWriter` скрывал `http.Flusher`, вызывая `500 streaming unsupported` на SSE), добавлен fallback на `http.NewResponseController(rw.WrapResponseWriter).Flush()` и тест `TestSSEStreamingThroughMiddleware`. Синхронизирована версия `1.1.8-7`, **Docker-образ / ZimaOS** перенесён в бэклог до реализации основного функционала. Проверено на стенде `172.31.6.8` + `172.31.6.9`. |
| `fd57531` | **Хотфикс безопасности SSE `v1.1.8-8` (`p.Anonymous`)** | В `internal/api/server.go` (`handleSSE`) закрыт доступ анонимным принципалам (`p == nil || p.Anonymous` → `401 Unauthorized`), в `web/src/App.tsx` подписка `EventSource` ограничена `isAuth`, расширен `TestSSEStreamingThroughMiddleware`. Проверено на стенде `172.31.6.8`. |
| `e4421a4` | **Этап 5.4 (`v1.1.9`) — Форматы `maven2`, `helm` classic, `nuget` v3** | Реализованы 3 формата v2 (`internal/formats/{maven2,helm,nuget}/`), аутентификация `X-NuGet-ApiKey` (PAT), задачи `maven.rebuild-metadata`, `maven.remove-snapshots`, `helm.rebuild-index`, расширения MIME, multipart `Fields` и полный UI. Проверено на стенде `172.31.6.8`. |
| `22d6977` | **Форматы `go` (`GOPROXY`) и `cargo` (Sparse Registry) — `v1.1.10`** | Реализованы форматы `go` (`internal/formats/gomod/`) и `cargo` (`internal/formats/cargo/`), прямой `Authorization: ar_pat_...` для Cargo, задачи `go.rebuild-index` и `cargo.rebuild-index`, расширения MIME и UI (всего 11 форматов). Проверено реальными `go 1.27.5` и `cargo 1.99.1` на стенде `172.31.6.8` + `172.31.6.9`. |
| `b331015` | **Патч `v1.1.10-1`: PAT `409` и логирование `404`** | `security.ErrTokenExists` (`23505` → `409 Conflict` на `POST /api/v1/security/tokens`), понижение `404` на `GET`/`HEAD /repository/*` до `DEBUG` в `requestLoggingMiddleware`, unit-тест `TestRepository404LoggedAtDebugAndTokenExists409`. Проверено на стенде `172.31.6.8`. |
| `v1.1.10-2` | **Патч `v1.1.10-2`: `final_url`/`502`, check-upstream и favicon** | Разбор прода (`mirror.yandex.ru` → `302` → `*.cdn.yandex.net` `403` возвращал `500`): добавлен `final_url` и обёртка `ErrUpstreamUnavailable` (`502`). Добавлен `DoWithRedirectTrace`, `POST /api/v1/repositories/{name}/check-upstream` + `UpstreamCheckModal` для `proxy`/`mirroring` по всем 11 форматам (с фиксом `DurationMs` и Docker Hub `library/`). Добавлены `favicon.ico`/`favicon.svg` и `<title>Портал корпоративного репозитория</title>`. Проверено на стенде `172.31.6.8`. |

---

## 2. Карта текущей кодовой базы

```text
.gitea/workflows/ci.yml                — CI Gitea Actions (PR & main: go.mod tidy, tsc, vite build, npm audit, vet, -race)
.gitea/workflows/release.yml           — CI/CD Gitea Actions (сборка и публикация бинарника/deb/rpm по тегу v*)
cmd/artifact-registry/main.go          — CLI (serve, migrate, reset-password, version)
configs/config.example.yaml            — Пример конфигурации YAML
deploy/dev/docker-compose.yml          — PostgreSQL 16 + MinIO (уже готов для тестов S3BlobStore в Фазе 5!)
deploy/systemd/artifact-registry.service — systemd unit
docs/
  adr/                                 — Архитектурные решения (ADR-001: Dependency Firewall / Фаза 6)
  images/                              — 13 скриншотов Web UI для readme.md
  TECHNICAL_SPEC_GO.md                 — Полное ТЗ (v2.0)
  ROADMAP.md                           — Дорожная карта (Фазы 0–4.5 ✅, Фаза 5 🟡, Фаза 6 🟡)
  SESSION_HANDOFF.md                   — Этот файл
  INSTALLATION.md                      — Инструкция по инсталляции
  PREPROD_TESTING_PLAN.md              — План тестирования в препрод-среде
  setup_laboratory_stend.md            — Документация лабораторного стенда (структура Сервер+Клиент + установка сервера)
  standalone_install/                  — Конфиги и инструкция распределённой установки (RHEL + удалённый PostgreSQL)
  install-artifact-registry.sh         — Скрипт автоустановки/обновления/полной очистки
readme.md                              — Главная страница Git-репозитория (описание, скриншоты, архитектура, установка)
CHANGELOG.md                           — История изменений по версиям (начиная с v1.0.0)
manuals/                               — Шаблон автономной HTML+CSS инструкции администратора (index.html, styles.css, images/) — к доработке в Этапе 5.7
internal/
  api/                                 — server.go (AppVersion="1.1.10-6"), apidocs.go, middleware.go, repositories.go, operations.go
  app/                                 — app.go (сборка зависимостей), lifecycle.go (9 фаз)
  blobstore/                           — blobstore.go (интерфейс BlobStore), manager.go, file/ (FileBlobStore)
  cleanup/                             — Cleanup Policies, Preview, CSV Dry-Run
  config/                              — config.go (koanf/v2, TrustedProxies, MetricsPublic)
  database/                            — database.go + migrations/00001..00006.sql
  email/                               — SMTP сервис
  events/                              — EventBus (in-memory + SSE) -> в Фазе 5 расширить PG LISTEN/NOTIFY
  formats/                             — plugin.go, registry.go + raw/, apt/ (+mirror), rpm/ (+mirror), pypi/, npm/, oci/
  gpg/                                 — OpenPGP ключи и подписи (gopenpgp/v3)
  httpclient/                          — Outbound HTTP-клиент (Anti-SSRF, TrustStore, HTTP Proxy)
  mime/                                — Определение MIME по расширению
  mirror/                              — Движок Mirroring (Dry-Run, worker pool, rate limit, SHA-256, SSE, runs)
  repository/                          — types, plugin, manager, content, proxy, browse, bridge + routing/
  scheduler/                           — Cron Scheduler (robfig/cron/v3 + PG advisory lock) + tasks_v1.go
  search/                              — PostgreSQL FTS + pg_trgm + RBAC
  security/                            — crypto, rbac, secrets, service (Local Realm + Audit + PAT + JWT)
  selector/                            — CSEL парсер -> параметризованный SQL
  ssl/                                 — Custom SSL TrustStore
  support/                             — LogHub (SSE + slog.LevelVar) + Support ZIP
  webhook/                             — Асинхронные Webhooks (HMAC-SHA256)
web/src/                               — React 19 SPA (api/client.ts, components/Layout.tsx, features/*, i18n/ru.json)
```

---

## 3. Среда разработки, инструменты и важные технические нюансы

1. **Установленные инструменты на машине:**
   - **Go `1.27.5`:** `/home/nmv/.local/bin/go`
   - **Node.js `v22.23.5` / `npm` / `npx`:** `/home/nmv/.local/node/bin` (для запуска сборки фронта может потребоваться `BypassSandbox: true`, т.к. каталог `/home/nmv/.local/node/bin` вне стандартного sandbox).
   - **PostgreSQL 18:** `/usr/lib/postgresql/18/bin/{initdb,pg_ctl,psql}` (изолированные E2E-инстансы можно поднимать в `/tmp/ar-...` без `sudo` и без Docker).
   - **Docker Engine `28.5.2+dfsg4` + Docker Compose `v2.40.3-3`:** доступны без `sudo` (для работы с `/var/run/docker.sock` и скачивания Go/npm пакетов нужен `BypassSandbox: true`).
2. **Неприкосновенные локальные данные пользователя:**
   - **НИКОГДА не трогать** `.pgdata-dev` и `./data/` (локальный dev-инстанс пользователя с паролем `admin`: `12345678`). Все E2E-тесты всегда запускать на временных директориях `/tmp/ar-e2e-*` с очисткой по `trap EXIT`.
3. **Особенности, на которые уже натыкались (учесть в Фазе 5):**
   - **Vite очищает `web/dist/`:** после `npm run build` удаляется `web/dist/.gitkeep`. Перед `git commit` всегда выполнять `touch web/dist/.gitkeep`.
   - **`huma/v2` OpenAPI 3.1:**
     - Поля Go-структур без `omitempty` считаются `required` в JSON Schema (иначе клиент получает `422 Unprocessable Entity`).
     - Имена типов в OpenAPI глобально уникальны — разные пакеты не должны экспортировать одноимённые response-типы (например `PreviewResult` переименовывали в `SelectorPreviewResult` и `CleanupPreviewResult`).
   - **`.git/` в sandbox:** запись в `.git/` (команда `git commit`) требует `BypassSandbox: true`.
   - **Анти-SSRF при E2E-тестах локальных серверов (MinIO, mock upstream):** в тестовых конфигах включать `outbound.allow_loopback: true`.
   - **CI/CD Gitea Actions (`zimaos-runner` / `act_runner v0.6.1`) и SHA-256 Git-репозиторий — НЕ ЛОМАТЬ в будущих релизах:**
     1. **Формат Git-репозитория — `SHA-256` (`[extensions] objectformat = sha256`):**
        - **НИКОГДА не использовать `actions/checkout@v4`** и **не делать `git init .` + `git fetch`** без `--object-format=sha256`! `actions/checkout@v4` создаёт локальный SHA-1 репозиторий и пытается делать `fetch` по сырому 64-символьному SHA, что гарантированно падает на Gitea (`fatal: couldn't find remote ref ...` / `mismatched algorithms`).
        - Всегда использовать **`git clone --depth=1 --branch "${REF_NAME}" --single-branch`** (с предварительной очисткой рабочей директории `find . -mindepth 1 -maxdepth 1 -exec rm -rf {} +` и HTTP Basic Auth `x-access-token:${TOKEN}`) — Git 2.39+ автоматически согласует `object-format=sha256` с сервером и забирает ветку/тег по имени.
     2. **Образ контейнера на `zimaos-runner`:**
        - **НЕ оставлять голый `runs-on: ubuntu-latest` без `container:`** — раннер по умолчанию тянет гигантский `catthehacker/ubuntu:act-latest` (~1 ГБ), что при медленном канале с Docker Hub упирается в таймаут 3 часа до начала сборки.
        - Использовать лёгкий **`container: image: node:22-bookworm-slim`** (~75 МБ, Debian Bookworm glibc + готовые Node 22 и npm; образ уже закэширован на `zimaos-runner` при `forcePull=false`).
     3. **Установка зависимостей и Go в CI:**
        - Системные пакеты (`ca-certificates curl git jq gcc libc6-dev` для `go test -race`) ставить через `apt-get` первым шагом.
        - Go ставить напрямую по версии из `go.mod` с `https://go.dev/dl/go<ver>.linux-amd64.tar.gz` (`curl --retry 5` + симлинки в `/usr/local/bin`), **без `actions/setup-node`, `actions/setup-go` и `cache: true`** (чтобы не зависеть от GitHub API и сервиса кэша `act_runner`).
     4. **Gitea Releases API:** нормализовать `${GITEA_API%/}`, использовать `(. // [])[]` в `jq` на списке ассетов и проверять `RELEASE_ID` после `POST /releases`.

---

## 4. Статус выпуска `v1.1.10-2` и бэклог Docker / ZimaOS

### Проверка `v1.1.10-2` на проде и публикация в Git
1. На продуктивном сервере `v45gl0repo01rpm.csd.internal` переключить `redos-proxy` на `https://repo2.red-soft.ru/redos` (либо разрешить `*.cdn.yandex.net` на корп. прокси `v45mc5srwpprx.csd.internal:1010`), установить релиз `v1.1.10-2` (`dist/artifact-registry-1.1.10-2.x86_64.rpm`) и проверить кнопку «Проверить upstream» и `dnf update -y`.
2. При готовности отправить локальные коммиты в Gitea (`git push`).

### Бэклог (после реализации основного функционала) — Docker-образ для развёртывания на ZimaOS
1. **Production `Dockerfile` (в корне или `deploy/zimaos/Dockerfile`):**
   - Multi-stage или упаковка статического бинарника `CGO_ENABLED=0` со встроенным Web UI на лёгкой базе (`alpine` / `debian-slim` + `ca-certificates` + `tzdata`).
   - Запуск от непривилегированного пользователя, встроенный `HEALTHCHECK` по `/healthz`, тома `/opt/artifact-registry/data` и `/opt/artifact-registry/logs`.
2. **Комплект для `ZimaOS` (`deploy/zimaos/docker-compose.yml` + инструкция):**
   - Сервисы `artifact-registry` + `postgres:16-alpine` (healthcheck `pg_isready`), маппинг данных на `/DATA/AppData/artifact-registry/{pgdata,data,logs}`, конфигурация полностью через `AR_*` ENV (включая `HTTP_PROXY`/`HTTPS_PROXY`, `AR_SERVER__BASE_URL`, `AR_SECURITY__MASTER_KEY`), публикация порта `:8081` и опционально выделенных OCI-портов.
3. **CI/CD в `.gitea/workflows/release.yml`:** сборка и публикация Docker-образа (`linux/amd64`) при выпуске релиза.

---

## 5. Дальнейший план: Фаза 5 — Версия `v2.0.0`

Рекомендуемый порядок реализации Фазы 5 (сверяться с [docs/TECHNICAL_SPEC_GO.md](TECHNICAL_SPEC_GO.md)):

### Этап 5.1 — Миграция БД `00008_v2_extensions.sql` и базовые структуры
*(Примечание: `00007_search_keyset_indexes.sql` уже использована в `v1.1.10-6` для составных B-tree индексов keyset-пагинации поиска.)*
- Добавить таблицы/колонки для `ldap_connections` (хост, порт, протокол `ldap`/`ldaps`/`starttls`, bind DN, зашифрованный bind password через `SecretBox`, `base_dn`, фильтры пользователей/групп, маппинг групп → роли, приоритет, включённость) и при необходимости настройки S3/HA.
- **ToDo — Декомпозиция крупных файлов (>950 строк):** разбить по ответственностям `internal/security/service.go`, `internal/api/server.go`, `internal/api/operations.go`, `internal/repository/upstream_check.go`, `internal/repository/content.go`, `internal/repository/manager.go`, `internal/mirror/service.go`.
- Обновить `AppVersion` на `"2.0.0"` на финальном шаге сборки Фазы 5.

### Этап 5.2 — OpenLDAP / LDAPv3 Realm (`internal/security/ldap/`)
- Зависимость: `github.com/go-ldap/ldap/v3`.
- Поддержка протоколов: Plain `ldap://`, `StartTLS`, `ldaps://` (с использованием нашего Custom SSL TrustStore из `internal/ssl`!).
- Поиск пользователя по фильтру, аутентификация через Bind, извлечение групп (`memberOf` / `posixGroup`), маппинг LDAP-групп на локальные роли RBAC, кэширование профиля/ролей (с TTL).
- Интеграция в цепочку аутентификации `internal/security/service.go` (Local Realm → LDAP Realm).
- **Ролевая фильтрация событий SSE (`/api/v1/events/stream`):** разграничение событий общей шины `EventBus` (`log.entry`, `task.log`, `repository.*` и др.) по правам RBAC для аутентифицированных не-административных пользователей.
- REST API (`/api/v1/security/ldap` CRUD + `/test-connection` + `/test-login`) + экран в SPA (`SecurityPages.tsx`).
- Live E2E: поднять OpenLDAP в Docker, проверить `test-connection`, `test-login`, вход в систему с маппингом LDAP-группы на роль.

### Этап 5.3 — `S3BlobStore` + Кластерный HA (`LISTEN/NOTIFY`)
- **S3BlobStore (`internal/blobstore/s3/`):**
  - Зависимость: `github.com/aws/aws-sdk-go-v2` (`config`, `credentials`, `service/s3`, `feature/s3/manager`).
  - Реализация существующего интерфейса `blobstore.BlobStore` (`Create`, `Get`, `Delete`, `Compact`, `Metrics`, `ChunkedUpload` через S3 Multipart Upload, `SSE-S3` / `SSE-KMS`, `ForcePathStyle` для MinIO/Ceph/Yandex OS, шифрование `SecretAccessKey` через `SecretBox`).
  - Регистрация типа `"s3"` в `internal/blobstore/manager.go` + поддержка создания/редактирования S3 BlobStore в UI (`BlobStoresPage.tsx`).
  - Live E2E: протестировать на реальном **MinIO** из `deploy/dev/docker-compose.yml` (`make dev-up` или отдельный контейнер).
- **Кластерный HA (`internal/events/bus.go` + `internal/repository/manager.go`):**
  - Механизм PostgreSQL `LISTEN/NOTIFY` (канал `ar_cluster_events`) для синхронизации кэша репозиториев, SSL TrustStore, Routing Rules, HTTP Proxy и Read-Only Freeze между несколькими инстансами Artifact Registry за балансировщиком.
  - Проверить совместную работу с уже существующими `pg_try_advisory_lock` в `internal/scheduler`.

### Этап 5.4 — Форматы v2 (`maven2`, `helm` classic, `nuget`)
1. **`maven2` (`internal/formats/maven2/`):**
   - Поддержка `hosted` и `proxy` (например, `https://repo1.maven.org/maven2`).
   - Парсинг координат GAV (`groupId`, `artifactId`, `version`, `classifier`, `extension`), `RELEASE` / `SNAPSHOT` (`version_policy`), парсинг `pom.xml`.
   - Автоматическая генерация и обновление `maven-metadata.xml` (+ `.md5`, `.sha1`, `.sha256`, `.sha512`) на уровне `artifactId` и `SNAPSHOT`-версии.
   - Встроенная задача планировщика `maven.remove-snapshots` (очистка старых timestamped snapshots с удержанием последних N и удалением после релиза).
2. **`helm` classic (`internal/formats/helm/`):**
   - Классический Helm Chart Repository (`index.yaml` + `.tgz` архивы, парсинг `Chart.yaml` внутри `.tgz`, расчёт `digest` SHA-256).
   - Поддержка `hosted` (`PUT /<chart>-<ver>.tgz` и `POST /api/charts` в стиле ChartMuseum) и `proxy` (парсинг upstream `index.yaml` с перезаписью `urls` на наш proxy).
   - *(Напоминание: Helm OCI уже полностью работает в `internal/formats/oci`.)*
3. **`nuget` (`internal/formats/nuget/`):**
   - NuGet v3 API: Service Index (`/v3/index.json`), `PackageBaseAddress/3.0.0` (скачивание `.nupkg` и `index.json` версий), `RegistrationsBaseUrl`, `SearchQueryService`, `PackagePublish/2.0.0` (`PUT` с поддержкой заголовка `X-NuGet-ApiKey` → маппинг на PAT/User Token в `authMiddleware`), `DELETE` (unlist/delete).
   - Парсер `.nuspec` из ZIP-архива `.nupkg` (id, version, authors, description, dependencies).
   - Поддержка `hosted` и `proxy` (`https://api.nuget.org/v3/index.json`).

### Этап 5.5 — UI v2, тестирование и релиз `v2.0.0`
- Обновить SPA (`RepositoriesPage`, `UploadPage`, `BlobStoresPage`, `SecurityPages`, `TasksPage`, `WelcomePage`, `client.ts`) для `maven2`, `helm`, `nuget`, `S3BlobStore` и `LDAP`.
- Запустить `go vet ./... && go test -race -count=1 ./...`, `npx tsc --noEmit && npm run build`, `make build-backend`.
- Провести live E2E-тестирование (OpenLDAP + MinIO S3 + HA 2 ноды + `maven2`/`helm`/`nuget`).
- Обновить `docs/ROADMAP.md`, `docs/INSTALLATION.md`, `docs/PREPROD_TESTING_PLAN.md`, `docs/SESSION_HANDOFF.md` и сделать локальный `git commit`.

### Этап 5.6 (ToDo в конце Фазы 5) — Air-Gap Transfer: перенос ПО и обновлений репозиториев в закрытые контура
Проектирование и детальная проработка (вернуться после Фазы 5 или по запросу):
1. **Изоляция узла:** флаг `outbound.air_gapped: true` (полный запрет исходящих соединений) + автономный `mirroring`-репозиторий без `remote_url` (только импорт).
2. **Транспортный пакет `.arbundle.tar`:** content-addressed `blobs/<sha256>` + `manifest.json` + GPG-подпись `manifest.json.asc`, потоковый несжатый `tar` (опц. `zstd`), нарезка на тома (`--split-size 4G/20G`) под USB/DVD/шлюзы/оптические диоды.
3. **Режимы экспорта:** `FULL`, `DELTA` по `--since <snapshot_id|date>` (для однонаправленных диодов без обратной связи) и `DELTA` по лёгкому `inventory.json` (список `(path, sha256)` с внутреннего узла).
4. **Проверка и импорт:** Dry-Run валидация GPG-подписи, `SHA-256` каждого блоба, подсчёт новых/дублирующихся/удаляемых пакетов и свободного места `BlobStore`; CLI (`export`/`import`/`inventory`), серверный каталог `/var/lib/artifact-registry/transfer/` в Web UI с SSE-прогрессом, браузерная загрузка для малых дельт, фиксация в Audit Log.
5. **Офлайн-релиз самого ПО:** `make release-offline` (статический бинарник + `install-artifact-registry.sh` + `config.example.yaml` + `systemd` + `SHA256SUMS`).

### Этап 5.7 (ToDo в конце Фазы 5) — Написание полноценной документации и руководства администратора заново с нуля
Переписать с нуля сайт документации (`manuals/index.html`, `manuals/styles.css`, `manuals/images/`) под финальный интерфейс после Фазы 5:
1. **Полное снятие скриншотов с `https://repo.cisec.local` (все страницы и все открывающиеся окна):** снять свежие скриншоты **каждого раздела** и **каждого возможного открывающегося окна / формы / модалки** (создание и редактирование репозиториев `hosted`, `proxy`, `mirroring` по каждому формату, панель Mirroring с Dry-Run / прогрессом / историей, модалка лицензии EPL-2.0, предпросмотры Content Selectors и Cleanup Policies, BlobStore, Загрузка, Поиск, Правила маршрутизации, Вебхуки, Пользователи/Роли/Токены/Анонимный доступ, Настройки прокси/SSL/SMTP/Support ZIP/Live Logs/Read-Only Freeze, окна подтверждения, а также все новые экраны и модалки Фазы 5 — LDAP, S3, новые форматы).
2. **Подробное описание всех окон, полей и пошаговых сценариев:** написать документацию заново с детальным разбором каждого экрана, каждого открывающегося окна и каждого поля, с наглядными примерами заполнения форм и проверкой работы на стороне клиента для каждого типа и формата репозитория.
3. **Размещение `BlobStore` вне дефолтного каталога (отдельные физические диски / точки монтирования, напр. `/opt/mirror`, `/opt/mirror/RedOS`):** задокументировать в `manuals/` и `docs/INSTALLATION.md` обязательное добавление путей в `ReadWritePaths=` через `systemd` drop-in `/etc/systemd/system/artifact-registry.service.d/override.conf` (иначе `ProtectSystem=strict` даёт ошибку `read-only file system`), добавление `RequiresMountsFor=` (защита от старта без смонтированного диска), выдачу `chown artifact-registry:artifact-registry` после `mount -a`, `restorecon -RF` для SELinux и проверку через `systemctl show artifact-registry -p ReadWritePaths -p RequiresMountsFor`.
4. **Штатная очистка `BlobStore` после удаления репозитория:** подробно описать механизм удаления записей БД (`blobstore.cleanup-unused` — удаляет осиротевшие строки из `asset_blobs`, после чего физические файлы остаются до уплотнения) и последовательность задач в *Система → Задачи* (`blobstore.cleanup-unused` → `blobstore.compact` → `blobstore.recalculate`, Cron-расписание, повторный запуск при >5000 `asset_blobs`, почему нельзя чистить `content/` вручную и как правильно удалить пустой `BlobStore` без ошибки использования).
5. **Ссылка на сайт документации в футере Web UI (`AppFooter.tsx`):** после завершения работ по сайту документации (`manuals/`) добавить в нижний колонтитул интерфейса и экрана входа ссылку на него.
