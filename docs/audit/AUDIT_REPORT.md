# Детальный отчёт архитектурного аудита — Artifact Registry

- **Дата аудита:** 2026-12-09
- **Аудируемый проект:** `artifact-registry` (Go 1.27 бэкенд + React 19/TypeScript SPA, версия кода `1.1.7-2`)
- **Методология:** параллельное мультиагентное ревью (5 агентов: архитектура, ядро бэкенда, форматы/хранилище, фронтенд, мёртвый код/противоречия) + независимая верификация ключевых находок ведущим аудитором по первоисточникам. Аудит выполнялся в режиме read-only — код не изменялся.
- **Охват:** ~95 Go-файлов (`cmd/`, `internal/`), 23 файла фронтенда (`web/src`), 6 SQL-миграций, конфигурации (`configs/`, `deploy/`, `docs/standalone_install/`), документация (README, CHANGELOG, ROADMAP, TECHNICAL_SPEC, ADR-001), systemd-юниты, Makefile, CI-скрипты.

---

## 1. Исполнительное резюме

### 1.1 Общая оценка

Проект демонстрирует **зрелую слоистую архитектуру**: композиционный корень сосредоточен в `internal/app`, домен не зависит от HTTP-слоя, 9-фазный lifecycle с graceful shutdown, параметризованные SQL-запросы повсеместно, RBAC + freeze-режим гейтят записи, аудит фиксируется на административных действиях, HTTP-паники перехватываются. Сильные стороны: Anti-SSRF на уровне `DialContext` с защитой от DNS-rebinding, constant-time сравнение паролей, атомарный tmp+rename в blobstore, singleflight во всех прокси-путях, лимиты на распаковку deb-control-архивов.

Однако аудит выявил **~90 уникальных дефектов**, из которых критичные сосредоточены не в структуре, а в **операционных деталях и целостности данных**:

1. **Цепочка доверия зеркал GPG обнуляется** — скачанные индексы пакетов не сверяются с подписанными контрольными суммами (FMT-03), верификация fail-open при пустом ключе (FMT-02).
2. **OOM/DoS в rpm-парсере** — аллокация памяти до bounds-check из атакуемого файла (FMT-01).
3. **Cache poisoning в OCI-прокси** — blob кэшируется без сверки SHA-256 с digest (FMT-04).
4. **Потеря данных в GC-задачах** — игнор ошибок выборки приводит к удалению всех блобов репозитория при сбое БД (CORE-01/BUG-03).
5. **Неудачный бинд порта не останавливает сервис** — systemd считает процесс живым (ARCH-01).
6. **Паника фоновых задач убивает весь процесс** — нет recover в горутине планировщика (CORE-02).
7. **PAT scopes декоративны** — токен с scope «только read» имеет полный доступ (CORE-06).
8. **TOCTOU в политике AllowOnce** и «once»-задачи выполняются после отключения (CORE-03/04).

### 1.2 Статистика находок

| Область | Critical | High | Medium | Low | Info | Итого |
|---|---:|---:|---:|---:|---:|---:|
| Архитектура / инфраструктура (ARCH) | 0 | 1 | 4 | 10 | 0 | 15 |
| Бэкенд: ядро (CORE) | 0 | 2 | 10 | 15 | 0 | 27 |
| Бэкенд: форматы/хранилище (FMT) | 0 | 4 | 8 | 8 | 1 | 21 |
| Фронтенд (FE) | 1 | 4 | 6 | 5 | 0 | 16 |
| Мёртвый код (DEAD) | — | — | — | — | — | 6 |
| Противоречия (CONTRA) | — | 1 | 5 | 4 | — | 10 |
| Скрытые баги (BUG) | — | 1 | 3 | 2 | — | 6 |
| Дубли кода (DUP) | — | — | — | — | — | 5 |

> Часть находок пересекается между областями (например, CORE-01 ≡ BUG-03, CORE-03 ≡ FMT-17, ARCH-03 ≡ BUG-04) — в разделах даны перекрёстные ссылки. Находка ARCH-14 (отсутствие очистки `revoked_jwts`) была **опровергнута** при верификации — задача `logs.cleanup` (`tasks_v1.go:281`) удаляет истёкшие токены.

### 1.3 Топ-10 рисков (приоритет исправления)

| # | ID | Severity | Суть | Файл |
|---|---|---|---|---|
| 1 | FMT-03 | High | Индексы зеркал не сверяются с подписанными checksum → MITM | `internal/formats/apt/mirror.go`, `rpm/mirror.go` |
| 2 | FMT-01 | High | OOM-аллокация из атакуемого .rpm до bounds-check | `internal/formats/rpm/parser.go:350-373` |
| 3 | FMT-02 | High | GPG-верификация fail-open при пустом ключе | `internal/formats/apt/mirror.go:67-105` |
| 4 | FMT-04 | High | OCI blob кэшируется без сверки SHA-256 | `internal/formats/oci/proxy.go:305-318` |
| 5 | CORE-01 | High | GC-задача удаляет все блобы при ошибке выборки | `internal/scheduler/tasks_v1.go:235-257` |
| 6 | CORE-02 | High | Паника задачи кладёт весь процесс (нет recover) | `internal/scheduler/scheduler.go:483-544` |
| 7 | ARCH-01 | High | Неудачный бинд порта → сервис «живой», но мёртвый | `internal/api/server.go:96-110` |
| 8 | FE-01 | Critical | Ни один запрос фронтенда нельзя отменить (нет AbortSignal) | `web/src/api/client.ts:504-546` |
| 9 | CORE-06 | Medium | PAT scopes сохраняются, но никогда не применяются | `internal/security/service.go:1219-1242` |
| 10 | ARCH-02 | Medium | Подмена IP через XFF → loopback-доступ к /metrics | `internal/api/middleware.go:107-131` |

---

## 2. Архитектурное ревью (ARCH)

### 2.1 Сводка

Композиционный корень в `internal/app`; `internal/api` импортируется только из `cmd/` и `internal/app` — обратных зависимостей домена на HTTP нет. 9 фаз lifecycle соответствуют README §3.3; graceful shutdown в обратном порядке с откатом при неудачном старте. SQL-миграции консистентны с кодом (`repositories.type` CHECK расширяется до `mirroring` в 00005; `TypeMirroring` существует). Три примера конфигов покрывают поля `config.go`, JWT-секрет при пустом значении выводится из `master.key`. Проблемы — в эксплуатационных деталях: асинхронный `ListenAndServe`, паника `reset-password`, подмена IP через XFF, дрейф документации по версиям, отсутствие CI.

### 2.2 Находки

**[ARCH-01] High | lifecycle/эксплуатация | `internal/api/server.go:96-110`** *(верифицировано)*
`ListenAndServe` выполняется в горутине, ошибка бинда только логируется, `Start()` всегда возвращает `nil` → `StartAll` завершается, `ready=true`, systemd (`Type=simple`, `Restart=on-failure`) считает сервис живым, хотя он ничего не слушает и не перезапустится.
*Рекомендация:* синхронный `net.Listen` до возврата из `Start()` с пробросом ошибки в lifecycle.

