# План рефакторинга — Artifact Registry

- **Дата:** 2026-12-09
- **Основание:** [AUDIT_REPORT.md](AUDIT_REPORT.md) (детальный аудит: ~90 находок — 1 critical, 13 high, 36 medium)
- **Принцип:** исправления идут от угроз данным и доступности к гигиене; каждый этап закрывает связанные находки пакетно и завершается проверкой (`go vet`, `go test ./...`, ручной smoke).

---

## Фаза 0 — Quick Wins: критичные для данных и доступа (1–2 дня)

Цель: устранить риски потери данных, DoS и недоступности без изменения API.

| # | Задача | Закрывает | Файлы |
|---|---|---|---|
| 0.1 | Синхронный `net.Listen` в `Server.Start()`; ошибка бинда → ошибка lifecycle | ARCH-01 | `internal/api/server.go:96-110` |
| 0.2 | `defer recover()` в `executeAsync` планировщика + проверка `ok` из `Registry().Get` | CORE-02 | `internal/scheduler/scheduler.go:483-544` |
| 0.3 | GC-задачи: обрабатывать ошибки выборки (`abort` задачи при `ListAssetsByRepo` err), убрать лимит 4 МБ или исключать репозиторий из GC при превышении; `tag, _ := Exec` → проверка err | CORE-01, BUG-03 | `internal/scheduler/tasks_v1.go:107-120,235-281` |
| 0.4 | rpm-парсер: bounds-check до `make` (`uint64(count)*size <= len(store)-off`) | FMT-01 | `internal/formats/rpm/parser.go:350-373` |
| 0.5 | GPG fail-closed: при `VerifyUpstreamGPG && key==""` — ошибка конфигурации на create/update репозитория | FMT-02 | `internal/formats/apt/mirror.go:67-105`, `rpm/mirror.go:83` |
| 0.6 | OCI proxy blob: стрим во временный файл + сверка SHA-256 с digest до `PutAsset` | FMT-04 | `internal/formats/oci/proxy.go:305-318` |
| 0.7 | `reset-password`: обработка `LoadOrCreateMasterKey` err и `os.WriteFile` err | ARCH-03, BUG-04 | `cmd/artifact-registry/main.go:137-139` |
| 0.8 | Frontend AbortSignal: `signal` в `request<T>()` + проброс `{ signal }` из react-query | FE-01 | `web/src/api/client.ts`, все страницы |

**Критерий приёмки:** `go build ./... && go vet ./... && go test ./...` зелёные; ручная проверка: запуск на занятом порту → процесс падает; зеркалирование с `VerifyUpstreamGPG=true` без ключа → ошибка при создании репозитория; тестовый битый .rpm → 4xx, а не падение.

---

## Фаза 1 — Безопасность и целостность цепочки доверия (3–5 дней)

Цель: закрыть привилегированные обходы и MITM-векторы.

| # | Задача | Закрывает | Файлы |
|---|---|---|---|
| 1.1 | Сверка checksum: загружать Packages/primary.xml только по SHA-256 из подписанного `rel.Files`/repomd | FMT-03 | `apt/mirror.go`, `rpm/mirror.go` |
| 1.2 | PAT scopes: фильтрация прав при построении принципала из `AuthenticatePAT` (или явное помечание декоративным в OpenAPI + UI) | CORE-06 | `internal/security/service.go:1219-1242` |
| 1.3 | PAT-via-Basic: роутить `ar_pat_`-пароли в `AuthenticatePAT` в Basic-ветке | BUG-02 | `internal/api/middleware.go:379-398` |
| 1.4 | XFF: при полном совпадении с доверенными — не переписывать `RemoteAddr`; loopback-доступ к `/metrics` только по адресу пира | ARCH-02 | `internal/api/middleware.go:107-131` |
| 1.5 | Email: санитизация CRLF в subject/prefix/from/to; ошибка при требуемом starttls без расширения | CORE-07, CORE-12 | `internal/email/service.go:144-185` |
| 1.6 | Rate-limit tracker: LRU-вытеснение вместо отказа от новых записей | CORE-09 | `internal/security/ratelimit.go:167-169` |
| 1.7 | Санитизация proxy-конфига: единая функция для list/get/атрибутов; отклонение userinfo в `RemoteURL` при парсинге | CORE-05 | `internal/api/repositories.go`, `internal/repository/manager.go:233-237` |
| 1.8 | `jwt_secret`: при непустом значении требовать `len >= 32` в `Validate` | ARCH-11 | `internal/config/config.go:182-218` |
| 1.9 | OCI token: пиннинг `SigningMethodHS256`; аудит неудачных PAT-попыток | FMT-15, CORE-24 | `oci/token.go`, `api/middleware.go` |
| 1.10 | GPG: хранить passphrase в SecretBox, разблокировать на лету; маскировать приватный ключ в API-ответах | FMT-16 | `internal/gpg/gpg.go` |

