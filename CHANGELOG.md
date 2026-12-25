# История изменений (Changelog)

Все значимые изменения в проекте **Artifact Registry** документируются в этом файле.

Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), нумерация версий следует [Semantic Versioning](https://semver.org/lang/ru/).

---

## [Не выпущено] — бэклог `v2.0.0` (Фаза 5) и контейнеризация ZimaOS

### Запланировано в `v2.0.0` (Фаза 5)
- **OpenLDAP / LDAPv3 Realm** (`ldap://`, `StartTLS`, `ldaps://`, маппинг групп → роли RBAC) + ролевая фильтрация событий SSE (`/api/v1/events/stream`) на общей шине `EventBus`.
- **S3BlobStore** (AWS S3, MinIO, Ceph RGW, Yandex Object Storage, Multipart Upload, SSE-S3/KMS).
- **Кластерный HA** (`PostgreSQL LISTEN/NOTIFY` для синхронизации кэшей между несколькими нодами).
- **Air-Gap Transfer:** перенос ПО и обновлений зеркалируемых репозиториев в изолированные закрытые контура (`.arbundle.tar`, режимы `FULL` / `DELTA`, контроль GPG и `SHA-256`, `make release-offline`).
- **Полноценная документация пользователя и администратора:** написание сайта документации (`manuals/`) заново с нуля после Фазы 5 — полное снятие скриншотов всех страниц и всех открывающихся окон/модалок с `https://repo.cisec.local`, детальное описание каждого окна и поля, пошаговые инструкции по каждому типу и формату репозитория, вынесение `BlobStore` на отдельные диски, штатная очистка `BlobStore` после удаления репозитория (`blobstore.cleanup-unused` → `blobstore.compact` → `blobstore.recalculate`) + добавление ссылки на сайт документации в футер Web UI (`AppFooter.tsx`).

### Бэклог (после реализации основного функционала)
- **Docker-образ для ZimaOS:** создание production `Dockerfile`, `deploy/zimaos/docker-compose.yml` (совместимого с каталогами ZimaOS `/DATA/AppData/artifact-registry/`), конфигурирование через переменные окружения `AR_*` и публикация образа в CI для развёртывания на локальном сервере ZimaOS.

---

## [1.1.10-9] — 2026-12-25

### Инфраструктура и CI/CD
- **GitVerse Actions:** переключение `apt` на `mirror.yandex.ru`, упаковка релизных ассетов в `.tar.gz` + `SHA256SUMS.txt` под требования белого списка GitVerse, секрет `GV_API_KEY`, `--retry-all-errors` + fallback `dl.google.com/go/` при загрузке Go.
- **GitHub Actions:** явный SHA-256 checkout (`git init --object-format=sha256` + `fetch --depth=1`) вместо `actions/checkout@v4`.

## [1.1.10-8] — 2026-12-25

### Исправлено
- **Proxy (`rpm`, `apt`, `maven2`, `raw`) и `Browse` UI:** предотвращено кэширование HTML-листингов каталогов (`text/html`) и HTML-заглушек как артефактов (`ProxyFetchOptions.RejectHTML` / `RejectDirRedirect` в `internal/repository/proxy.go`, отсев путей с завершающим `/` в обработчиках форматов). В `web/src/features/browse/BrowsePage.tsx` выбор ассета (`onSelectAsset`) ограничен листовыми узлами (`node.is_leaf`), чтобы не-листовые папки с исторической коллизией `asset_id` продолжали раскрываться как каталоги. Для удаления уже попавших в БД записей без прямого SQL используйте `GET /api/v1/repositories/{name}/browse` (найти `asset_id`) и `DELETE /api/v1/assets/{id}`.

### Инфраструктура и CI/CD
- Добавлены раздельные пайплайны `.gitverse/workflows/` (с публикацией релизов через `https://api.gitverse.ru` и ротацией до 3 последних релизов) и `.github/workflows/` (через `gh release` и ротацией до 3 последних релизов).
- В `.gitea/workflows/release.yml` добавлена ротация до 3 последних не-draft релизов.

---

## [1.1.10-7] — 2026-12-24

### Исправлено и улучшено (по итогам стресс-теста `172.31.6.8`)
- Во всех 5 multipart-обработчиках (`internal/api/repositories.go`, `internal/formats/{pypi,apt,nuget,helm}`) снижен буфер `ParseMultipartForm` с `32 << 20` до **`4 << 20`** и добавлен явный `defer r.MultipartForm.RemoveAll()` (исключена утечка временных файлов в `tmpfs` `/tmp` — на стенде при `16×32 MiB` там оставалось `257 МБ`).
- Настроено выделенное дисковое хранилище временных файлов **`Environment=TMPDIR=/opt/artifact-registry/data/tmp`** в `deploy/packaging/artifact-registry.service`, создание `<data_dir>/tmp` при старте (`internal/app/app.go`) и в упаковке `.deb`/`.rpm` (`deploy/packaging/build-packages.sh`), чтобы временные файлы загрузок и `mirroring` не расходовали RAM `tmpfs`.

---

## [1.1.10-6] — 2026-12-24

### Добавлено и улучшено (по итогам аудита `bottlenecks.md`)
- **P0 (`211b5fe`, `v1.1.10-3`):**
  - потоковый `npm.HandleUpload` во временный файл (хэши `SHA-1`/`SHA-512` и чтение `package/package.json` без `io.ReadAll` на `256 MiB`);
  - `ParseMultipartForm(32<<20)` с выгрузкой остатка на диск и семафором одновременных загрузок (`uploadSem = 8`, `429` + `Retry-After: 5`);
  - Argon2id `m=32 MiB, t=3, p=1` для новых хэшей (обратная совместимость со старыми PHC `m=64 MiB, p=4`), глобальный семафор `4..16`, per-IP лимит одновременных расчётов `2` (`ErrArgonBusy` → `429`) и таймаут ожидания `5 с`;
  - семафоры тяжёлых задач (`heavySem = 2`, `mirrorSem = 1`), `maxConcurrentSyncs = 2` (`429`), rate limit `tasks-run` (`6/мин`), выделенное соединение `pgx.ConnectConfig` для advisory lock **без фолбэка «без блокировки»**.
- **P1 (`fffed0e`, `v1.1.10-4`):**
  - `otter`-кэш горячих метаданных прокси (`metaCache`, 10 000 записей, TTL до `60 с`, инвалидация по `CacheToken`, `InvalidateRepository` и событиям `asset.stored`/`asset.deleted`, Prometheus hit/miss);
  - keyset-пагинация поиска (`k:...`) для `SearchComponents` и `SearchAssets` с обратной совместимостью по offset-токенам (`internal/search/cursor_test.go`);
  - outbound `MaxConnsPerHost: 64`, `ResponseHeaderTimeout: 30s`, отдельный `downloadClient` (`DoStream`, `Timeout: 0`) для скачивания тел в `ProxyEngine` и `mirror.Fetcher`;
  - бенчмарк хэшей (`hash_bench_test.go`: 4 хэша `112.87 MB/s` vs SHA-256 `291.63 MB/s`; все 4 оставлены для совместимости `apt`/`maven2`/`mirror`/`search`);
  - дефолт `database.max_conns` поднят с `25` до `40` + Prometheus-метрики пула `artifact_registry_db_pool_*`.
- **P2 (`0e9f5bf`, `v1.1.10-5`):**
  - кэширование SPA `index.html` в памяти с `ETag`/`If-None-Match` (`304`) и `Cache-Control: no-cache`;
  - таймаут `5 с` и логирование числа восстановленных строк в `RecoverInterruptedRuns`;
  - `http.Server.MaxHeaderBytes = 32 KiB` и лимиты API (`search` `60/мин`, `mirror-sync` `6/мин`, `auth-logout` `30/мин`);
  - лимит одновременных SSE-подписчиков `maxSSESubscribers = 200` (`503` при превышении) и `internal/events/bus_test.go`;
  - шаблон ротации логов `deploy/packaging/artifact-registry.logrotate` (установлен в `/etc/logrotate.d/artifact-registry` на стенде `172.31.6.8`).
- **Индексы и упаковка (`v1.1.10-6`):**
  - SQL-миграция **`00007_search_keyset_indexes.sql`** (составные B-tree индексы `idx_search_keyset_modified` и `idx_assets_keyset_updated` под keyset-сортировку поиска; миграция Фазы 5 перенесена на `00008_v2_extensions.sql`);
  - шаблон `/etc/logrotate.d/artifact-registry` включён в `.deb` и `.rpm` пакеты (`deploy/packaging/build-packages.sh`);
  - по результатам `gosec` (Security Gate) дополнительно снижен буфер `ParseMultipartForm` до `32 << 20` в `internal/formats/pypi/pypi.go` и `internal/formats/apt/apt.go`;
  - в `docs/ROADMAP.md` и `docs/SESSION_HANDOFF.md` добавлен ToDo Фазы 5 по декомпозиции крупных файлов (>950 строк).

---

## [1.1.10-2] — 2026-12-22

### Исправлено (ошибка `HTTP 500` при редиректах `mirror.yandex.ru` → `*.cdn.yandex.net`)
- **Выявленная причина:** при `dnf update` через `redos-proxy` (`https://mirror.yandex.ru/redos`) небольшие файлы (`repomd.xml`, `primary.xml.zst`, `other.xml.zst`) отдавались напрямую (`200 OK`), а крупные `filelists.xml.zst` (`47,6 МБ` и `108,7 МБ`) уходили двойным `302`-редиректом на `*.cdn.yandex.net` (`cdnr7loqnowhi4ce7djb.svc.cdn.yandex.net` → `cloudcdn-*.cdn.yandex.net`), где запрос блокировался с `HTTP 403`. В [internal/repository/proxy.go](internal/repository/proxy.go) неожиданные не-`2xx`/`404`/`5xx` ответы upstream не оборачивались в `ErrUpstreamUnavailable` (поэтому `WriteDomainHTTPError` отдавал **`500 Internal Server Error`** вместо `502 Bad Gateway`), а в лог писался исходный `url` вместо фактического `final_url` после редиректов.
- **Исправление в [internal/repository/proxy.go](internal/repository/proxy.go):**
  - во всех логах ошибок (`5xx`, неожиданные статусы, ошибки трансформации и сохранения тела) добавлено поле **`final_url`** (`resp.Request.URL.String()`);
  - неожиданные HTTP-статусы upstream (`403`, `407`, `429` и т.д.) и `context.DeadlineExceeded` при потоковой записи тела оборачиваются в `ErrUpstreamUnavailable` (с указанием конечного хоста без query-параметров) → честный **`HTTP 502 Bad Gateway`** вместо `500`.
  - *(Практическая рекомендация для `redos-proxy`: использовать официальный `https://repo2.red-soft.ru/redos`, отдающий `filelists.xml.zst` напрямую `200 OK` без редиректа на CDN, либо разрешить `*.cdn.yandex.net` на корпоративном прокси.)*
- **Дополнительные исправления по итогам живой проверки на стенде (`172.31.6.8`):**
  - в `doProbe` ([internal/repository/upstream_check.go](internal/repository/upstream_check.go)) исправлена запись `DurationMs` (именованный возврат `(out probeOutcome)`, чтобы `defer` не писал в локальную копию структуры);
  - для коротких официальных образов Docker Hub добавлена нормализация префикса `library/` при проверке манифеста (`alpine:3.21` → `library/alpine:3.21`).

### Добавлено
- **Реальная проверка доступности upstream по получению контента (`POST /api/v1/repositories/{name}/check-upstream`):**
  - В [internal/httpclient/client.go](internal/httpclient/client.go) добавлен `DoWithRedirectTrace` (с сохранением Anti-SSRF, SSL TrustStore, корпоративного прокси и сбросом `Authorization` на чужих хостах).
  - В [internal/repository/upstream_check.go](internal/repository/upstream_check.go) реализована проверка для **`proxy`** и **`mirroring`** по всем **11 форматам** (`rpm`, `apt`, `pypi`, `npm`, `oci`, `maven2`, `helm`, `nuget`, `go`, `cargo`, `raw`) без изменения кэша и `BlobStore`: чтение реальных метаданных (до `512 КБ`) и пробные `Range: bytes=0-63` запросы к крупным/CDN-файлам (ловят `302 → 403` на `filelists.xml.zst`, `files.pythonhosted.org`, `static.crates.io`, S3/CloudFront слоях Docker/OCI и чартах Helm). Для `hosted` возвращается `400 Bad Request`.
  - В Web UI ([RepositoriesPage.tsx](web/src/features/admin/RepositoriesPage.tsx), [UpstreamCheckModal.tsx](web/src/features/admin/repositories/UpstreamCheckModal.tsx)) добавлены кнопка-иконка (`Activity`) в строке каждого `proxy`/`mirroring`-репозитория и кнопка «Проверить upstream» в карточке деталей с модалкой (общий статус, HTTP-коды, байты, задержка, цепочка редиректов `→`, `Content-Type`, ошибки и кнопка повтора).
  - Добавлены unit-тесты в [internal/repository/proxy_test.go](internal/repository/proxy_test.go) (`302 → 403` → `502` + `final_url`, отказ для `hosted`, детекция `302 → 403` на `filelists.xml.zst`, `Range 206` и все 10 остальных форматов).
- **Косметическое оформление портала:**
  - Добавлены брендовые иконки [web/public/favicon.ico](web/public/favicon.ico) (мультиразмерный `16×16`/`32×32`/`48×48`) и [web/public/favicon.svg](web/public/favicon.svg) в сине-бежевой палитре логотипа.
  - В [web/index.html](web/index.html) заголовок вкладки изменён на **«Портал корпоративного репозитория»**.
- Версия синхронизирована до **`1.1.10-2`**; собран RPM-пакет `dist/artifact-registry-1.1.10-2.x86_64.rpm` (`SHA256SUMS-1.1.10-2`) и проверен на лабораторном стенде `172.31.6.8`.

---

## [1.1.10-1] — 2026-12-21

### Исправлено и улучшено
- **`POST /api/v1/security/tokens` (`409 Conflict` вместо `500`):** добавлена ошибка `security.ErrTokenExists` при нарушении уникальности имени PAT (`pgconn.PgError` `23505`) и маппинг на `HTTP 409 Conflict` в `mapDomainErr`.
- **Снижение шума `404` в `registry.log`:** в `requestLoggingMiddleware` ([internal/api/middleware.go](internal/api/middleware.go)) ответы `404 Not Found` на `GET`/`HEAD` для `/repository/*` понижены с `WARN` до `DEBUG` (штатные проверки родительских модулей `go get` и preflight `cargo publish`).
- Добавлен unit-тест `TestRepository404LoggedAtDebugAndTokenExists409`; версия синхронизирована до **`1.1.10-1`**.

---

## [1.1.10] — 2026-12-21

### Добавлено (форматы `go` и `cargo`)
- **Формат `go` (`internal/formats/gomod/`):**
  - Поддержка `hosted` и `proxy` по протоколу `GOPROXY`: `@v/list`, `@v/<ver>.info`, `@v/<ver>.mod`, `@v/<ver>.zip`, `@latest`.
  - Case-encoding/decoding путей модулей (`!a` ↔ `A`), разбор `go.mod` и валидация `<module>@<ver>/...` внутри `.zip` с лимитами записей и размера, semver-сортировка и задача **`go.rebuild-index`**.
- **Формат `cargo` (`internal/formats/cargo/`):**
  - Поддержка `hosted` и `proxy` по стандарту **Sparse HTTP Registry (RFC 2789)**: `config.json` (с `auth-required` и кэшированием upstream `dl`), JSONL-индекс (`/1/`, `/2/`, `/3/<c>/`, `/<ab>/<cd>/`), скачивание `.crate`, бинарная публикация `PUT /api/v1/crates/new`, `DELETE .../yank`, `PUT .../unyank`, поиск `GET /api/v1/crates?q=`.
  - В `internal/api/middleware.go` добавлена поддержка прямого токена `Authorization: ar_pat_...` (без префикса `Bearer `) для `cargo login` / `cargo publish`.
  - Парсер корневого `Cargo.toml` из `.crate` для загрузки через Web UI и задача **`cargo.rebuild-index`**.
- **Ядро и Web UI:**
  - Расширен `internal/mime` (`.crate`, `.mod`, `.info` + magic bytes gzip для `.crate`).
  - Обновлены `Layout`, `WelcomePage`, `RepositoriesPage`, `UploadPage`, `SearchPage` и `PoliciesPages` (итого **11 форматов**).
  - Синхронизирована версия **`1.1.10`** в коде, `web/package.json` и примерах конфигураций.

---

## [1.1.9] — 2026-12-21

### Добавлено (Этап 5.4 — форматы `maven2`, `helm` classic и `nuget` v3)
- **Формат `maven2` (`internal/formats/maven2/`):**
  - Поддержка `hosted` и `proxy`, парсинг координат GAV и timestamped `SNAPSHOT`, политики версий (`RELEASE` / `SNAPSHOT` / `MIXED`) и структуры (`STRICT` / `PERMISSIVE`), разбор `pom.xml` с наследованием `<parent>`.
  - Автоматическая генерация `maven-metadata.xml` (уровня артефакта и `SNAPSHOT`-версии), `archetype-catalog.xml` и контрольных сумм `.md5`/`.sha1`/`.sha256`/`.sha512`.
  - Новые фоновые задачи планировщика: **`maven.rebuild-metadata`** и **`maven.remove-snapshots`** (`retention_days`, `min_retained`, `remove_if_released`).
- **Формат `helm` classic (`internal/formats/helm/`):**
  - Поддержка `hosted` и `proxy`, извлечение и валидация корневого `Chart.yaml` из `.tgz` (с защитой от path traversal и лимитами чтения), расчёт `SHA-256` `digest` и генерация классического `index.yaml`.
  - `PUT` загрузка, ChartMuseum-совместимый `POST /api/charts` (multipart/raw), `GET /api/charts`, `DELETE /api/charts/{name}/{version}` и перезапись upstream URL при проксировании `index.yaml`.
  - Новая фоновая задача планировщика: **`helm.rebuild-index`**.
- **Формат `nuget` v3 (`internal/formats/nuget/`):**
  - Поддержка `hosted` и `proxy`, Service Index (`/v3/index.json`), `PackageBaseAddress/3.0.0` (`v3/flatcontainer`), `RegistrationsBaseUrl` (`v3/registration`), `SearchQueryService` (`v3/search`), `PackagePublish/2.0.0` (`PUT/DELETE /api/v2/package`).
  - Потоковый парсер `.nuspec` внутри `.nupkg` (ZIP) с лимитами записей и размера XML.
  - Аутентификация по заголовку **`X-NuGet-ApiKey`** в `internal/api/middleware.go` (маппинг на PAT / User Token с rate limiting и аудитом).
- **Ядро и Web UI:**
  - Расширен `internal/mime` (`.jar`, `.war`, `.ear`, `.pom`, `.nupkg`, `.snupkg`, `.nuspec`, `.sha512`), в `handleComponentUpload` добавлена передача multipart-полей `Fields` для Maven GAV.
  - Обновлены `Layout`, `WelcomePage`, `RepositoriesPage` (включая `version_policy`/`layout_policy`), `UploadPage` (формы GAV/Helm/NuGet), `SearchPage` и `PoliciesPages` (`Content Selectors`).
  - Ролевая фильтрация событий SSE на общей шине `EventBus` перенесена в этап **OpenLDAP / LDAPv3 Realm**.
  - Синхронизирована версия **`1.1.9`** в коде, `web/package.json` и примерах конфигураций.

---

## [1.1.8-8] — 2026-12-21

### Исправлено (безопасность)
- **Запрет анонимного доступа к SSE `/api/v1/events/stream`:** в `handleSSE` ([internal/api/server.go](internal/api/server.go)) добавлена проверка `p.Anonymous` (возврат `401 Unauthorized`), чтобы при включённом анонимном доступе неавторизованные клиенты не получали внутренние события `log.entry`, `task.*`, `repository.*`, `asset.*` и `mirror.sync`.
- В [web/src/App.tsx](web/src/App.tsx) подписка `EventSource('/api/v1/events/stream')` ограничена условием `isAuth` (вместо `canEnterApp`), чтобы анонимные пользователи не запускали цикл повторных `401`-запросов в браузере.
- Расширен тест `TestSSEStreamingThroughMiddleware` проверкой `401` для `Anonymous: true` принципала; синхронизирована версия **`1.1.8-8`** в коде и примерах конфигов.

---

## [1.1.8-7] — 2026-12-21

### Исправлено
- **SSE-поток `/api/v1/events/stream` (`500 streaming unsupported`):** устранена регрессия, внесённая в `v1.1.8-5` при переводе `errorCaptureWriter` ([internal/api/middleware.go](internal/api/middleware.go)) на встраивание интерфейса `chi middleware.WrapResponseWriter`, который скрывает `http.Flusher`. Восстановлен метод `Flush()` (с fallback на `http.NewResponseController(rw.WrapResponseWriter).Flush()` для вложенных обёрток вроде `basicWriter`), добавлен регрессионный тест `TestSSEStreamingThroughMiddleware` (неавторизованный `401`, `httptest.ResponseRecorder` и реальный HTTP/1.1 поток с доставкой живых событий).
- Синхронизирована версия **`1.1.8-7`** в `internal/api/server.go`, `internal/config/config.go`, `web/package.json`, `web/package-lock.json` и примерах конфигураций.

---

## [1.1.8-6] — 2026-12-14

### Гигиена сборки, конфигов, эксплуатации и документации (аудит Этап 5)

- **Сборка, зависимости и CI (`T5.1`):**
  - Выполнен `go mod tidy` с реклассификацией прямых зависимостей из `// indirect`.
  - В `Makefile` добавлена цель `lint`, автоопределение `PG_BIN` через `pg_config --bindir` и сохранение `web/dist/.gitkeep` в `clean` / `web-build`.
  - В `deploy/packaging/build-packages.sh` шаблон подстановки `User-Agent` сделан независимым от ветки `1.1.x`, а минимальная зависимость PostgreSQL выровнена до `>= 16`.
  - В `web/tsconfig.json` включены `noUnusedLocals` и `noUnusedParameters` (очищены 24 неиспользуемых импорта в компонентах SPA); версия в `web/package.json` и `package-lock.json` синхронизирована с `1.1.8-6`.
  - Добавлен CI-пайплайн проверки PR и ветки `main` ([.gitea/workflows/ci.yml](.gitea/workflows/ci.yml)): проверка чистоты `go.mod`/`go.sum`, `tsc -b --noEmit`, `vite build`, `npm audit`, `go vet`, сборка и `go test -race`.
- **Конфиги, systemd, жизненный цикл и API (`T5.2`):**
  - Примеры конфигураций (`configs/config.example.yaml`, `deploy/packaging/config.yaml.example`, `docs/standalone_install/config.yaml`) и `internal/config/config.go` синхронизированы: добавлены `server.trusted_proxies` и `server.metrics_public`, обновлены `user_agent` (`Artifact-Registry/1.1.8-6`) и согласованы дефолты (`password_min_length`, `outbound.timeout`).
  - Унифицированы `systemd`-юниты (`deploy/systemd/artifact-registry.service`, `deploy/packaging/artifact-registry.service`, `docs/standalone_install/artifact-registry.service`): `TimeoutStopSec=35s`, `PrivateTmp=true`, `EnvironmentFile`, единый hardening.
  - В `internal/app/app.go` добавлено логирование ошибок Фазы 8 (`ReloadTrustStore`, чтение/применение `http_proxy`); в `cmd/artifact-registry/main.go` повторный `SIGINT`/`SIGTERM` форсирует завершение процесса (`os.Exit(130)`); в `internal/app/lifecycle.go` откат при сбое запуска ограничен `ShutdownTimeout` (`SetRollbackTimeout`).
  - В `internal/scheduler/scheduler.go` добавлено логирование пропуска `pg_try_advisory_lock` при ошибке пула и разделена обработка ошибки запроса блокировки и занятого лока; в `internal/scheduler/tasks_v1.go` уточнено описание `blobstore.cleanup-unused` и комментарий о 10+1 встроенных задачах.
  - В `internal/database/migrations/00005_mirroring.sql` исправлена `down`-миграция (удаление `mirroring`-строк до восстановления `CHECK`-ограничения).
  - Эндпоинт `GET /api/v1/system/read-only` в `internal/api/server.go` закрыт правом `ar:settings:read` (`TestSystemReadOnlyRequiresPermission`).
- **Документация (`T5.3`):**
  - Актуализированы [readme.md](readme.md), [docs/INSTALLATION.md](docs/INSTALLATION.md), [docs/standalone_install/README.md](docs/standalone_install/README.md), [docs/ROADMAP.md](docs/ROADMAP.md), [docs/TECHNICAL_SPEC_GO.md](docs/TECHNICAL_SPEC_GO.md) и [docs/SESSION_HANDOFF.md](docs/SESSION_HANDOFF.md): версия `v1.1.8-6`, Go `1.27.4`, миграции `00001`–`00006`, `/api/openapi` и `/api/schemas`, `EPL-2.0`, `goose + pgx/v5`, 11 задач планировщика и описание `blobstore.cleanup-unused`.

---

## [1.1.8-5] — 2026-12-10

### Изменено и рефакторинг (аудит Этап 4 — архитектура, производительность и очистка кода)

- **Shared-слой APT/RPM и планировщик (`T4.1`):**
  - Создан пакет `internal/formats/shared/pkghelpers.go` (`RepoLockMap`, `OpenCompressedReader`, `CheckUpstreamGPGPreflight`, `FetchAndVerifyDetachedGPG`, `VerifyMetadataDigest`, `LoadOrBackfillProxyKV`), устраняющий дублирование логики в `internal/formats/apt/` и `internal/formats/rpm/`.
  - В `internal/scheduler/tasks_v1.go` задачи `apt.rebuild-metadata` и `rpm.rebuild-metadata` объединены через `registerRebuildMetadataTask`.
- **Ядро, производительность, аудит и HTTP (`T4.2`):**
  - В `internal/repository/manager.go` (`List`) пузырьковая сортировка O(n²) заменена на `sort.Slice`.
  - В `internal/security/service.go` добавлен TTL-кэш принципала (`10s`, лимит `2048` записей) для `VerifySessionJWT` с мгновенной инвалидацией при `RevokeSessionJWT`, смене пароля, управлении пользователями, ролями, привилегиями и правами anonymous.
  - В `internal/security/service.go` добавлен локальный JSONL-буфер `audit-spool.jsonl` и `FlushAuditSpool` на случай временной недоступности PostgreSQL при `RecordAudit`.
  - В `internal/api/middleware.go` и `internal/api/server.go` кастомная обёртка ответа заменена на `errorCaptureWriter` поверх `chi middleware.NewWrapResponseWriter`; добавлен `bodyReadTimeoutMiddleware` (`30s` для API / `15m` для загрузок с сбросом deadline) при сохранении стриминга без `WriteTimeout` для загрузок и SSE.
- **Декомпозиция фронтенда и контракты API (`T4.3`):**
  - Монолитные страницы разбиты на модули: `web/src/features/admin/operations/*`, `web/src/features/admin/security/*` и `web/src/features/admin/repositories/{UpstreamTLSChecker,MirrorSyncPanel}.tsx`.
  - Типы API вынесены в `web/src/api/types.ts` (добавлены `SearchParams`, `LoginResponse`, унифицирован `uploadComponent`), общие утилиты — в `web/src/utils/format.ts` (`formatBytes`, `encodeAssetDownloadURL`, `splitCSV`), `ApiDocsPage.tsx` переведён на экспорт `getCSRFCookie`.
- **Удаление мёртвого кода (`T4.4`):**
  - Удалены `internal/formats/plugin.go`, неиспользуемый тип `blobMeta` в `manager.go`, неиспользуемый `selector.Evaluate`/`EvalTarget`, публичный экспорт `mime.Detect` (`detect`), неиспользуемые методы `getSystemInfo`/`listFormats`/`deleteComponent` из `client.ts` и 13 неиспользуемых ключей из `web/src/i18n/ru.json`.

---

## [1.1.8-4] — 2026-12-10

### Исправлено (аудит Этап 3 — консистентность API/БД и UX)

- **Консистентность API, БД и парсинга (`T3.2`):**
  - В `internal/repository/bridge.go` (`hasPathTraversal`) проверка traversal переведена на по-сегментный разбор: легитимные имена вида `file..name.zip` больше не блокируются, а `..`, `%2e%2e`, `\` и NUL отклоняются.
  - В `internal/repository/content.go`, `internal/search/service.go` и `internal/api/repositories.go` введён `BuildDownloadURL` с `url.PathEscape` для сегментов пути; `NormalizeAssetPath` отклоняет управляющие символы (`\r`, `\n`, control chars); в `ListAssetsByRepo` добавлено экранирование `\`/`%`/`_` для `LIKE ... ESCAPE '\'`.
  - В `internal/repository/content.go` (`ListComponents`, `GetComponent`) и `internal/search/service.go` (`SearchComponents`) устранено проглатывание ошибок `Query`/`Scan`/`rows.Err()`.
  - В `internal/api/operations.go`, `internal/support/support.go` и `internal/security/service.go` регистрация `POST /api/v1/cleanup-policies/dry-run` защищена проверкой `s.ops.Cleanup != nil`, `SupportZIP` формируется в буфер до отправки `200 OK` с проверкой ошибок закрытия архива, а лимит `ListAuditLogs` расширен до `2000`.
  - В `internal/repository/browse.go`, `internal/search/service.go` и `internal/database/database.go` добавлен nil-безопасный freeze-гейт `Freeze.CheckWritable()` для `RebuildRepository`.
  - В `internal/formats/rpm/parser.go` поле `RPMMetadata.Epoch` переведено с `int32` на `uint64` для исключения отрицательного переполнения при `epoch >= 2^31`.
  - В `internal/repository/browse.go` (`UpsertAssetNode`) запись узлов обёрнута в транзакцию с корректным пропуском `SQLSTATE 23503` при удалённом до асинхронного flush репозитории/ассете.
- **Frontend UX и исправления UI (`T3.1`):**
  - Добавлены общие компоненты [ConfirmDialog.tsx](web/src/components/ConfirmDialog.tsx) (подтверждение всех операций удаления, отзывов токенов и `DELETE`-запросов в `ApiDocsPage`) и [Toast.tsx](web/src/components/Toast.tsx) с глобальным `MutationCache.onError` в `web/src/main.tsx`.
  - В `web/src/features/search/SearchPage.tsx` добавлен debounce 400 мс и по-сегментный `encodeURIComponent` для ссылок скачивания; аналогичное экранирование добавлено в `web/src/features/browse/BrowsePage.tsx` вместе со `staleTime: 45_000` и `refetchOnWindowFocus: false` для `TreeBranch`.
  - В `web/src/features/admin/OperationsPages.tsx` формы `HTTPProxyPage` и `EmailSMTPPage` синхронизируются с данными один раз без затирания редактируемого ввода при refetch; исправлен `applyEnvProxy`; в системном журнале (`Live Logs`) выводится полная дата и время записи (`toLocaleString('ru-RU')`).
  - В `web/src/features/admin/RepositoriesPage.tsx` исправлено противоречивое условие отображения TLS-цепочки, в `SecurityPages.tsx` (`PrivilegesPage`) выделен отдельный state `domain`, а в `WelcomePage.tsx` добавлен `enabled`-гвард для запроса репозиториев.

---

## [1.1.8-3] — 2026-12-10

### Исправлено (аудит Этап 2 — надёжность бизнес-логики, конкурентность и лимиты)

- **Атомарность и конкурентность (`T2.1`, `T2.3`):**
  - В `internal/repository/content.go` (`PutAsset`, `LinkExistingBlob`) политика `WritePolicyAllowOnce` сделана fail-closed и атомарной внутри транзакции (`INSERT ... ON CONFLICT DO NOTHING`).
  - В `internal/formats/apt/apt.go` добавлена per-repo блокировка `lockRepo` вокруг `recordProxyReleaseMetadata` для устранения гонки чтения/записи KV.
  - В `internal/formats/npm/npm.go` (`resolveNPMAttachmentVersion`) выбор версии при `npm publish` детерминирован по `dist.tarball` / `<pkg>-<ver>.tgz` с проверкой `dist.shasum` / `dist.integrity` именно выбранной версии.
  - В `internal/blobstore/file/file.go` и `internal/formats/oci/handler.go` добавлены per-upload mutex (`uploadLocks`), проверка ошибки `AppendUpload` при финальном `PUT`, откат коммита blob при сбое `LinkExistingBlob` и отмена прежнего `*time.Timer` при перепланировании `once`-задач в `internal/scheduler/scheduler.go`.
  - В `internal/scheduler/scheduler.go` добавлена проверка `Enabled` (`ErrTaskDisabled`) в `RunNow` и логирование невалидных/просроченных `once`-задач.
  - В `internal/httpclient/client.go` (`dialValidatedIPs`) исправлена гонка между отправкой победившего соединения в `winCh` и вызовом `cancel()`.
- **Лимиты и защита от исчерпания ресурсов (`T2.4`):**
  - Введён единый лимит `repository.DefaultMaxArtifactBytes` (`4 GiB`) и `NewLimitedUploadReader` (`ErrPayloadTooLarge`) для `apt`, `rpm`, `raw`, `proxy` и `http.MaxBytesReader` для OCI blob uploads (`POST`/`PATCH`/`PUT`).
  - В `internal/repository/content.go` и `internal/blobstore/file/file.go` добавлены проверки `QuotaStatus` (`ErrQuotaExceeded`).
  - В `internal/formats/rpm/mirror.go` добавлены ограничения распакованного размера и числа записей (`streamParsePrimaryXMLWithLimits`: `512 MiB` / `500_000` записей).
  - В `internal/mirror/` и форматах `rpm`/`apt` исключена полная буферизация пакетов в RAM через `os.ReadFile`: парсинг метаданных выполняется потоково из временного файла.
- **Ошибки, секреты, фильтры и TrustStore (`T2.5`):**
  - В `internal/api/server.go`, `internal/api/operations.go` и `internal/repository/bridge.go` ветки `default` возвращают обобщённый `500` с серверным логированием; ошибка `403` в `bridge.go` больше не раскрывает имя требуемого права.
  - В `internal/webhook/service.go`, `internal/repository/manager.go` и `internal/email/service.go` добавлен откат сохранённых секретов при ошибке создания и проброс ошибки `UpdateSecret`.
  - В `internal/mirror/filter.go` и `internal/mirror/service.go` добавлена валидация regex-фильтров (`ValidateFilters`) перед dry-run и синхронизацией.
  - В `internal/ssl/truststore.go` удалён обходной `tls.DialWithDialer` из `ImportFromHost` (обязателен Anti-SSRF `httpClient`) и добавлено логирование некорректных PEM-сертификатов в `BuildCertPool`.

---

## [1.1.8-2] — 2026-12-10

### Безопасность (Аудит — Этап 1: Целостность цепочки доверия и периметр)
- **Сверка контрольных сумм индексов зеркал (`internal/formats/apt/mirror.go`, `rpm/mirror.go`, `FMT-03`):** скачиваемые `Packages*` и метаданные `repodata/*` (`primary.xml*` и др.) обязательно проверяются по SHA-256/хешу из подписанных `InRelease`/`Release` и `repomd.xml` до парсинга (`TestMirrorDiscoverIndexChecksumMismatch`, `TestMirrorDiscoverRepomdChecksumMismatch`).
- **Защита `X-Forwarded-For` и `/metrics` (`internal/api/middleware.go`, `server.go`, `ARCH-02`):** при цепочке XFF, полностью состоящей из доверенных прокси, `RemoteAddr` не переписывается; доступ к `/metrics` по loopback разрешён только при фактическом loopback peer-IP и отсутствии proxy-заголовков (`TestTrustedRealIPAllTrustedChainPreservesPeer`).
- **PAT scopes, PAT-via-Basic и пиннинг HS256 (`internal/security/rbac.go`, `service.go`, `middleware.go`, `oci/token.go`, `CORE-06`, `BUG-02`, `FMT-15`, `CORE-24`):**
  - Внедрена фильтрация прав токена по `scopes` (`FilterPermissionsByScopes`: `"*"`, `"read"`, `"write"`, паттерны `ar:...`).
  - Basic-аутентификация с паролем `ar_pat_*` направляется в `AuthenticatePAT` с rate-limit/lockout и аудитом ошибок `auth.pat.failed`.
  - В `VerifySessionJWT` и `oci/token.go` зафиксирован строгий метод подписи `HS256` (`TestOCIAuthenticateRequestRejectsHS512`).
- **Конфигурация, почта, rate-limiter и GPG (`internal/api/repositories.go`, `repository/manager.go`, `email/service.go`, `security/ratelimit.go`, `config/config.go`, `gpg/gpg.go`, `apt.go`, `rpm.go`, `CORE-05`, `CORE-07`, `CORE-09`, `CORE-12`, `ARCH-11`, `FMT-16`):**
  - Единая санитизация `sanitizeRepository` для `list`/`get`, запрет `user:pass@` в `RemoteURL`.
  - Отклонение `CR`/`LF`/`NUL` в адресах email, санитизация заголовков и ошибка при отсутствии `STARTTLS` в режиме `tls_mode=starttls`.
  - Вытеснение просроченных и старейших записей в `AuthProtector` при достижении `maxTrackerEntries`.
  - Валидация минимальной длины (`>= 32`) явно заданного `security.jwt_secret`.
  - Сохранение зашифрованного приватного GPG-ключа с passphrase в `SecretBox` и разблокировкой на лету (`SignDetachedArmoredWithPassphrase`, `SignCleartextWithPassphrase`).

---

## [1.1.8-1] — 2026-12-10

### Исправлено (Аудит — Этап 0: Quick Wins)
- **Синхронный старт HTTP-сервера (`internal/api/server.go`, `ARCH-01`):** `Server.Start()` выполняет `net.Listen` (и проверяет `tls.LoadX509KeyPair` при TLS) синхронно до запуска горутины, пробрасывая ошибку занятого порта в 9-фазный lifecycle (`TestServerStartPortConflict`).
- **Восстановление после паник в планировщике (`internal/scheduler/scheduler.go`, `tasks_v1.go`, `CORE-02`):** в `executeAsync` добавлен `defer recover()` с переводом выполнения в статус `failed` (`TestExecuteAsyncPanicRecovery`); в `apt.rebuild-metadata` и `rpm.rebuild-metadata` проверяется наличие плагина.
- **Защита GC и фоновой очистки от потери данных (`internal/scheduler/tasks_v1.go`, `CORE-01`, `BUG-03`):** добавлена обработка ошибок в `oci.gc-unreferenced-blobs`, `blobstore.cleanup-unused` и `logs.cleanup`, убран срез `4 MiB` на чтении OCI-манифеста (лимит `64 MiB` с безопасным пропуском репозитория при превышении).
- **Защита парсера RPM от OOM (`internal/formats/rpm/parser.go`, `FMT-01`):** добавлены проверки границ и верхний предел `maxRPMArrayElements` до аллокации в `readStringArray` и `readInt32Array` (`TestRPMParserBoundsCheck`).
- **Fail-closed для GPG-верификации зеркал (`internal/repository/manager.go`, `apt/mirror.go`, `rpm/mirror.go`, `FMT-02`):** запрещено сохранение и запуск синхронизации `mirroring` при `verify_upstream_gpg=true` и пустом `upstream_gpg_key` (`TestNormalizeBaseConfigMirrorGPGFailClosed`, `TestMirrorDiscoverGPGFailClosed`).
- **Верификация SHA-256 блобов в OCI Proxy (`internal/formats/oci/proxy.go`, `FMT-04`):** скачивание блобов с upstream стримится во временный файл с проверкой `sha256` до записи в `PutAsset` (`TestFetchVerifiedUpstreamBlob`).
- **Обработка ошибок в `reset-password` (`cmd/artifact-registry/main.go`, `ARCH-03`, `BUG-04`):** проверяются ошибки `LoadOrCreateMasterKey` и `os.WriteFile`.
- **Отмена запросов на фронтенде (`web/src/api/client.ts`, `web/src/features/*`, `FE-01`):** read-методы `api` принимают `AbortSignal`, все `useQuery` пробрасывают `{ signal }`; в `UpstreamTLSChecker` добавлена защита от `setState` после размонтирования.

---

## [1.1.7-2] — 2026-12-08

### Безопасность (Hardening и Security Gate)
- **Защита аутентификации и Argon2id DoS (`internal/security/ratelimit.go`, `server.go`, `oci/token.go`, `npm.go`, `middleware.go`):**
  - Добавлен `AuthProtector`: per-IP rate limiting (`20/мин`) на эндпоинтах логина (`POST /api/v1/auth/login`, `PUT .../-/user/org.couchdb.user:*`, `GET/POST /v2/token`), временная блокировка (`5` ошибок за `15 мин` на `(IP, username)` и `20` ошибок на `IP` со статусом `429 Too Many Requests`), а также семафор параллелизма Argon2id (`8..32` слотов) для предотвращения CPU/RAM-истощения; добавлен unit-тест `TestAuthProtectorLockoutAndRecovery`.
- **Защита парсера `.deb` и архивов (`internal/formats/apt/deb.go`, `pypi/parser.go`, `npm.go`, `deb_test.go`):**
  - Добавлены жёсткие лимиты размера `control.tar.*` (`64 MiB` сжато / `128 MiB` распаковано) и `io.LimitReader` на потоковое чтение tar-архивов PyPI/npm (защита от OOM и decompression bomb); добавлен тест `TestParseDebRejectsOversizedControlHeader`.
- **Сетевое и HTTP-усиление (`middleware.go`, `server.go`, `bridge.go`, `operations.go`, `repositories.go`, `pypi.go`, `apt.go`, `email/service.go`, `config.go`):**
  - Заменено безусловное доверие `X-Forwarded-For`/`X-Real-IP` на `trustedRealIPMiddleware` со списком `server.trusted_proxies` (по умолчанию `127.0.0.1/32`, `::1/128`); `extractRemoteIP` в `HTTPBridge` и HSTS `X-Forwarded-Proto` также используют доверенный контекст.
  - Эндпоинт `/metrics` закрыт от внешнего интернета (`metricsAccessMiddleware`: разрешён для loopback или с правом `ar:settings:read`, либо при явном `server.metrics_public: true`).
  - Включён строгий заголовок `Content-Security-Policy` для `/api/docs*`, запрещён `Access-Control-Allow-Credentials: true` при wildcard CORS `"*"`, проброшен `CookieSecure` на `auth-logout`, добавлен `http.MaxBytesReader` (`2 GiB`) для multipart-загрузок, экранировано имя файла в `Content-Disposition` CSV-экспорта и нормализован trailing-slash редирект в PyPI.
  - Исходящие SMTP-подключения (`internal/email/service.go`) переведены на `httpclient.Client.DialContext` с проверкой Anti-SSRF.
  - В `.gitea/workflows/release.yml` добавлены обязательные шаги Security Gate (`npm audit --audit-level=high`, `go vet`, `go test -race`, `govulncheck`), а в `deploy/packaging/build-packages.sh` добавлена корректная сборка RPM/DEB для версий с релизным суффиксом (`1.1.7-2`).

### Исправлено и улучшено
- **Редактирование мягкой квоты `BlobStore` в Web UI и API (`BlobStoresPage.tsx`, `client.ts`, `internal/api/server.go`):**
  - В таблицу `BlobStore` добавлена кнопка редактирования квоты (`Pencil`) и режим правки квоты в форме (переиспользование существующего `PUT /api/v1/blobstores/{name}` через новый метод `api.updateBlobStore`); в столбце *Квота* отображаются тип и лимит квоты (в том числе при статусе «Превышена»).
  - Добавлены клиентская и серверная валидация `soft_quota` (`normalizeAndValidateSoftQuota`: проверка допустимого типа `spaceUsedQuota`/`spaceRemainingQuota`, положительного лимита и сброса `limit: 0` при отключении квоты), публикация SSE-события `blobstore.changed` при обновлении и unit-тест `TestUpdateBlobStoreQuotaSchemaValidation` (`internal/api/blobstores_test.go`).
- **Автономная документация REST API и раздел «Документация по системе» (`internal/api/apidocs.go`, `ApiDocsPage.tsx`, `SystemDocsPage.tsx`):**
  - В закрытом контуре страница `/api/docs` больше не обращается к внешнему CDN (`unpkg.com`): отдаётся полностью автономный локальный интерфейс OpenAPI 3.1 (`/api/docs` + `/api/docs.js`), совместимый со строгой CSP `script-src 'self'`.
  - В Web UI страница *REST API (OpenAPI)* переведена на встроенный автономный интерактивный обозреватель эндпоинтов (с поиском, тегами, раскрытием `$ref`-схем и отправкой запросов), а в главное левое меню добавлен раздел **«Документация»** (`/docs`) для интерактивной справки по системе.
- **Объединение журналов и улучшение UI (`OperationsPages.tsx`, `WelcomePage.tsx`, `Layout.tsx`, `SecurityPages.tsx`, `internal/support/support.go`):**
  - Разделы «Логи и Support ZIP» и «Журнал аудита» объединены на одну страницу **«Журналы системы»** с двумя вкладками (*Системный журнал (Live Logs)* и *Журнал аудита*) и кнопкой **«Выгрузить журналы в ZIP»**; в Support ZIP дополнительно включаются `audit_logs.json` и хвост `registry.log`.
  - На главной странице убрано упоминание `на Go 1.27 + PostgreSQL`, заголовок форматов обновлён на *«Система поддерживает следующие форматы репозиториев:»*; режим `Read-Only (Freeze)` переименован в **«Режим обслуживания системы»**.
- **SSL TrustStore и Outbound HTTP Proxy (`internal/httpclient/client.go`, `internal/ssl/truststore.go`, `internal/api/operations.go`, `OperationsPages.tsx`):**
  - Исправлен импорт сертификата по сети (`ImportFromHost`): добавлен разбор полных URL со схемой (`https://registry.npmjs.org` и др., порт `:443` по умолчанию), подключение через корпоративный HTTP/HTTPS прокси (`CONNECT`-туннель, из UI-настроек или `HTTPS_PROXY`/`HTTP_PROXY`) и импорт CA-сертификатов цепочки; добавлена поддержка многосертификатных PEM-бандлов в `AddPEM`.
  - Для `safeDialContext` разрешено подключение к явно настроенному прокси-серверу в приватной подсети (при сохранении безусловной блокировки адресов облачных метаданных).
  - В `GET/PUT /api/v1/system/http` и на странице *HTTP Прокси* добавлено отображение обнаруженных системных переменных окружения (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`) с кнопкой подстановки в ручную конфигурацию.
  - Миграция `00006_ssl_cert_metadata.sql`: в таблицу `ssl_certificates` добавлены `source_type`, `source_target`, `note`, `created_by`, а в `SSL TrustStore` — отображение роли (`Root CA` / `Intermediate CA` / `Leaf`), SAN-доменов, источника, автора, просмотр PEM и редактирование примечания (`PUT /api/v1/security/ssl-certificates/{id}`).
  - Добавлен эндпоинт `POST /api/v1/security/ssl-certificates/check` (`VerifyHostTLS`) и встроенная кнопка **«Проверить цепочку TLS»** в форме создания/редактирования `proxy` и `mirroring` репозиториев (`RepositoriesPage.tsx`) с пошаговой проверкой доверия и импортом недостающего CA / сертификата в 1 клик.
- **Планирование и ADR (`docs/adr/ADR-001-dependency-firewall.md`, `docs/ROADMAP.md`):**
  - Зафиксировано архитектурное решение `ADR-001` по подсистеме превентивной защиты цепочки поставок (`Dependency Firewall / Security Gate`) и добавлена **Фаза 6** в дорожную карту.

---

## [1.1.6] — 2026-12-07

### Исправлено
- **Редактирование и создание репозиториев в Web UI (`RepositoriesPage.tsx`, `client.ts`):**
  - Исправлено несовпадение имени JSON-поля при отправке `PUT /api/v1/repositories/{name}`: вместо `clear_routing` теперь передаётся `clear_routing_rule` в соответствии со структурой `UpdateRepositoryRequest` и строгой JSON-схемой `huma/v2` (`additionalProperties: false`). Устраняет ошибку `422 Unprocessable Entity (validation failed: unexpected property body.clear_routing)` при изменении URL или любых настроек существующего репозитория.
  - Исправлен выбор `BlobStore` по умолчанию при создании репозитория: если хранилища `default` нет в списке (или список загружается асинхронно), состояние `blobStore` и отправляемый `blob_store_name` автоматически синхронизируются с первым доступным хранилищем в списке без необходимости вручную переключать выпадающий список.
  - Добавлен unit-тест `TestUpdateRepositoryRequestSchemaValidation` (`internal/api/repositories_test.go`), проверяющий валидацию схемы `huma/v2` для `proxy` и `mirroring` репозиториев.
- **Установщик пакетов `.rpm` / `.deb` (`deploy/packaging/setup-instance.sh`):**
  - Добавлено автоопределение каталогов PostgreSQL (`/usr/bin`, `/usr/local/bin`, `/usr/pgsql-{18,17,16,15}/bin`) с явным вызовом `psql` и `pg_isready` и добавлением найденного каталога в `PATH`. Устраняет сбой автонастройки БД при установке на РЕД ОС / RHEL с пакетами `postgresql*-server` (PGDG), где `psql` находится в `/usr/pgsql-<ver>/bin` и не входит в дефолтный `PATH` скриптлета `dnf`/`rpm`.
  - Исправлено регулярное выражение `sed -i -E` для `pg_hba.conf` (`(ident|peer)` вместо `(ident\|peer)`).
- **Редактирование задач планировщика (`internal/api/operations.go`, `internal/scheduler/scheduler.go`, `OperationsPages.tsx`, `client.ts`):**
  - Добавлен эндпоинт `PUT /api/v1/tasks/{id}` (`tasks-update`), подключена кнопка редактирования (карандаш) и форма правки существующих задач в *Система → Задачи* (имя, тип, расписание `manual`/`interval`/`cron`, переключатель `Включена` и JSON-параметры `properties`, например `{"blobstore": "..."}`).
- **Обновление дерева обзора (`BrowsePage.tsx`, `internal/repository/browse.go`):**
  - В `BrowseService.ListNodes` признак папки (`is_leaf: false`) теперь определяется по наличию дочерних узлов в `browse_nodes` (`!has_children && asset_id != nil`), а в `DeleteAssetNode` удаление узла с потомками очищает только `asset_id`/`component_id`. Устраняет блокировку раскрытия каталога (напр. `8.0/`), если по этому же пути был случайно закэширован индексный HTML/документ-ассет; в `BrowsePage.tsx` папка с собственным `asset_id` раскрывает дерево и показывает карточку ассета.
  - Сериализован `BrowseService.flushNow()` через `flushMu`, чтобы чтение `ListNodes` дожидалось завершения активной пачечной записи `browse_nodes` в БД.
  - В `TreeBranch` (`BrowsePage.tsx`) добавлены `staleTime: 0` и `refetchOnWindowFocus: true` (свежие загруженные пакеты появляются сразу при возврате в раздел «Обзор»), а ошибки запроса дерева теперь выводятся явно вместо ложного сообщения о пустом репозитории.

---

## [1.1.5] — 2026-12-07

### Добавлено
- **Установочные пакеты `.deb` и `.rpm` (`deploy/packaging/`):**
  - Добавлена сборка пакетов `artifact-registry_<ver>_amd64.deb` (Astra Linux / Debian / Ubuntu) и `artifact-registry-<ver>-1.x86_64.rpm` (РЕД ОС / RHEL / Rocky) с установкой в `/opt/artifact-registry`, автоматической настройкой `systemd` (`artifact-registry.service`), зависимостями PostgreSQL (`+ contrib`) и автоинициализацией локальной БД (`setup-instance.sh`).
  - В комплекте полностью задокументированный `/opt/artifact-registry/config.yaml` (описание всех секций и параметров, значения по умолчанию и соответствующие `AR_*` переменные окружения).
  - В CI/CD релизный пайплайн (`.gitea/workflows/release.yml`) добавлена автоматическая сборка и публикация `.deb` и `.rpm` пакетов (и их `.sha256`) вместе со статическим бинарником `artifact-registry-linux-amd64`.

### Исправлено
- **Анонимный доступ и выход из учётной записи (`AnonymousPage.tsx`, `Layout.tsx`, `App.tsx`, `server.go`):**
  - На странице **Безопасность → Анонимный доступ** добавлено предупреждение при выключенном глобальном переключателе и кнопки «Выбрать все» / «Снять все»; при нажатии **«Сохранить права доступа»** с выбранными репозиториями глобальный анонимный доступ включается автоматически (исключает ситуацию, когда права репозиториям выданы, но `anonymous.enabled` остался `false`).
  - После нажатия **«Выйти»** при включённом анонимном доступе пользователь перенаправляется на `/browse` со списком доступных анонимных репозиториев вместо экрана входа с запросом пароля.
  - Исправлен `guard` защищённых маршрутов в `App.tsx`: при включённом анонимном доступе неавторизованный переход на админ-страницы перенаправляет на `/welcome`, а не на `/login`.
  - Для `index.html` в `handleSPA` выставлен заголовок `Cache-Control: no-cache`, чтобы браузер не кэшировал устаревший SPA-манифест после обновления бинарника.
  - На главной странице (`WelcomePage.tsx`) скрыты сводные карточки статистики хранилища и репозиториев для неавторизованных/анонимных пользователей (чтобы не отображать нули и прочерки без прав доступа к `BlobStore`).

---

## [1.1.4] — 2026-12-07

### Исправлено и улучшено
- **Интерактивный футер Web UI (`AppFooter.tsx`, `Layout.tsx`, `AuthPages.tsx`):**
  - Название лицензии `«Eclipse Public License - v 2.0»` стало кликабельным и открывает модальное окно с полным текстом лицензии EPL-2.0 (переключение между справочным русским переводом и официальным английским текстом) и кнопкой подтверждения ознакомления **«Прочитал»**.
  - Имя разработчика **«Нехорошев М.В.»** стало кликабельным и по нажатию раскрывает контактный e-mail (`sysop200@cisec.ru`) со ссылкой `mailto:` и кнопкой копирования.
- **Staggered Happy Eyeballs в `internal/httpclient/client.go`:**
  - В `safeDialContext` / `dialValidatedIPs` реализован параллельно-ступенчатый перебор проверенных IP-адресов с шагом `250 мс` и приоритетом IPv4 (после полной Anti-SSRF проверки всех записей DNS). Устраняет 15-секундные таймауты при обращении к CDN-репозиториям вроде `pypi.org` и `files.pythonhosted.org`, когда часть IP из DNS-ротации недоступна. Добавлен unit-тест `TestDialValidatedIPsStaggeredFallback`.
- **Поддержка PEP 658 (`.whl.metadata`) в `internal/formats/pypi/pypi.go`:**
  - `handleProxyPackage` (`resolveProxyPackageTarget`) теперь резолвит запросы `<package>.whl.metadata` современных клиентов `pip` (23.3+ / 25.x) через сохранённый URL пакета в `format_kv` (`files.pythonhosted.org`) с кэшированием как `pypi_metadata` (устраняет `404 Not Found` при проксировании PyPI). Добавлен unit-тест `TestResolveProxyPackageTargetPEP658`.

---

## [1.1.3] — 2026-12-04

### Добавлено
- **Комбинированная генерация сниппетов подключения и автоопределение подпутей для `APT` и `RPM` Proxy:**
  - В `APTConfig` и `RPMConfig` (`internal/repository/types.go`, форма создания/редактирования в `RepositoriesPage.tsx`) добавлено опциональное поле `subpaths` для объединения нескольких подрепозиториев под общим `remote_url` (например, `repository-main`, `repository-extended` для Astra Linux или `x86_64/os`, `x86_64/updates` для РЕД ОС).
  - Реализовано автоопределение реальных источников из кэша `InRelease` / `Release` (`apt_proxy_sources` в `format_kv`, парсинг `Codename`/`Suite`/`Components` с поддержкой fallback-сканирования уже закэшированных ассетов) и `*/repodata/repomd.xml` (`rpm_proxy_sources` в `format_kv`) через `ContextualSnippetBuilder` (`internal/repository/plugin.go`).
  - Для `APT` и `RPM` добавлена генерация подсказок аутентификации (`/etc/apt/auth.conf.d/<repo>.conf` и `username`/`password` в `.repo`) при закрытом анонимном доступе к репозиторию (`CanAnonymousReadRepo`).
- **Навигация по форматам в левом меню «Обзор» (`Layout.tsx`, `BrowsePage.tsx`):**
  - Под пунктом **«Обзор»** добавлено подменю форматов (`RAW`, `APT`, `RPM`, `PyPI`, `npm`, `OCI`) со счётчиками репозиториев: выбор «Обзор» показывает все репозитории, а выбор формата фильтрует список через `/browse?format=<fmt>`.

### Исправлено
- **`isAPTMetadataPath` (`internal/formats/apt/apt.go`):** проверка путей метаданных теперь учитывает `/dists/` в подпутях (по аналогии с `/repodata/` в `rpm.go`), благодаря чему `InRelease`/`Packages` объединённого прокси корректно обновляются по `metadata_max_age_minutes`.

---

## [1.1.2] — 2026-12-03

### Изменено
- **Футер Web UI (`Layout.tsx`, `AuthPages.tsx`):** добавлена информационная строка в нижней части интерфейса и экрана входа с указанием лицензионной политики (`Eclipse Public License - v 2.0`) и сведений о разработчике (`Нехорошев М.В, e-mail: sysop200@cisec.ru`).

---

## [1.1.1] — 2026-12-03

### Добавлено
- **Динамический Anti-SSRF whitelist в Web UI и API (`GET/PUT /api/v1/system/http`):**
  - В раздел **Система → Исходящий HTTP/HTTPS Прокси и Anti-SSRF** добавлено поле **«Разрешённые приватные IP / CIDR-подсети (Anti-SSRF whitelist)»** (например, `10.227.5.52/32`, `10.0.0.0/8`, `192.168.0.0/16`) для каскадного проксирования и зеркалирования внутренних серверов без правки `config.yaml` и перезапуска сервиса.
  - Белый список валидируется через `httpclient.ParseCIDRs`, сохраняется в `system_settings`, объединяется со статическим `outbound.allow_private_cidrs` из `config.yaml` (который отображается в UI для справки) и применяется на лету; адреса облачных метаданных (`169.254.169.254`, `169.254.170.2`, `100.100.100.200`, `fd00:ec2::254`) по-прежнему заблокированы безусловно.
- **Сквозное структурированное логирование HTTP-запросов, ошибок и паник (`slog` → файл + Web UI Live Logs + Support ZIP):**
  - В `internal/api/middleware.go` добавлены `requestLoggingMiddleware` (логирует `5xx` как `ERROR`, `4xx` как `WARN` с коротким фрагментом текста ошибки, `2xx`/`3xx` как `DEBUG` с исключением рекурсивного опроса `/api/v1/system/logs`) и `slogRecovererMiddleware` (логирует паники со стеком в `slog.Error`).
  - Расширено логирование ошибок upstream в `ProxyEngine` (`internal/repository/proxy.go` — Anti-SSRF, сетевые/TLS-сбои, `5xx`, неожиданные `4xx`, отказ при блокировке без кэша), `OCI Proxy` (`internal/formats/oci/proxy.go`) и `Mirroring` (`internal/mirror/service.go` — ошибки `DryRun`, ошибки загрузки пакетов, статус `failed` теперь пишется на уровне `ERROR`).

### Исправлено
- **Сериализация ошибок в Web UI *Диагностика и логи* и `recent.log` (`Support ZIP`):** в `support.TeeHandler` атрибуты типа `error` теперь преобразуются в строку (`.Error()`), вместо пустого объекта `{}` при JSON-сериализации.
- **HTTP-статус блокировки Anti-SSRF:** `repository.WriteDomainHTTPError` и `oci/proxy.go` теперь возвращают корректный `403 Forbidden` при срабатывании `ErrSSRFBlocked` / `ErrMetadataAccess` вместо `400 Bad Request` / `502 Bad Gateway`.
- **Подсветка уровней в Web UI *Диагностика и логи*:** строки `ERROR` и `WARN` визуально выделяются цветом.

---

## [1.1.0] — 2026-11-30

### Добавлено
- **Новый тип репозитория `mirroring` (полное локальное зеркалирование для `rpm` и `apt`):**
  - Миграция БД `00005_mirroring.sql` (`repositories.type` расширен значением `'mirroring'`, таблица истории запусков `mirror_sync_runs`).
  - Движок зеркалирования `internal/mirror/` с блокировкой на репозиторий, инкрементальным диффом по `(path, sha256)`, пулом параллельных воркеров (`1..16`), ограничением пропускной способности (МБ/с), ретраями, потоковой проверкой `SHA-256`/`SHA-1`, проверкой свободного места и квот `BlobStore`, остановкой (`cancel`) и авто-восстановлением прерванных запусков после рестарта.
  - Драйверы **RPM** (`internal/formats/rpm/mirror.go`: разбор `repomd.xml`, опциональная GPG-верификация `repomd.xml.asc`, потоковый разбор `primary.xml.{gz,zst,xz,bz2}`) и **APT** (`internal/formats/apt/mirror.go`: `InRelease`/`Release`/`Release.gpg`, GPG-верификация, потоковый разбор `Packages.{xz,gz,bz2}` по дистрибутиву, компонентам и архитектурам).
  - **Два режима подписи метаданных:**
    - `re_sign` — фильтрация пакетов (архитектуры, `exclude_debuginfo`, `exclude_source`, `include_regex`, `exclude_regex`, `keep_last_n_versions`) и пересборка индексов с подписью собственным локальным GPG-ключом;
    - `upstream_verbatim` — точное зеркало 1-в-1 с оригинальными индексами и GPG-подписями вендора (с запретом пакетных фильтров для целостности оригинальных метаданных).
  - **Безопасный переключатель `prune`:** по умолчанию выключен (сохраняет локально пакеты, удалённые вендором на upstream); при включении удаляет устаревшие пакеты **только** при завершении синхронизации без единой ошибки (`error_count == 0`).
  - **Предпросмотр объёма (`Dry-Run`):** оценка числа и объёма новых/пропускаемых/удаляемых пакетов и свободного места на диске до старта загрузки.
  - **Строгий режим Read-Only** для клиентов: `PUT`/`POST`/`PATCH`/`DELETE` в `/repository/{mirror}/...` блокируются с `403 Forbidden`.
  - **REST API и Cron:** эндпоинты `POST /mirror/dry-run`, `POST /mirror/sync`, `POST /mirror/stop`, `GET /mirror/runs`, live-события SSE (`mirror.sync`), встроенная задача планировщика `repository.mirror-sync` (всего 11 встроенных задач).
  - **Web UI (`RepositoriesPage.tsx`):** создание и редактирование `mirroring`-репозиториев, панель управления синхронизацией с Dry-Run, живым прогресс-баром, кнопкой остановки и таблицей истории запусков.
- **Редактирование существующих репозиториев в Web UI:** полноценная форма редактирования параметров репозитория (описание, `online`, `write_policy`, настройки `proxy`/`mirroring`, политики очистки, правила маршрутизации, выделенный порт OCI и др.) без пересоздания.
- **Инструкции подключения ОС и пакетных менеджеров в разделе «Обзор» (`BrowsePage.tsx`):** при выборе репозитория сразу отображаются готовые команды/конфиги подключения (`apt`, `dnf`/`yum`, `pip`/`twine`, `npm`, `docker`/`helm`, `curl`).
- **Описания привилегий и ролей в RBAC (`SecurityPages.tsx`):** прокручиваемые таблицы «Привилегия / Назначение» и «Роль / Назначение» с поиском и понятным описанием прав.
- **IP-адрес клиента в Журнале аудита (`AuditLog`):** автоматический захват IP (`X-Forwarded-For` / `X-Real-IP` / `RemoteAddr`) в `authMiddleware` → `RecordAudit` и отдельный столбец **IP** в веб-интерфейсе (`Дата / Время`, `Пользователь`, `IP`, `Действие`, `Объект`, `Статус`).
- **Документация для публикации:** подробный [readme.md](readme.md) с 13 скриншотами интерфейса (`docs/images/`), актуализированные [docs/INSTALLATION.md](docs/INSTALLATION.md), [docs/PREPROD_TESTING_PLAN.md](docs/PREPROD_TESTING_PLAN.md), [docs/install-artifact-registry.sh](docs/install-artifact-registry.sh), [docs/ROADMAP.md](docs/ROADMAP.md) и [docs/SESSION_HANDOFF.md](docs/SESSION_HANDOFF.md).

### Изменено
- **Улучшенная навигация в разделе «Обзор» (`BrowsePage.tsx`):** убран выпадающий список `<select>`; на корневом уровне `/browse` в левой панели сразу отображается список всех доступных репозиториев (с бейджами формата/типа и фильтром), по клику на репозиторий открывается его дерево файлов с кнопкой возврата **← Все репозитории**.
- **Лицензия проекта:** переход с MIT на **Eclipse Public License v2.0 (`EPL-2.0`)** — файл [LICENSE](LICENSE) оформлен на двух языках (официальный английский текст + справочный перевод на русский).

### Исправлено и усилено (Безопасность)
- **Строгий гранулярный анонимный доступ (RBAC):**
  - роль `anonymous` больше не получает wildcard-право на все репозитории;
  - добавлен неотключаемый фильтр `security.FilterAnonymousReadOnlyPermissions` (только `read`/`browse` на явно разрешённые репозитории);
  - добавлены эндпоинты `GET/PUT /api/v1/security/anonymous/repositories`, автоматическая миграция старой роли `anonymous` при старте, роут-гарды в SPA (`App.tsx`), полная очистка кэша `React Query` при выходе, а также проверки прав доступа в `handleGetGPGKey` и `handleSSE`.

---

## [1.0.0] — 2026-11-27

Первый промышленный релиз **Artifact Registry** (единый статический Go-бинарник `CGO_ENABLED=0` + встроенный React 19 SPA + PostgreSQL 16+).

### Добавлено
- **Фундамент и хранение (Фаза 1):**
  - CLI (`serve`, `migrate`, `reset-password`, `version`), конфигурация `koanf/v2` (`Defaults → YAML → AR_* ENV`), 9-фазный `LifecycleManager`, встроенные миграции PostgreSQL `goose/v3` (`00001_core_storage` … `00004_operations`).
  - `FileBlobStore` с атомарной записью, chunked uploads, soft-delete, compaction, пересчётом метрик и квотами.
  - Локальная безопасность: `Argon2id`, `AES-256-GCM` (`SecretBox` с `master.key`), JWT HttpOnly Cookie + `revoked_jwts`, CSRF, персональные User Tokens / PAT, RBAC (`ar:<domain>:<format>:<repo>:<action>`), принудительная смена начального пароля `admin`, журнал аудита `audit_logs`.
  - REST API `chi/v5` + `huma/v2` (OpenAPI 3.1 на `/api/docs`, RFC 7807), `/healthz`, `/readyz`, `/metrics` (Prometheus), EventBus + SSE `/api/v1/events/stream`.
  - Встроенный русскоязычный React 19 + TypeScript + Vite 6 + Tailwind v4 SPA (светлая сине-бежевая и тёмная темы).
- **Движок репозиториев, базовые форматы и поиск (Фаза 2):**
  - Поддержка типов `hosted` и `proxy` (`ProxyEngine` с `singleflight`, TTL/ETag `304`, отрицательным кэшем `otter`, автоблокировкой и stale fallback), Anti-SSRF `DialContext` в `internal/httpclient`, `HTTPBridge` (`Range` 206, `304`, `?describe=json`).
  - Форматы **`raw`**, **`apt`** (`.deb`, индексы `Packages.{gz,xz}`, `Release`, GPG-подпись `InRelease`/`Release.gpg`) и **`rpm`** (`.rpm`, `repodata`, GPG-подпись `repomd.xml.asc`).
  - Дерево обзора `BrowseNode` и полнотекстовый поиск PostgreSQL (`TSVECTOR` + `pg_trgm`) с фильтрацией RBAC на уровне SQL.
- **Приоритетные форматы экосистем (Фаза 3):**
  - **`pypi`** (PEP 503 HTML, PEP 691 JSON, `twine upload`, разбор `.whl`/`.tar.gz`, proxy с перезаписью ссылок).
  - **`npm`** (обычные и `@scope/package`, packument JSON, `dist-tags`, `npm login`/`publish`/`unpublish`, search, proxy).
  - **`docker` / `oci`** (единый Docker Registry v2 + OCI Distribution v1.1: Path-routing + динамические выделенные порты `OCIListenerManager`, встроенный `/v2/token` Bearer JWT, chunked uploads, cross-repo mount, Helm OCI и `referrers`, Docker Hub/GHCR proxy).
- **Политики, планировщик и эксплуатация (Фаза 4):**
  - **Content Selectors (CSEL)** с безопасной компиляцией в SQL и предпросмотром.
  - **Routing Rules** (`ALLOW`/`BLOCK`, RE2) с принудительной проверкой в `HTTPBridge` (`403 Forbidden`).
  - **Cleanup Policies** (возраст публикации, давность скачивания, regex, `retain_last_n`) + Preview и CSV Dry-Run.
  - **Cron Scheduler** (`robfig/cron/v3` + `pg_try_advisory_lock`) с 10 встроенными задачами обслуживания и live-логами по SSE.
  - **Custom SSL TrustStore** (горячая перезагрузка `RootCAs` и импорт с хоста), **Outbound HTTP Proxy**, **Email (SMTP)**, **Webhooks** (HMAC-SHA256), **Live Log Viewer** с динамическим `slog.LevelVar`, **Support ZIP** с авто-маскированием секретов `***REDACTED***`, **Read-Only Freeze**.
- **Эксплуатационная документация и скрипты:**
  - `docs/INSTALLATION.md`, `docs/PREPROD_TESTING_PLAN.md`, `docs/install-artifact-registry.sh` (установка, обновление, `clean --drop-db`, `reinstall`, `status`), `deploy/systemd/artifact-registry.service`.