**[ARCH-02] Medium | безопасность | `internal/api/middleware.go:107-131` + `server.go:1246`** *(верифицировано)*
Если все элементы XFF оказались доверенными прокси, в `resolved` остаётся крайний левый (клиент-контролируемый) элемент; при типичной неверной конфигурации nginx атакующий шлёт `X-Forwarded-For: 127.0.0.1` и получает loopback-доступ к `/metrics` через `metricsAccessMiddleware`.
*Рекомендация:* при полном совпадении XFF с доверенными — не переписывать `RemoteAddr`; loopback-доступ выдавать только по фактическому адресу пира.

**[ARCH-03] Medium | CLI/lifecycle | `cmd/artifact-registry/main.go:137-139`** *(верифицировано; ≡ BUG-04)*
В `runResetPassword` ошибка `LoadOrCreateMasterKey` игнорируется (`box, _ :=`) → при недоступном `master.key` процедура восстановления доступа паникует. `_ = os.WriteFile(...)` глотает ошибку записи `admin.password` — пароль теряется, администратор блокируется.
*Рекомендация:* обрабатывать обе ошибки с осмысленным сообщением.

**[ARCH-04] Medium | документация | `readme.md:7` vs `server.go:32`** *(верифицировано; ≡ CONTRA-01/02)*
README заявляет `v1.1.4` и 5 миграций, код — `1.1.7-2` и 6 миграций; README указывает Go «1.24+», `go.mod` — `go 1.27.4`.
*Рекомендация:* генерировать версию/список миграций из кода на релизе.

**[ARCH-05] Medium | сборка/CI | `Makefile:1,6,65-66`**
Цель `lint` объявлена в `.PHONY`, но правила не существует (`make lint` падает); `PG_BIN` захардкожен в `/usr/lib/postgresql/18/bin` (compose использует `postgres:16-alpine`, скрипт пакетов поддерживает 15–18); `make clean` удаляет `web/dist` целиком вместе с `.gitkeep` — после этого `go build`/`go test ./...` не компилируются из-за `//go:embed all:dist`. CI-пайплайна в репозитории нет.
*Рекомендация:* добавить правило `lint` (golangci-lint), обнаружение `PG_BIN` через `pg_config`, в `clean` сохранять `.gitkeep`, добавить минимальный CI (build + test-race + vet).

**[ARCH-06] Medium | packaging | `deploy/packaging/build-packages.sh:61,140`** *(≡ BUG-05)*
sed-регулярка `s|Artifact-Registry/1\.1\.[0-9-]*|…|g` матчит только ветку 1.1.x — при бампе на 1.2.0 User-Agent в собранном конфиге молча останется устаревшим. deb-пакет требует `postgresql (>= 15)` при позиционировании продукта как PostgreSQL 16+.
*Рекомендация:* универсальный паттерн `Artifact-Registry/[0-9][0-9.-]*`; выровнять нижнюю границу PostgreSQL.

**[ARCH-07] Low | конфиг-примеры | `configs/config.example.yaml:49`, `docs/standalone_install/config.yaml`**
Устаревшие версии в примерах: `user_agent: "Artifact-Registry/0.2"`, заголовок «v1.1.0».
*Рекомендация:* подставлять версию из кода на этапе релиза.

**[ARCH-08] Low | зависимости | `go.mod:20-48`**
Напрямую импортируемые библиотеки ошибочно помечены `// indirect`: `maypok86/otter`, `robfig/cron/v3`, `gopenpgp/v3`, `golang.org/x/sync` — `go mod tidy` переклассифицирует.
*Рекомендация:* `go mod tidy` + проверка чистоты go.mod в CI.

**[ARCH-09] Low | lifecycle | `internal/app/app.go:333,337-344`** *(верифицировано)*
`_ = sslSvc.ReloadTrustStore(ctx)` и загрузка сохранённого outbound-прокси не логируют сбой — оператор не узнает, что доверенные сертификаты/прокси не применились.
*Рекомендация:* логировать Warn/Error вместо отбрасывания ошибки.

**[ARCH-10] Low | lifecycle | `cmd/.../main.go:72-74`, `internal/app/lifecycle.go:113`**
Повторный SIGINT/SIGTERM не форсирует выход (канал буфером 1); rollback при неудачном старте выполняется через `context.Background()` без таймаута — зависший `Stop` подвесит обработку навсегда.
*Рекомендация:* второй сигнал → форс-выход; rollback с таймаутом `ShutdownTimeout`.

**[ARCH-11] Low | безопасность/конфигурация | `internal/config/config.go:182-218`**
`Validate` не проверяет минимальную длину непустого `security.jwt_secret`, хотя packaging-пример обещает «минимум 32 символа» — слабый явный секрет молча принимается.
*Рекомендация:* при непустом `jwt_secret` требовать `len >= 32`.

**[ARCH-12] Low | API/безопасность | `internal/api/server.go:1153-1171`**
`GET /api/v1/system/read-only` не имеет проверки прав (в отличие от PUT-близнеца с `requirePerm(ctx, "ar:*")`) — статус freeze доступен анонимам. Вероятно, сознательно для UI, но нигде не задокументировано.
*Рекомендация:* закрыть `ar:settings:read` или зафиксировать публичность в OpenAPI.

**[ARCH-13] Low | SQL-миграции | `internal/database/migrations/00005_mirroring.sql:36-38`**
Down-миграция восстанавливает `CHECK (type IN ('hosted','proxy'))` до удаления mirroring-строк — `goose down` на непустой БД отвергнет констрейнт.
*Рекомендация:* сначала удалить/конвертировать mirroring-строки.

**[ARCH-14] ~~Low~~ → ОПРОВЕРГНУТА при верификации**
Исходная гипотеза «нет очистки `revoked_jwts`» не подтвердилась: задача `logs.cleanup` выполняет `DELETE FROM revoked_jwts WHERE expires_at < NOW()` (`internal/scheduler/tasks_v1.go:281`).

**[ARCH-15] Low | инфраструктура | `deploy/systemd/artifact-registry.service` vs `deploy/packaging/artifact-registry.service`** *(≡ CONTRA-09)*
Юниты дрейфуют: standalone без `PrivateTmp=true`, `TimeoutStopSec=60s` vs 35s; разный набор hardening.
*Рекомендация:* унифицировать hardening и таймауты (согласовать с `shutdown_timeout: 30s`).

**[ARCH-16] Low | HTTP/DoS | `internal/api/server.go:85-90`** *(верифицировано)*
`http.Server` конфигурирует только `ReadHeaderTimeout`/`IdleTimeout`; `ReadTimeout`/`WriteTimeout` отсутствуют — медленный клиент может удерживать тело POST/PUT бесконечно.
*Рекомендация:* таймаут на приём тела для загрузочных роутов; задокументировать трейдофф для стриминга артефактов.