**Критерий приёмки:** интеграционные тесты зеркалирования с подменённым индексом → ошибка; PAT со scope read → 403 на запись; `/metrics` недоступен с подделанным XFF.

---

## Фаза 2 — Надёжность и корректность бизнес-логики (3–5 дней)

| # | Задача | Закрывает | Файлы |
|---|---|---|---|
| 2.1 | AllowOnce: `INSERT ... ON CONFLICT DO NOTHING` + RowsAffected внутри транзакции; fail-closed при ошибке запроса | CORE-03, FMT-17 | `internal/repository/content.go:145-151` |
| 2.2 | «once»-задачи: хранить `*time.Timer`, отменять при Delete/Disable/Stop; `RunNow` проверяет `Enabled`; логировать отбрасывание прошедших дат | CORE-04, BUG-06 | `internal/scheduler/scheduler.go` |
| 2.3 | npm publish: выбор версии по имени tarball/`_attachments`, сверка `dist` нужной версии (убрать `break` после первой итерации map) | FMT-06 | `internal/formats/npm/npm.go:410-427` |
| 2.4 | OCI chunked upload: per-upload mutex + атомарный compare-and-set KV; проверка err финального PUT | FMT-08 | `oci/handler.go:313-372`, `blobstore/file/file.go:577-595` |
| 2.5 | Лимиты загрузки: единый `MaxUploadSize` (config) + `http.MaxBytesReader` для apt/rpm/raw/proxy/OCI blob | FMT-05, FMT-09, FMT-10 | `apt.go:249`, `rpm.go:215`, `raw.go`, `proxy.go:396-405`, `oci/handler.go:274` |
| 2.6 | `streamParsePrimaryXML`: счётчик распакованных байтов + cap entries | FMT-11 | `rpm/mirror.go:220-270` |
| 2.7 | Квоты: проверка внутри `PutAsset`/`ChunkedUploader`; логирование неудачного `HardDelete` | FMT-12 | `repository/content.go`, `blobstore/file/file.go` |
| 2.8 | `re_sign`: потоковая подпись вместо `os.ReadFile` всего пакета | FMT-07 | `internal/mirror/service.go:759` |
| 2.9 | Вебхуки/менеджер: проверка имени до `StoreSecret` (или удаление секрета в ветке 23505) | CORE-08 | `webhook/service.go:267-278`, `manager.go:447,478,547` |
| 2.10 | `mapDomainErr`: default → 500 без деталей; доменные ошибки — явно; generic-текст + request_id для внутренних ошибок | BUG-01, CORE-13 | `api/server.go:303`, `bridge.go:118` |
| 2.11 | Regex-фильтры зеркал: валидация при сохранении конфига | FMT-13 | `internal/mirror/filter.go` |
| 2.12 | TrustStore: убрать дублирующий dial-путь; логировать неспарсенные PEM | FMT-18 | `internal/ssl/truststore.go` |

**Критерий приёмки:** конкурентный тест двух PUT при AllowOnce → один 409; отключённая once-задача не выполняется; npm publish multi-version проходит валидацию корректно.

---

## Фаза 3 — Консистентность, API и UX (2–4 дня)

| # | Задача | Закрывает | Файлы |
|---|---|---|---|
| 3.1 | Frontend: debounce 300–500 мс на поиске; синхронизация форм один раз при монтировании (FE-03/04) | FE-02, FE-03, FE-04 | `SearchPage.tsx`, `OperationsPages.tsx` |
| 3.2 | Единый ConfirmDialog для всех разрушающих мутаций | FE-05 | все страницы admin |
| 3.3 | Глобальный onError-тост через MutationCache | FE-06 | `main.tsx` (QueryClientProvider) |
| 3.4 | URL-экранирование: `url.PathEscape` сегментов пути в бэкенде; encodeURIComponent на фронте | CORE-18, FE-07 | `repositories.go`, `content.go`, `search/service.go`, `SearchPage.tsx` |
| 3.5 | LIKE-экранирование `%`/`_` в prefix browse | FMT-19 | `content.go:570-575` |
| 3.6 | Fix мёртвых условий: `RepositoriesPage.tsx:156` (trusted/chain), state domain в PrivilegesPage | FE-10, FE-11 | соответствующие страницы |
| 3.7 | Guard для raw-маршрутов (`s.ops.Cleanup != nil`); SupportZIP: генерация до WriteHeader; лимит аудита | CORE-19, CORE-20 | `api/operations.go` |
| 3.8 | `rows.Err()` и логирование ошибок в циклах выборок | CORE-22 | `content.go`, `search/service.go`, `tasks_v1.go` |
| 3.9 | Browse: staleTime 30–60 с, `refetchOnWindowFocus: false`; enabled-гвард WelcomePage | FE-12, FE-16 | `BrowsePage.tsx`, `WelcomePage.tsx` |
| 3.10 | Freeze-гейт или документированное исключение для rebuild-задач | CORE-26 | `browse.go`, `search/service.go` |
| 3.11 | Сегментный traversal-guard вместо подстроки `..` | CORE-14 | `bridge.go:88-91` |

---

## Фаза 4 — Рефакторинг архитектуры и дублирование (5–8 дней)

| # | Задача | Закрывает |
|---|---|---|
| 4.1 | Shared-слой для apt/rpm: upload-size, verify-gpg, repo-lock, стриминг-парсеры — единственная точка фикса | FMT-21, DUP-01, DUP-02, DUP-03 |
| 4.2 | TTL-кэш принципала с инвалидацией по ролям/revocation (снижение 3-4 SQL на запрос) | CORE-23 |
| 4.3 | `sort.Slice` вместо пузырька в `Manager.List()`; вынос `cloneWithStatus` из-под RLock | CORE-15 |
| 4.4 | Фронтенд: разбить `RepositoriesPage.tsx` (1999 строк), `OperationsPages.tsx` (951), `SecurityPages.tsx` (887) на файл-страницу; shared utils (`formatBytes`, `readCookie`) | FE-08 |
| 4.5 | Типизация: `SearchParams`/`LoginResponse` в client.ts; один канал передачи repository | FE-09 |
| 4.6 | Единый response-capture writer (убрать дубль в middleware.go) | DUP-05 |
| 4.7 | Удалить мёртвый код: алиасы formats, `selector.Evaluate`, `mime.Detect`, `blobMeta`, 3 метода client.ts (см. AUDIT_REPORT §6) | DEAD-01/02/03/05, CORE-27 |
| 4.8 | i18n: либо вынести все строки в ресурсы, либо убрать зависимость (95% мёртвая) | DEAD-06, FE-13 |
| 4.9 | Спул аудита: локальный буфер с повторной попыткой при недоступности БД | CORE-11 |
| 4.10 | ReadTimeout/WriteTimeout для загрузочных роутов; документирование трейдоффа для стриминга | ARCH-16 |

---

## Фаза 5 — Гигиена: сборка, конфиги, документация (1–2 дня)