---

## 3. Бэкенд: ядро (CORE)

### 3.1 Сводка

Ядро (API, RBAC+JWT/PAT, репозитории, планировщик, очистка, вебхуки, поиск, поддержка) в целом аккуратно: параметризованные запросы повсеместно, freeze гейтит записи, аудит на административных действиях, HTTP-паники перехватываются. **SQL-инъекций не найдено**: CSEL строит только whitelisted-поля + `$N`-параметры, поиск и CRUD параметризованы. RBAC, Argon2id/GCM, secrets, `NormalizeAssetPath` + traversal-guard моста корректны. Миграции 00001–00006 согласованы с колонками кода. Ключевые реальные проблемы: потеря данных в GC-задаче OCI, отсутствие recover в горутине задач, TOCTOU/fail-open в ALLOW_ONCE, «once»-задачи после отключения, рассинхрон санитизации proxy-конфига между list/get API.

### 3.2 Находки

**[CORE-01] High | data-loss | `internal/scheduler/tasks_v1.go:235-257`** *(верифицировано; ≡ BUG-03)*
Задача `oci.gc-unreferenced-blobs`: ошибки выборки игнорируются (`manifests, _ :=`, `blobs, _ :=`), манифесты читаются с лимитом 4 МБ (`raw, _ := io.ReadAll(io.LimitReader(rc, 4<<20))`). При сбое БД `manifests` пуст → `refBlobText` пуст → условие истинно для **всех** блобов репозитория; манифест >4 МБ обрезается → блобы из «хвоста» удаляются как «неиспользуемые».
*Рекомендация:* возвращать ошибку при `ListAssetsByRepo` (abort задачи), не ограничивать размер манифеста (или исключать репозиторий из GC при превышении), проверять `rows.Err()`.

**[CORE-02] High | robustness | `internal/scheduler/scheduler.go:483-544` + `tasks_v1.go:189,211`**
`executeAsync` не имеет `defer recover()` — паника в обработчике задачи убивает весь процесс. В задачах 7/8 `plug, _ := repoRT.Manager.Registry().Get("apt")` игнорирует ошибку — при отсутствии плагина `plug.RebuildIndex` разыменует nil.
*Рекомендация:* `recover()` в `executeAsync` со статусом `failed`; проверять `ok` из `Registry().Get`.

**[CORE-03] Medium | race/fail-open | `internal/repository/content.go:145-151`** *(≡ FMT-17)*
`WritePolicyAllowOnce`: EXISTS-проверка вне транзакции вставки (TOCTOU — два параллельных PUT оба проходят, второй перезаписывает первый через `ON CONFLICT DO UPDATE`); при ошибке `SELECT EXISTS` политика молча пропускается (fail-open).
*Рекомендация:* проверка внутри транзакции (`INSERT ... ON CONFLICT DO NOTHING` + RowsAffected); при ошибке запроса — запрещать запись (fail-closed).

**[CORE-04] Medium | logic | `internal/scheduler/scheduler.go:195-211,437-454`**
«once»-задача планируется через `time.AfterFunc`, таймер нигде не сохраняется и не отменяется; `Update(enabled=false)` и `Delete` снимают только cron-entry, `RunNow` не проверяет `t.Enabled` — отключённая once-задача всё равно выполнится.
*Рекомендация:* хранить `*time.Timer`, отменять в `scheduleLocked`/`Delete`/`Stop`; проверять `Enabled` в `RunNow`.

**[CORE-05] Medium | info-leak | `internal/api/repositories.go:87-102` vs `136-152`**
`repositories-list` отдаёт полные объекты `Repository` (включая `Config.Proxy.Username`, `RemoteURL`) любому пользователю с browse/read, тогда как `repositories-get` для не-админа санитизирует. `RemoteURL` принимается с userinfo (`http://user:pass@host`) → пароль попадает в API-ответ, БД (`upstream_url`) и логи прокси.
*Рекомендация:* единая функция санитизации для list/get/атрибутов; отклонять userinfo при парсинге `RemoteURL`.

**[CORE-06] Medium | security-contract | `internal/security/service.go:1219-1242`**
`scopes` PAT-токенов сохраняются в БД и отдаются в API, но **никогда не применяются**: `AuthenticatePAT` строит принципала со всеми ролями пользователя. Токен со scope «только read» имеет полный доступ.
*Рекомендация:* реализовать фильтрацию прав по scopes при построении принципала, либо пометить поле как декоративное в OpenAPI.

**[CORE-07] Medium | security | `internal/email/service.go:180-185`**
Заголовки письма собираются без санитизации CRLF: `subject`/`SubjectPrefix` попадают в `Subject:` как есть — инъекция произвольных заголовков (Bcc и т.п.).
*Рекомендация:* удалять `\r`/`\n` из subject/prefix/from/to (или RFC 2047-кодирование).

**[CORE-08] Medium | bug | `internal/webhook/service.go:267-278`**
В `Create` секрет сохраняется **до** `INSERT INTO webhooks`; при нарушении уникальности имени (23505) в таблице `secrets` остаётся осиротевший секрет (по одному на попытку). Тот же паттерн в `manager.Create` (proxy/mirror/GPG-секреты, `manager.go:447,478,547`).
*Рекомендация:* проверять имя до `StoreSecret` или удалять секрет в ветке 23505.

**[CORE-09] Medium | security/DoS | `internal/security/ratelimit.go:167-169`**
При достижении `maxTrackerEntries` (10000) `addWindowEvent` **отбрасывает новые записи**: флуд с подменяемых IP (за trusted-proxy) вытесняет лимитер — brute-force lockout для новых IP перестаёт работать.
*Рекомендация:* вытеснять старые/истёкшие записи (LRU) вместо отказа от учёта новых.

**[CORE-10] Medium | routing | `internal/repository/routing/service.go` (miss-поведение)**
Fail-open при недоступности БД на miss в routing-правилах (осознанный дизайн-риск): для `mode=BLOCK` правило не применяется → запрос уходит в upstream.
*Рекомендация:* кэшировать правила в памяти; fail-closed для BLOCK-режима.

**[CORE-11] Medium | audit | `internal/security/service.go:1342-1348`**
Неудача записи в `audit_logs` только логируется (Warn) — при недоступности БД аудит теряется безвозвратно.
*Рекомендация:* локальный spool-файл с повторной попыткой; для критичных доменов — синхронная ошибка операции.

**[CORE-12] Medium | security | `internal/email/service.go:144-151`**
При `tls_mode=starttls`, если сервер не объявил STARTTLS, соединение молча продолжается открытым — письмо уходит plaintext (PlainAuth откажется слать пароль, но содержимое не защищено).
*Рекомендация:* при требуемом starttls и отсутствии расширения — возвращать ошибку.

**[CORE-13] Low | info-leak | `internal/repository/bridge.go:118`, `internal/api/repositories.go:754,767,772,831`, `internal/api/operations.go:1153`**
Тексты внутренних ошибок и требуемые права отдаются клиенту (`err.Error()`, `missing permission …`).
*Рекомендация:* generic-текст + request_id; детали — в лог.

**[CORE-14] Low | robustness | `internal/repository/bridge.go:88-91`**
Traversal-guard отклоняет любой путь с подстрокой `..` — легитимные имена `file..name.zip` получают 400.
*Рекомендация:* проверять сегменты пути (`path.Clean` + запрет сегмента `..`), а не подстроку.

**[CORE-15] Low | perf | `internal/repository/manager.go:193-199`**
Пузырьковая сортировка O(n²) в `List()` вместо `sort.Slice`; плюс `cloneWithStatus` на каждый элемент под RLock.
*Рекомендация:* `sort.Slice`.

**[CORE-16] Low | logic/doc | `internal/scheduler/tasks_v1.go:89` vs `117`** *(≡ CONTRA-08)*
Описание `blobstore.cleanup-unused` обещает «переводит их в soft-delete», код выполняет жёсткий `DELETE FROM asset_blobs`.
*Рекомендация:* привести описание в соответствие или использовать soft-delete.

**[CORE-17] Low | robustness | `internal/scheduler/scheduler.go:507-521`**
Если `Pool.Acquire` не удался, задача выполняется **без** advisory-блокировки молча; ошибка `pg_try_advisory_lock` помечает задачу `cancelled` с вводящим в заблуждение текстом.
*Рекомендация:* логировать пропуск блокировки; отличать ошибку запроса от занятого лока.

**[CORE-18] Low | url-encoding | `internal/api/repositories.go:838`, `internal/repository/content.go:516`, `internal/search/service.go:423`**
Пути подставляются в URL без экранирования; `NormalizeAssetPath` не запрещает пробелы/`?`/`#`/CR — путь с `\r` способен разорвать заголовок `Location:`.
*Рекомендация:* `url.PathEscape` для сегментов пути.

**[CORE-19] Low | consistency | `internal/api/operations.go:71-72,1137-1166`**
Raw-маршрут `POST /api/v1/cleanup-policies/dry-run` регистрируется без guard'а `if s.ops.Cleanup != nil` (в отличие от huma-маршрутов) — при частичном старте nil-паника.
*Рекомендация:* единый guard.

**[CORE-20] Low | ignored-err | `internal/api/operations.go:1179-1181`**
`handleSupportZIP` шлёт `200 OK` до генерации и игнорирует ошибку `GenerateSupportZIP` — при сбое клиент получает усечённый ZIP со статусом 200. Также `ListAuditLogs(ctx, "", "", 2000)` фактически получит 100 записей из-за clamp `limit > 500 → 100`.
*Рекомендация:* генерировать ZIP в буфер до `WriteHeader`; согласовать лимит.

**[CORE-21] Low | ignored-err | `internal/repository/manager.go:544,564` + `internal/email/service.go:76`**
`UpdateSecret` для proxy/mirror/SMTP-паролей игнорирует ошибку — в конфиге `HasPassword=true` при несохранённом пароле.
*Рекомендация:* пробрасывать ошибку пользователю.

**[CORE-22] Low | silent-partial | `internal/repository/content.go:645-660`, `internal/search/service.go:404-432`, `tasks_v1.go:107-113`**
В циклах ошибок `Scan`/`Query` молча проглатываются, `rows.Err()` не проверяется — результаты неполные без признаков.
*Рекомендация:* проверять `rows.Err()` и логировать ошибки.

**[CORE-23] Low | perf | `internal/security/service.go:588-628`**
`VerifySessionJWT` на каждый запрос выполняет 3-4 запроса к БД (revocation + пользователь + роли + рекурсивный CTE привилегий) без кэша — доминирующая нагрузка при росте RPS.
*Рекомендация:* короткий TTL-кэш принципала с инвалидацией по ролям/revocation.

**[CORE-24] Low | security-note | `internal/api/middleware.go:375-398`**
Неудачные Bearer-PAT попытки не учитываются в rate-limit/lockout/аудите (в отличие от Basic); keyfunc допускает любой HMAC вместо пиннинга HS256.
*Рекомендация:* учитывать PAT-попытки в `RecordAuthResult`; пиннинг HS256.

**[CORE-25] Low | design-note | `internal/repository/bridge.go:104-110`**
npm-login `PUT /-/user/org.couchdb.user:*` проходит без RBAC-проверки права (обход для совместимости npm-клиента).
*Рекомендация:* периодически аудировать `-`-эндпоинты npm.

**[CORE-26] Low | freeze-bypass | `internal/repository/browse.go:221-233`, `internal/search/service.go:233-236`**
`RebuildRepository` выполняют записи (DELETE/INSERT) без `Freeze.CheckWritable()` — в замороженном режиме rebuild всё равно пишет в browse_nodes/search_index.
*Рекомендация:* freeze-гейт или явное документирование исключения для служебных пересборок.

**[CORE-27] Low | dead-code | `internal/repository/manager.go:651-654`**
В `Delete` объявлен и не используется локальный тип `blobMeta` — мёртвый код после рефакторинга.
*Рекомендация:* удалить.

---

## 4. Бэкенд: форматы, зеркалирование, хранилище (FMT)

### 4.1 Сводка