| # | Задача | Закрывает |
|---|---|---|
| 5.1 | `go mod tidy` + проверка чистоты go.mod в CI | ARCH-08 |
| 5.2 | Makefile: правило `lint`; `PG_BIN` через `pg_config`; `clean` с сохранением `.gitkeep` | ARCH-05 |
| 5.3 | CI-пайплайн (build + vet + test-race + golangci-lint + tsc) | ARCH-05 |
| 5.4 | build-packages.sh: универсальный sed-паттерн версии; PostgreSQL >= 16 в deb-спеке | ARCH-06, BUG-05 |
| 5.5 | Синхронизация примеров конфигов: добавить `server.trusted_proxies`, `server.metrics_public` в configs/ и standalone_install/; выровнять дефолты (password_min_length, cookie_secure, outbound.timeout, fsync_writes, logging.format) | CONTRA-05, CONTRA-06, ARCH-07 |
| 5.6 | Версии: единый источник (`AppVersion`), подстановка в README/примеры/package.json на релизе | CONTRA-01, ARCH-04, FE-14 |
| 5.7 | Документация: `/api/openapi` вместо `/api/openapi.json`; список миграций +00006; EPL-2.0 в ROADMAP; описание «11 задач»; `/api/schemas` | CONTRA-02/03/04/07/10 |
| 5.8 | Унификация systemd-юнитов (PrivateTmp, TimeoutStopSec=35s, hardening-набор) | ARCH-15, CONTRA-09 |
| 5.9 | Down-миграция 00005: удалить mirroring-строки перед восстановлением CHECK | ARCH-13 |
| 5.10 | tsconfig: `noUnusedLocals`/`noUnusedParameters: true` | FE-15 |
| 5.11 | Второй сигнал → форс-выход; rollback с таймаутом `ShutdownTimeout` | ARCH-10 |
| 5.12 | Логирование молчаливых ошибок старта Фазы 8 (truststore, outbound-proxy) | ARCH-09 |
| 5.13 | `GET /api/v1/system/read-only`: закрыть правом или задокументировать публичность | ARCH-12 |
| 5.14 | Пропуск advisory-блокировки: логирование; отличать ошибку лока от занятого лока | CORE-17 |
| 5.15 | Игнорируемые `UpdateSecret`: проброс ошибки пользователю | CORE-21 |

---

## Трассировка: находка → фаза

| Severity | Находки | Фаза |
|---|---|---|
| Critical | FE-01 | 0 |
| High | ARCH-01, CORE-01, CORE-02, FMT-01, FMT-02, FMT-03, FMT-04, FE-02..05, BUG-03, CONTRA-01 | 0–1 |
| Medium | ARCH-02..06, CORE-03..12, FMT-05..12, FE-06..11, BUG-01/02, CONTRA-02/03/05/06/08 | 0–3 |
| Low | остальное | 3–5 |

## Оценка трудозатрат

| Фаза | Оценка | Риск |
|---|---|---|
| 0. Quick wins | 1–2 дня | Низкий (локальные фиксы) |
| 1. Безопасность | 3–5 дней | Средний (scopes — изменение поведения) |
| 2. Надёжность | 3–5 дней | Средний (лимиты — новый конфиг) |
| 3. Консистентность/UX | 2–4 дня | Низкий |
| 4. Рефакторинг | 5–8 дней | Средний/высокий (разбиение страниц, shared-слой) |
| 5. Гигиена | 1–2 дня | Низкий |
| **Итого** | **15–26 дней** | |

## Правила безопасности изменений

1. Каждая фаза — отдельная ветка/PR, зелёный CI перед мержем.
2. Изменения поведенческих контрактов (PAT scopes, fail-closed GPG, лимиты загрузки) — с Release Note в CHANGELOG и обновлением примеров конфигов в том же PR.
3. Миграции БД не менять задним числом — только новые (00007+).
4. Перед Фазой 4 (разбиение файлов) — зафиксировать E2E smoke-сценарии (логин, загрузка, прокси-фетч, зеркалирование, админка).
5. Критические фиксы Фазы 0 — cherry-pick в текущий релизный патч (1.1.7-3).