База качественная: Anti-SSRF на уровне DialContext с DNS-резолвом и проверкой каждого IP до коннекта (защита от DNS rebinding), constant-time сравнение паролей, атомарный tmp+rename в blobstore, лимиты распаковки deb-control-архивов, singleflight во всех прокси-путях (apt/rpm/pypi/npm/raw идут через `ProxyEngine.Fetch`; у OCI собственный `sf.Do`). Path traversal через `buildPoolPath`/pypi/npm/raw **заблокирован централизованно** в `PutAsset → NormalizeAssetPath` (отклоняет `..`, `\`, NUL). Однако найдены 4 high-проблемы: OOM-аллокация в rpm-парсере до bounds-check, fail-open GPG-верификации, отсутствие сверки скачанных метаданных с подписанными checksum (обесценивает GPG) и cache-poisoning в OCI-прокси.

### 4.2 Находки

**[FMT-01] High | парсер/OOM | `internal/formats/rpm/parser.go:350-351,372-373`** *(верифицировано)*
`count` из атакуемого index-entry (uint32 до ~4.29e9; `readHeaderIntro` ограничивает только `nindex≤100000` и `hsize≤64MiB`, но не `count`) используется в `make` **до** валидации относительно размера store: `make([]string, 0, count)` → до ~68 GB → panic/OOM при загрузке злонамеренного .rpm.
```go
func readStringArray(store []byte, off, count uint32) []string {
	out := make([]string, 0, count)
```
*Рекомендация:* перед аллокацией проверять `uint64(count)*elementSize <= uint64(len(store)-off)`; выделять инкрементально с жёстким потолком.

**[FMT-02] High | безопасность/GPG fail-open | `internal/formats/apt/mirror.go:67-105`; `rpm/mirror.go:83`** *(верифицировано)*
При `VerifyUpstreamGPG=true` и пустом `UpstreamGPGKey` верификация **тихо пропускается** (else-ветка снимает clearsign-конверт). Дефолт опции — `false` (`types.go:112`), т.е. зеркалирование без проверки подписи — состояние по умолчанию, а включение проверки без ключа не даёт ошибки ни при создании репозитория, ни при синке.
*Рекомендация:* fail-closed — при `VerifyUpstreamGPG && key==""` возвращать ошибку конфигурации; валидировать связку на create/update; логировать предупреждение при работе без верификации.

**[FMT-03] High | безопасность/MITM | `internal/formats/apt/mirror.go` (блок загрузки Packages), `rpm/mirror.go`**
Скачанные Packages/primary.xml **не сверяются** с контрольными суммами из подписанного Release (`rel.Files` парсится, но не применяется) и repomd.xml. Даже при работающей GPG-верификации Release сам индекс может быть подменён MITM вместе с checksums пакетов — вся цепочка доверия обнуляется.
*Рекомендация:* перед загрузкой Packages/primary.xml находить их checksum в `rel.Files`/repomd и передавать в `fetcher.DownloadToTempFile` как `expectedSHA256`.

**[FMT-04] High | прокси/cache poisoning | `internal/formats/oci/proxy.go:305-318`** *(верифицировано)*
Blob, запрошенный как `v2/<image>/blobs/sha256:<digest>`, сохраняется в кэш **без вычисления и сверки SHA-256** с digest из пути (`Body: resp.Body` напрямую в `PutAsset`) и далее отдаётся по этому пути. Компрометированный upstream может отдать произвольный контент под чужим digest — poisoned cache живёт бессрочно.
*Рекомендация:* стримить во временный файл, вычислять SHA-256, сверять с `cachePath`; при mismatch — 502 и отказ от кэширования.

**[FMT-05] Medium | прокси/io без лимитов | `internal/repository/proxy.go:396-405`**
Proxy-фetch стримит `resp.Body` в `PutAsset` без `LimitReader` и лимита размера (в отличие от mirror fetcher, где FetchBytes=256 MiB) — upstream может исчерпать диск. BandwidthLimiter в прокси-пути также отсутствует.
*Рекомендация:* конфигурируемый max-artifact-size + опциональный bandwidth limit для proxy.

**[FMT-06] Medium | парсер/npm | `internal/formats/npm/npm.go:410-427`**
Проверка shasum и выбор версии сломаны: цикл по `versions` (map) завершается `break` после первой итерации — сверка идёт только с **одной случайной** (map-iteration order) версией, и `verStr` (версия компонента в БД!) берётся из неё же. Валидный publish может быть отклонён, невалидный — принят, версия атрибутируется неверно.
*Рекомендация:* определять версию по имени tarball или `_attachments`, сверять `dist` соответствующей версии.

**[FMT-07] Medium | io/OOM | `internal/mirror/service.go:759`**
В режиме `re_sign` весь скачанный пакет читается в память целиком для каждого пакета; при Concurrency до 16 — одновременно до 16×размер пакета.
*Рекомендация:* потоковая подпись (hash writer поверх файла) или лимит max package size.

**[FMT-08] Medium | race/TOCTOU | `internal/formats/oci/handler.go:313-351` + `internal/blobstore/file/file.go:577-595`**
Chunked upload: сессия в KV (`GetKV` → `sess.Offset` → `AppendUpload` → `SetKV`) без блокировки; два конкурентных PATCH с одним offset оба проходят stat-проверку до append → перемешивание байтов блоба. PUT финального куска аппендится с игнорированием ошибки.
*Рекомендация:* per-upload mutex / файловый lock по uploadID; атомарный compare-and-set KV.

**[FMT-09] Medium | io без лимитов | `internal/formats/oci/handler.go:274`**
Монолитный POST `?digest=` передаёт `r.Body` в `AppendUpload` без ограничения размера (manifest ограничен 16 MiB, blob — нет).
*Рекомендация:* max blob size через `io.LimitReader` + отказ.

**[FMT-10] Medium | io без лимитов | `internal/formats/apt/apt.go:249`, `rpm/rpm.go:215`, `raw/raw.go` (PUT)**
Приём пакетов по PUT — `io.Copy(tmp, body)` без LimitReader (npm имеет 256 MiB, pypi 2 GiB, apt/rpm/raw — ничего).
*Рекомендация:* единый `MaxUploadSize` из конфига формата; `http.MaxBytesReader` на уровне роутера.

**[FMT-11] Medium | decompression bomb | `internal/formats/rpm/mirror.go:220-270`**
`streamParsePrimaryXML` декодирует XML без лимита распакованных байтов и неограниченно аппендит `PackageEntry`: 256 MiB сжатого metadata может распаковаться в гигабайты.
*Рекомендация:* счётчик распакованных байтов + max entries cap.

**[FMT-12] Medium | blobstore/квоты | `internal/repository/content.go:131-323` + `blobstore/file/file.go`**
Квоты проверяются только пре-чеком в mirror-сервисе; в `PutAsset`/`BlobStore.Create`/OCI-загрузках квота **не проверяется вообще** — hosted PUT, proxy fetch и OCI uploads могут исчерпать диск в обход квоты. `HardDelete` при ошибке транзакции может тихо не сработать (`_ = bs.HardDelete`, content.go:301) → orphan blob.
*Рекомендация:* проверка квоты внутри PutAsset/ChunkedUploader; логировать неудачный HardDelete.

**[FMT-13] Low | mirroring/фильтры | `internal/mirror/filter.go:27-33,51`**
Ошибка компиляции regex игнорируется (`incRe, _ = regexp.Compile(s)`) — при невалидном `IncludeRegex` фильтр молча не применяется, зеркалится лишнее.
*Рекомендация:* валидировать regex при сохранении конфига.

**[FMT-14] Low | defense-in-depth | `apt.go` (buildPoolPath), `pypi.go` (storePackage), `npm.go:400-401`, `raw.go`**
Пути строятся из control/метаданных без локальной санитизации, но проходят через `PutAsset → NormalizeAssetPath` — FS-traversal исключён. Остаточный риск — логическая «грязь» путей (пробелы, `@`, спецсимволы) и зависимость от того, что будущие места записи не забудут нормализацию.
*Рекомендация:* валидировать pkg/version/component на входе форматов (regex-белые списки).

**[FMT-15] Low | OCI auth | `internal/formats/oci/token.go:221-226,180-188`**
(а) keyfunc принимает любой HMAC вместо пиннинга HS256; (б) PAT-ветка (`ar_pat_`) пропускает `CheckLoginRateLimit` и `RecordAuthResult` — неудачные PAT-попытки не попадают в аудит.
*Рекомендация:* пиннинг `jwt.SigningMethodHS256`; логировать неудачные AuthenticatePAT.

**[FMT-16] Low | приватные ключи | `internal/gpg/gpg.go:62-102`**
`ParsePrivateKey` разблокирует ключ и ре-арморирует **без пароля** (`key.Armor()` после `Unlock`), passphrase отбрасывается; разблокированный приватный ключ хранится в конфиге репозитория (SecretBox — единственный слой).
*Рекомендация:* хранить passphrase в SecretBox и разблокировать на лету; маскировать приватный ключ в API-ответах.

**[FMT-17] Low | race/TOCTOU | `internal/repository/content.go:145-150`** *(≡ CORE-03)*
Плюс аналогичный KV-race в `apt.go:772-794` (`recordProxyReleaseMetadata`: GetKV → SetKV, last-writer-wins).

**[FMT-18] Low | truststore | `internal/ssl/truststore.go:239-258,456`**
(а) fallback при `httpClient == nil` делает `tls.DialWithDialer` напрямую (InsecureSkipVerify), минуя Anti-SSRF; (б) результат `AppendCertsFromPEM` игнорируется — битые PEM молча не добавляются.
*Рекомендация:* убрать дублирующий dial-путь; логировать неспарсенные PEM.

**[FMT-19] Low | корректность | `internal/repository/content.go:570-575`**
`a.path LIKE $3 || '%'` — символы `%`/`_` в пользовательском prefix интерпретируются как wildcards → некорректный browse-фильтр.
*Рекомендация:* экранировать `%`/`_` в prefix.

**[FMT-20] Low | парсер | `internal/formats/rpm/parser.go` (Epoch)**
`Epoch` приводится int32 ← uint32: значения ≥ 2^31 становятся отрицательными в метаданных.
*Рекомендация:* uint64-парсинг или clamp.

**[FMT-21] Info | дубли apt/rpm** *(≈ DUP-01/02/03)*
Общие решения скопированы: fail-open GPG, `io.Copy` без лимита, паттерн repoLocks, хранение индексов в KV, стриминг-парсеры.
*Рекомендация:* вынести общий слой (upload-size, verify-gpg, repo-lock) в shared-пакет — исправления FMT-02/03/10 автоматически применятся к обоим форматам.

---

## 5. Фронтенд (FE)

### 5.1 Сводка

Проведено ревью всех 23 файлов (9564 строк). Критических XSS-векторов нет: `dangerouslySetInnerHTML`, `javascript:`-URL, секреты в localStorage не обнаружены (единственный ключ — тема `ar_theme`), `any`-кастов нет. Главные системные проблемы: **отмена запросов не реализована нигде** (AbortSignal не используется), поиск и фильтры без debounce, перезапись пользовательского ввода при фоновом refetch, разрушающие действия почти без подтверждений, мутации без onError. Архитектурно доминируют монолитные файлы-страницы (до 1999 строк) и 4-кратное дублирование утилит.

### 5.2 Находки

**[FE-01] Critical | bug/race | `web/src/api/client.ts:504-546`** *(верифицировано)*
`request<T>()` формально принимает `RequestInit`, но ни один вызов не передаёт AbortSignal — ни один запрос нельзя отменить при размонтировании или смене параметров; 204 возвращает `undefined as T`. В мутациях без отмены есть setState после размонтирования (`RepositoriesPage.tsx:38-99`).
*Рекомендация:* добавить опциональный `signal` в request и пробросить из react-query `{ signal }`.

**[FE-02] High | bug/perf | `src/features/search/SearchPage.tsx:45-55`**
Два useQuery ключуются на activeParams из URL без debounce: каждый символ → 2 параллельных запроса.
*Рекомендация:* debounce 300–500 мс (`useDeferredValue`/таймер).

**[FE-03] High | bug/race | `src/features/admin/OperationsPages.tsx:519-528,659-667`**
`useEffect([data])` перезаписывает поля форм HTTPProxyPage/EmailSMTPPage при каждом фоновом refetch — редактируемый пользователем текст молча затирается.
*Рекомендация:* синхронизировать один раз при монтировании (ref-флаг) или key по версии данных.

**[FE-04] High | bug | `src/features/admin/OperationsPages.tsx:556-562`**
applyEnvProxy: `else if` прикреплён к `if (envHttps)`, а `!httpsProxy` читает устаревшее состояние замыкания — fallback HTTPS из HTTP_PROXY не срабатывает.
*Рекомендация:* вычислить значения локально и выставить одним блоком без чтения стейта.

**[FE-05] High | security/UX | несколько файлов**
Разрушающие действия без подтверждения: confirm() есть только в `RepositoriesPage.tsx:1639-1645`; задачи (`OperationsPages.tsx:232`), SSL-сертификаты (:475), вебхуки (:744), blob-сторы (`BlobStoresPage.tsx:91-100`), роли (`SecurityPages.tsx:506-507`), токены (`UserPages.tsx:97-100`), политики (`PoliciesPages.tsx:30-33`) удаляются сразу; «Try it» в `ApiDocsPage.tsx:109-175` выполняет DELETE без подтверждения.
*Рекомендация:* единый ConfirmDialog-обёртка для mutate.

**[FE-06] Medium | error handling | `PoliciesPages.tsx:30-33`, `OperationsPages.tsx:669-672,712-719,770-773,316-319`**
Мутации без onError: ошибки сохранения SMTP, вебхуков, смены уровня логов молча проглатываются.
*Рекомендация:* глобальный MutationCache onError-тост в QueryClientProvider.

**[FE-07] Medium | bug | `src/features/search/SearchPage.tsx:227-228,274-276`**
В href скачивания кодируется только имя репозитория, путь ассета вставлен как есть — пробелы/`#`/`?` ломают ссылку.
*Рекомендация:* encodeURIComponent для каждого сегмента пути.

**[FE-08] Medium | architecture | `RepositoriesPage.tsx` (1999 строк), `OperationsPages.tsx` (951), `SecurityPages.tsx` (887), `client.ts` (935)**
Монолитные файлы с несколькими страницами в одном модуле; копипаст: `formatBytes` ×4 (`BrowsePage.tsx:24-34`, `SearchPage.tsx:7-17`, `WelcomePage.tsx:7-17`, `BlobStoresPage.tsx:6-16`), `readCookie('AR_CSRF')` в `ApiDocsPage.tsx:45-48` дублирует `getCSRFCookie` из client.ts.
*Рекомендация:* разбить на файл-страницу + shared utils.

**[FE-09] Medium | typing/contract | `src/api/client.ts:809-822,794-808`**
`searchComponents/searchAssets` принимают `params: Record<string, string>` без типа; `uploadComponent` дублирует repository и в FormData, и в query string; поле `onboarding_required` из ответа логина не типизировано.
*Рекомендация:* ввести SearchParams/LoginResponse; один канал передачи repository по контракту бэкенда.

**[FE-10] Medium | bug | `src/features/admin/RepositoriesPage.tsx:156`**
Мёртвая ветка условия: второй `!result.trusted` обнуляет OR — предупреждение о chain не показывается. `result && (!result.trusted || result.chain.length > 0) && !result.trusted`.
*Рекомендация:* разделить условия trusted/chain явно.

**[FE-11] Medium | bug | `src/features/admin/SecurityPages.tsx:535-543`**
PrivilegesPage переиспользует state `format` как `domain` для application-привилегий.
*Рекомендация:* отдельный state domain с валидацией по privilegeScopeHint.

**[FE-12] Low | perf | `src/features/browse/BrowsePage.tsx:55-60`**
Рекурсивный TreeBranch: useQuery на каждый узел со `staleTime: 0, refetchOnWindowFocus: true` — возврат во вкладку порождает лавину запросов по всем открытым папкам.
*Рекомендация:* staleTime 30–60 с, `refetchOnWindowFocus: false`.

**[FE-13] Low | i18n | `src/i18n/index.ts`**
Зарегистрирована только локаль ru, `t()` реально используется лишь в Layout.tsx — остальные строки захардкожены по-русски; i18n частично мёртвый код (≈ DEAD-06).
*Рекомендация:* вынести строки в ресурсы либо убрать зависимость.

**[FE-14] Low | versioning | `package.json:4`**
`"version": "0.1.0"` против версии бэкенда 1.1.7-2 (UI берёт `me.version` из API) — расхождение путает при сборке/деплое.
*Рекомендация:* синхронизировать версии или генерировать в CI.

**[FE-15] Low | config | `tsconfig.json`**
`noUnusedLocals`/`noUnusedParameters: false` при `strict: true` — мёртвые импорты не ловятся компилятором.
*Рекомендация:* включить оба флага.

**[FE-16] Low | bug | `src/features/welcome/WelcomePage.tsx:27-30`**
Query `['repositories']` без enabled-гварда выполняется для анонимных при выключенном anonymous-доступе (в Layout.tsx:58-62 гвард есть).
*Рекомендация:* прокинуть enabled из me-контекста.

---

## 6. Мёртвый код (DEAD)

Ядро Go-кода живое: `formats.NewDefaultRegistry`, все 6 плагинов и хелперы `repository/plugin.go` используются.

| ID | Тип | Файл:строки | Доказательство (grep) |
|---|---|---|---|
| **DEAD-01** | go-алиасы | `internal/formats/plugin.go:5-9` | Алиасы `type Plugin = repository.FormatPlugin`, `type Registry = repository.PluginRegistry`; grep `formats\.(Plugin|Registry)\b` по internal/ (без *_test.go) → 0 совпадений |
| **DEAD-02** | go-функция | `internal/selector/csel.go:402` (`Evaluate`) | grep `selector\.Evaluate` → только csel_test.go:22,26,30; Parse/CompileToSQL живые |
| **DEAD-03** | go-функция | `internal/mime/mime.go:49` (`Detect`) | grep `mime\.(Detect|Validate)` → единственный вызов `armime.Validate` (`content.go:163`); Detect без потребителей |
| **DEAD-04** | API-маршрут | `internal/api/repositories.go:64` (`GET /api/v1/search/assets/download`) | grep `search/assets/download` в web/src → 0; живой маршрут без фронтенд-потребителя (только ТЗ:318,371); удалять лишь при отсутствии внешних API-клиентов |
| **DEAD-05** | fe-экспорты | `web/src/api/client.ts:717,720,792` | `getSystemInfo`, `listFormats`, `deleteComponent`; grep → только объявления |
| **DEAD-06** | fe-i18n | `web/src/i18n/ru.json:4,25,31-41` | 13 неиспользуемых ключей: `app.subtitle`, `nav.profile`, все 11 `common.*`; `t()` — только в Layout.tsx (i18n мёртв на ~95%) |

Дополнительно: локальный тип `blobMeta` в `manager.go:651-654` (CORE-27).

---

## 7. Логические противоречия (CONTRA)

| ID | Severity | Файлы | Суть |
|---|---|---|---|
| **CONTRA-01** | High | `readme.md:7,432` vs `server.go:32`, CHANGELOG, ROADMAP | README «Текущая версия: v1.1.4» vs `var AppVersion = "1.1.7-2"`, CHANGELOG `[1.1.7-2]` (2026-12-08) |
| **CONTRA-02** | Medium | `readme.md:210`, `docs/INSTALLATION.md:197` vs миграции | Оба перечисляют «00001…00005», фактически 6 файлов — есть `00006_ssl_cert_metadata.sql` |
| **CONTRA-03** | Medium | `readme.md:65`, `INSTALLATION.md:383`, `TECHNICAL_SPEC_GO.md:376`, `SESSION_HANDOFF.md:37` vs `server.go:152-154` | Везде обещан `/api/openapi.json`, код отдаёт `/api/openapi` + `/api/schemas` (DocsPath отключён) |
| **CONTRA-04** | Low | `ROADMAP.md:15` vs `LICENSE:1`, `readme.md:8` | ROADMAP «создан LICENSE (MIT)» vs `SPDX-License-Identifier: EPL-2.0` |
| **CONTRA-05** | Medium | `configs/config.example.yaml`, `docs/standalone_install/config.yaml` vs `middleware.go:119`, `server.go:1242` | В 2 из 3 примеров нет читаемых кодом `server.trusted_proxies` и `server.metrics_public` — поведение метрик/IP различается между каналами поставки |
| **CONTRA-06** | Medium | 3 примера конфигов | Рассинхрон дефолтов: password_min_length 8/8/10, cookie_secure false/false/true, outbound.timeout 60s/300s/60s, fsync_writes false/true/true, logging.format text/json/json; user_agent «0.2» vs «1.1.7-2» |
| **CONTRA-07** | Low | `TECHNICAL_SPEC_GO.md:434` vs `go.mod` | Заявлен «goose + sqlc» — sqlc отсутствует, везде raw pgx SQL |
| **CONTRA-08** | Medium | `internal/scheduler/tasks_v1.go:88-89` vs `:117` | Описание blobstore.cleanup-unused «переводит их в soft-delete» vs код — жёсткий `DELETE FROM asset_blobs` (≡ CORE-16) |
| **CONTRA-09** | Low | `deploy/packaging` vs `deploy/systemd` + `docs/standalone_install` | Packaging: /opt, TimeoutStopSec=35s, PrivateTmp=true, After postgresql-15..18; standalone: /usr/local/bin, /etc/artifact-registry, TimeoutStopSec=60s, без PrivateTmp (≡ ARCH-15) |
| **CONTRA-10** | Low | `internal/app/app.go:359-396` vs `tasks_v1.go:19` | Комментарий «все 10 встроенных задач v1» vs фактически 11: `repository.mirror-sync` зарегистрирован в app.go вне tasks_v1.go (README «11 задач» корректен) |

---

## 8. Скрытые баги (BUG)

| ID | Severity | Файл:строки | Суть |
|---|---|---|---|
| **BUG-01** | Medium | `internal/api/server.go:303` | `mapDomainErr` default → `Error400BadRequest(err.Error())` для любой неопознанной ошибки, включая сбои БД: клиент получает 400 + внутренний текст. *Рекомендация:* default → 500 без деталей; доменные ошибки — явно |
| **BUG-02** | Medium | `internal/api/middleware.go:379-398` | PAT в Basic (`pass` с префиксом `ar_pat_`) уходит в `sec.Authenticate` (проверка **пароля**) вместо `AuthenticatePAT` → аутентификация PAT-via-Basic невозможна в принципе. *Рекомендация:* роутить на AuthenticatePAT |
| **BUG-03** | High | `internal/scheduler/tasks_v1.go:107-120,235-249,272-281` | Игнор ошибок в очистках: oci.gc — `manifests, _ :=`, `blobs, _ :=`, `raw, _ := io.ReadAll`; logs.cleanup — `tag, _ := db.Pool.Exec` (затем `tag.RowsAffected()`), `entries, _ := os.ReadDir`; blobstore.cleanup-unused — строки со `Scan == nil` пропускаются молча. Ошибка листинга → ложный «unreferenced» → удаление (≡ CORE-01). *Рекомендация:* логировать и прерывать задачу |
| **BUG-04** | Low | `cmd/artifact-registry/main.go:137` | `box, _ := security.LoadOrCreateMasterKey(...)` в reset-password: ошибка игнорируется, дальше создаётся сервис с битым box (≡ ARCH-03). *Рекомендация:* проверять err и exit |
| **BUG-05** | Low | `deploy/packaging/build-packages.sh:61,140` | sed зашит на ветку 1.1 — для 1.2+/2.0 user_agent в конфигах молча не заменится (≡ ARCH-06) |
| **BUG-06** | Low | планировщик (реестр задач) | `once`-задачи с прошедшей датой при загрузке расписания молча отбрасываются без лога/статуса — «висящее» расписание необнаружимо. *Рекомендация:* логировать пропуск |

---

## 9. Дубли кода (DUP)

| ID | Файлы | Описание |
|---|---|---|
| **DUP-01** | `internal/formats/apt/mirror.go` vs `rpm/mirror.go` | Каркас MirrorDriver (Discover/ParseDownloadedPackage/OnPackageStored, GPG-проверка) структурно одинаков ~50% |
| **DUP-02** | `internal/scheduler/tasks_v1.go:181-223` | `apt.rebuild-metadata` и `rpm.rebuild-metadata` — почти идентичные тела |
| **DUP-03** | `apt.go:831-885` vs `rpm.go:725-772` | `discoverCachedProxySources` vs `resolveProxySubpaths` — один паттерн KV→скан assets→backfill SetKV |
| **DUP-04** | `deploy/systemd/…` vs `docs/standalone_install/…` | Дубликаты systemd-юнитов (отличия: Documentation, After) |
| **DUP-05** | `internal/api/middleware.go:225-267` vs `chi WrapResponseWriter` | Два самописных response-capture (статус+байты) в одном файле |

Фронтенд: `formatBytes` ×4, `readCookie` дублирует `getCSRFCookie` (FE-08).

---

## 10. Проверено и подтверждено как корректное

**Бэкенд:**
- Слоистость: `internal/api` импортируют только `cmd/` и `internal/app` — домен не тянет HTTP-слой.
- Lifecycle: откат запущенных компонентов при ошибке старта, строго обратный порядок остановки; метрик-горутина BlobStore останавливается через `metricsCancel`; миграция при неудаче закрывает пул.
- **SQL-инъекций не найдено**: CSEL — whitelisted-поля + `$N`-параметры, LIKE с `ESCAPE '\'`; поиск и все CRUD параметризованы.
- Миграции 00001–00006 согласованы с колонками кода; FK с корректными `ON DELETE`; `asset_blobs.blob_ref UNIQUE` не конфликтует (BlobID — `uuid.NewString()`).
- Безопасность: сессия JWT проверяется по `revoked_jwts`; Argon2id; AES-256-GCM SecretBox с мастер-ключом 0600; CSRF double-submit только для cookie-сессий + `Sec-Fetch-Site`; CSP совместим с автономным `/api/docs`.
- Anti-SSRF на уровне DialContext с DNS-резолвом и проверкой каждого IP (защита от DNS rebinding); constant-time сравнение паролей; атомарный tmp+rename в blobstore; лимиты распаковки deb-control; singleflight во всех прокси-путях; path traversal заблокирован в `NormalizeAssetPath`.
- 11 встроенных задач соответствуют README; cleanup `revoked_jwts` существует (logs.cleanup).
- Гипотеза о root-владельце `/opt/artifact-registry/data` опровергнута — `setup-instance.sh:44` делает `chown -R artifact-registry`.

**Фронтенд:**
- XSS-векторов нет: `dangerouslySetInnerHTML`, `javascript:`-URL, секреты в localStorage отсутствуют; `any`-кастов нет.

---

## 11. Опровергнутые гипотезы (в ходе перекрёстной проверки)

| Гипотеза | Результат |
|---|---|
| Отсутствие очистки `revoked_jwts` (ARCH-14) | **Опровергнута** — `logs.cleanup` удаляет (`tasks_v1.go:281`) |
| SQL-инъекция в CSEL/поиске | Не подтверждена — параметризация полная |
| Отсутствие singleflight в apt/rpm proxy | Не подтверждена — есть через `ProxyEngine.Fetch` |
| Path traversal через buildPoolPath/pypi/npm | Заблокирован `NormalizeAssetPath` в `PutAsset` |
| Timing-атаки в `oci/token.go` | Constant-time подтверждён (`subtle.ConstantTimeCompare`, SHA-256-хэш в БД) |
| Конфликт `blob_ref UNIQUE` на дубликаты | BlobID — UUID, дедупликации по содержимому нет |
| Утечка паролей в логах | Не найдена — логируется только `targetURL` |

---

## 12. Метрики аудита

| Показатель | Значение |
|---|---|
| Агентов-ревьюеров | 5 (архитектура, ядро бэкенда, форматы, фронтенд, dead code) |
| Файлов прочитано полностью | ~75 (бэкенд ~45, фронтенд 23, конфиги/деплой ~10) |
| Оценочный объём проанализированного кода | ~25 000 строк |
| Уникальных находок | ~90 (после вычета перекрёстных ссылок) |
| Critical | 1 |
| High | 13 |
| Medium | 36 |
| Low | ~45 |
| Опровергнутых гипотез | 7 |
| Изменений в коде | 0 (аудит read-only) |

---

## 13. Дальнейшие шаги

План рефакторинга по фазам с оценкой трудозатрат, трассировкой находок и критериями приёмки вынесен в отдельный документ: [REFACTORING_PLAN.md](REFACTORING_PLAN.md).
