# Задачи по исправлению кода (Аудит -> ветка релизов `1.1.8-*`)

- **Дата старта:** 2026-12-10
- **Основание:** [AUDIT_REPORT.md](AUDIT_REPORT.md), [REFACTORING_PLAN.md](REFACTORING_PLAN.md)
- **Версионирование:** каждый завершённый этап проверяется на лабораторном стенде (`172.31.6.8` сервер + `172.31.6.9` клиент) и фиксируется версией **`1.1.8-<этап+1>`**:
  - Этап 0 -> `1.1.8-1`
  - Этап 1 -> `1.1.8-2`
  - Этап 2 -> `1.1.8-3`
  - Этап 3 -> `1.1.8-4`
  - Этап 4 -> `1.1.8-5`
  - Этап 5 -> `1.1.8-6`

---

## Этап 0 — Quick Wins: критичные для данных, OOM и запуска (`1.1.8-1`) ✅

- [x] **T0.1 (`ARCH-01`):** Синхронный `net.Listen` (+ проверка `tls.LoadX509KeyPair` и `ServeTLS` при TLS) в `Server.Start()` ([internal/api/server.go](../../internal/api/server.go)) с пробросом ошибки бинда в lifecycle; добавлен тест `TestServerStartPortConflict`.
- [x] **T0.2 (`CORE-02`):** `defer recover()` в `executeAsync` планировщика ([internal/scheduler/scheduler.go](../../internal/scheduler/scheduler.go)) со статусом `failed`; проверка `ok` из `Registry().Get` в `tasks_v1.go`; добавлен тест `TestExecuteAsyncPanicRecovery`.
- [x] **T0.3 (`CORE-01`, `BUG-03`):** В GC-задачах ([internal/scheduler/tasks_v1.go](../../internal/scheduler/tasks_v1.go)) добавлена обработка ошибок `ListAssetsByRepo`, `OpenAssetBlob`, `io.ReadAll`, `os.ReadDir`, `db.Pool.Exec`, `rows.Err()`; при ошибке чтения манифестов репозиторий не чистится; лимит чтения манифеста в `oci.gc-unreferenced-blobs` увеличен до `64 МиБ` с пропуском репозитория при превышении.
- [x] **T0.4 (`FMT-01`):** Bounds-check и лимит `maxRPMArrayElements` в `readStringArray` и `readInt32Array` ([internal/formats/rpm/parser.go](../../internal/formats/rpm/parser.go)) до `make(..., count)`; добавлен тест `TestRPMParserBoundsCheck`.
- [x] **T0.5 (`FMT-02`):** GPG fail-closed ([internal/formats/apt/mirror.go](../../internal/formats/apt/mirror.go), [internal/formats/rpm/mirror.go](../../internal/formats/rpm/mirror.go), [internal/repository/manager.go](../../internal/repository/manager.go)): ошибка конфигурации при `VerifyUpstreamGPG=true` и пустом `UpstreamGPGKey` в `normalizeBaseConfig` и `Discover`; добавлены тесты `TestNormalizeBaseConfigMirrorGPGFailClosed`, `TestMirrorDiscoverGPGFailClosed`.
- [x] **T0.6 (`FMT-04`):** В OCI Proxy ([internal/formats/oci/proxy.go](../../internal/formats/oci/proxy.go)) выделен `fetchVerifiedUpstreamBlob` со стримингом во временный файл и сверкой SHA-256 с `digest` до `PutAsset` (при mismatch — `502` без кэширования); добавлен тест `TestFetchVerifiedUpstreamBlob`.
- [x] **T0.7 (`ARCH-03`, `BUG-04`):** В `runResetPassword` ([cmd/artifact-registry/main.go](../../cmd/artifact-registry/main.go)) добавлена обработка ошибок `LoadOrCreateMasterKey` и `os.WriteFile`.
- [x] **T0.8 (`FE-01`):** Поддержка `signal?: AbortSignal` в read-методах `api` ([web/src/api/client.ts](../../web/src/api/client.ts)) и проброс `{ signal }` во всех `useQuery`; `mountedRef` в `UpstreamTLSChecker` ([web/src/features/admin/RepositoriesPage.tsx](../../web/src/features/admin/RepositoriesPage.tsx)).
- [x] **Верификация `1.1.8-1`:** `go vet ./...`, `go test -race -count=1 ./...` (18/18 PASS), `tsc` + `vite build`, `govulncheck ./...` (0 CVE), `npm audit --audit-level=high` (pass), собраны `.deb`/`.rpm` в `dist/`, развёрнут на `172.31.6.8` (`artifact-registry 1.1.8-1`), проверены на `172.31.6.8` (синхронный отказ при занятом порту `exit_code=1` с откатом фаз, `HTTP 400` на `verify_upstream_gpg=true` без ключа) и на клиенте `172.31.6.9` (`https://repo.cisec.local` headers, `dnf makecache`/`repoquery`, `docker pull` + `docker run`).

---

## Этап 1 — Безопасность и целостность цепочки доверия (`1.1.8-2`) ✅

- [x] **T1.1 (`FMT-03`):** Сверка SHA-256 загружаемых индексов `Packages` / `primary.xml` и метаданных с подписанным `rel.Files` ([internal/formats/apt/mirror.go](../../internal/formats/apt/mirror.go)) и `repomd.xml` ([internal/formats/rpm/mirror.go](../../internal/formats/rpm/mirror.go)); добавлены тесты `TestMirrorDiscoverIndexChecksumMismatch` и `TestMirrorDiscoverRepomdChecksumMismatch`.
- [x] **T1.2 (`ARCH-02`):** При полном совпадении XFF с `trusted_proxies` не переписывается `RemoteAddr`, сохранён исходный peer-адрес в контексте; loopback-доступ к `/metrics` разрешён только по фактическому peer-IP без proxy-заголовков ([internal/api/middleware.go](../../internal/api/middleware.go), [internal/api/server.go](../../internal/api/server.go)); добавлены тесты в `middleware_test.go`.
- [x] **T1.3 (`CORE-06`, `BUG-02`, `FMT-15`, `CORE-24`):** Реализован `FilterPermissionsByScopes` в [rbac.go](../../internal/security/rbac.go) и применён в `AuthenticatePAT`; роутинг `ar_pat_` в Basic-аутентификации на `AuthenticatePAT` + lockout/аудит неудачных PAT-попыток ([middleware.go](../../internal/api/middleware.go), [oci/token.go](../../internal/formats/oci/token.go)); строгий пиннинг `HS256` в `VerifySessionJWT` и `oci/token.go`; добавлены тесты `TestFilterPermissionsByScopes` и `TestOCIAuthenticateRequestRejectsHS512`.
- [x] **T1.4 (`CORE-05`, `CORE-07`, `CORE-09`, `CORE-12`, `ARCH-11`, `FMT-16`):** Единая санитизация `sanitizeRepository` для list/get + запрет `userinfo` в `RemoteURL` ([repositories.go](../../internal/api/repositories.go), [manager.go](../../internal/repository/manager.go)); отклонение CR/LF/NUL в email-адресах, санитизация заголовков и строгий `STARTTLS` ([email/service.go](../../internal/email/service.go)); вытеснение просроченных/старейших записей в [ratelimit.go](../../internal/security/ratelimit.go); `len(jwt_secret) >= 32` в [config.go](../../internal/config/config.go); сохранение зашифрованного GPG-ключа и passphrase в `SecretBox` с разблокировкой на лету ([gpg.go](../../internal/gpg/gpg.go), `manager.go`, `apt.go`, `rpm.go`) + тесты.
- [x] **Верификация `1.1.8-2`:** `go vet ./...`, `go test -race -count=1 ./...` (20/20 PASS), `govulncheck ./...` (0 CVE), собраны `.deb`/`.rpm` в `dist/`, развёрнут на `172.31.6.8` (`artifact-registry 1.1.8-2`), проверены `/metrics` (`direct_127=200`, `xff_127=401`, `nginx=401`), PAT-via-Basic со scope `read` (`200` GET / `403` POST/users), отказ `userinfo` в `RemoteURL` (`400`) и клиент `172.31.6.9` (`dnf makecache`, `npm ping`, `/metrics -> 401`).

---

## Этап 2 — Надёжность бизнес-логики, конкурентность и лимиты (`1.1.8-3`)

- [x] **T2.1 (`CORE-03`, `FMT-17`):** Атомарность `WritePolicyAllowOnce` в транзакции (fail-closed) и устранение KV-race в `apt.go` (`lockRepo`).
- [x] **T2.2 (`CORE-04`, `BUG-06`):** Учёт и отмена `*time.Timer` для `once`-задач, проверка `Enabled` в `RunNow` (`ErrTaskDisabled`), логирование невалидных/просроченных `once`.
- [x] **T2.3 (`FMT-06`, `FMT-08`):** Корректный выбор версии и проверка `dist` (`shasum`/`integrity`) при `npm publish`; per-upload lock для OCI chunked upload (`FileBlobStore` + `oci.Handler`) + проверка ошибки финального `PUT` и rollback при сбое `LinkExistingBlob`.
- [x] **T2.4 (`FMT-05`, `FMT-07`, `FMT-09`, `FMT-10`, `FMT-11`, `FMT-12`):** Сквозной `DefaultMaxArtifactBytes` (`4 GiB`) / `http.MaxBytesReader` (`apt`/`rpm`/`raw`/`proxy`/OCI blob), счётчик распакованных байтов и max entries в `streamParsePrimaryXMLWithLimits`, проверка квот в `PutAsset`/`LinkExistingBlob`/`FileBlobStore`, потоковое чтение пакетов в mirror sync вместо `os.ReadFile`.
- [x] **T2.5 (`CORE-08`, `CORE-13`, `BUG-01`, `CORE-21`, `FMT-13`, `FMT-18`):** `mapDomainErr`/`mapOpsErr`/`WriteDomainHTTPError` `default -> 500` без утечки внутренних деталей (`request_id`/лог), сокрытие имени права в `403`; откат сохранённых секретов при ошибке создания (`webhook`/`repository`) и проброс ошибки `UpdateSecret` (`repository`/`email`); `ValidateFilters` regex-фильтров зеркал; удаление обходного `tls.DialWithDialer` и лог невалидных PEM в `TrustStore`.
- [x] **Верификация `1.1.8-3`:** `govulncheck ./...` (0 уязвимостей), `go vet ./...`, `go test -race -count=1 ./...` (20 тестовых пакетов PASS), сборка `1.1.8-3` и `.deb`/`.rpm`, деплой и проверка на стенде `172.31.6.8` (`healthz`/`readyz`, `ALLOW_ONCE` 201->409, `RunNow` disabled task -> 400, duplicate repo -> 409) и клиенте `172.31.6.9` (`dnf makecache --refresh`, `npm ping`, `pip download`, `docker pull`).

---

## Этап 3 — Консистентность API/БД и UX (`1.1.8-4`)

- [x] **T3.1 (`FE-02`..`FE-07`, `FE-10`..`FE-12`, `FE-16`):** Debounce 400 мс в `SearchPage`; синхронизация форм `HTTPProxyPage`/`EmailSMTPPage` однократно (`useRef`) + фикс `applyEnvProxy`; единый `ConfirmDialog` (`ConfirmProvider` + `useConfirm`) для всех операций удаления и `DELETE` в `ApiDocsPage`; глобальный `MutationCache` `onError`-тост (`ToastContainer`); `encodeURIComponent` для сегментов скачивания в `SearchPage` и `BrowsePage`; фикс ветки `!result.trusted` в `RepositoriesPage`; выделенный state `domain` в `PrivilegesPage`; `staleTime: 45_000` + `refetchOnWindowFocus: false` в `BrowsePage`; `enabled`-гвард списка репозиториев в `WelcomePage`.
- [x] **T3.2 (`CORE-14`, `CORE-18`, `CORE-19`, `CORE-20`, `CORE-22`, `CORE-26`, `FMT-19`, `FMT-20`):** Сегментный traversal-guard `hasPathTraversal` в `bridge.go` (допускает `file..name.zip`); `BuildDownloadURL` (`url.PathEscape`) + запрет control-символов в `NormalizeAssetPath`; `escapeLikePrefix` (`ESCAPE '\'`) в `ListAssetsByRepo`; nil-guard для `POST /api/v1/cleanup-policies/dry-run` и `handleSupportZIP`; буферизация `GenerateSupportZIP` до `WriteHeader` + `ListAuditLogs` limit `2000`; проверка `rows.Err()` и `Scan`/`Query` в `content.go` и `search/service.go`; `Freeze.CheckWritable()` (nil-safe) в `BrowseService.RebuildRepository` и `search.Service.RebuildRepository`; `Epoch uint64` в `rpm/parser.go`.
- [x] **Верификация `1.1.8-4`:** `tsc --noEmit` + `vite build`, `govulncheck ./...` (0 уязвимостей), `go vet ./...`, `go test -race -count=1 ./...` (20 тестовых пакетов PASS), сборка `1.1.8-4` и `.deb`/`.rpm`, деплой и проверка на стенде `172.31.6.8` (обновлённый SPA, `file..name#1.txt` -> 201, traversal -> 400, redirect `%23`, валидный `support-zip`) и клиенте `172.31.6.9` (`dnf makecache --refresh`, `npm ping`, `pip download`, `docker pull`).

---

## Этап 4 — Рефакторинг архитектуры и удаление мёртвого кода (`1.1.8-5`)

- [x] **T4.1 (`FMT-21`, `DUP-01`..`DUP-03`):** Общий пакет `internal/formats/shared/pkghelpers.go` для `apt` и `rpm` (`RepoLockMap`, `OpenCompressedReader`, `CheckUpstreamGPGPreflight`, `FetchAndVerifyDetachedGPG`, `VerifyMetadataDigest`, `LoadOrBackfillProxyKV`); унификация задач пересборки метаданных в `scheduler/tasks_v1.go` (`registerRebuildMetadataTask`).
- [x] **T4.2 (`CORE-15`, `CORE-23`, `DUP-05`, `CORE-11`, `ARCH-16`):** TTL-кэш принципала (`10s`, лимит 2048) в `VerifySessionJWT` с мгновенной инвалидацией по `jti`/RBAC/onboarding; `sort.Slice` в `Manager.List()`; `errorCaptureWriter` поверх `chi middleware.NewWrapResponseWriter`; локальный JSONL spool (`audit-spool.jsonl` + `FlushAuditSpool`) для `RecordAudit`; `bodyReadTimeoutMiddleware` (`30s` API / `15m` uploads с очисткой deadline и сохранением безлимитного стриминга для GET/SSE).
- [x] **T4.3 (`FE-08`, `FE-09`, `FE-13`):** Декомпозиция `OperationsPages.tsx` (`operations/*`), `SecurityPages.tsx` (`security/*`) и `RepositoriesPage.tsx` (`UpstreamTLSChecker`, `MirrorSyncPanel`); вынос типов в `web/src/api/types.ts` и утилит `formatBytes`/`encodeAssetDownloadURL`/`splitCSV` в `web/src/utils/format.ts`; экспорт и переиспользование `getCSRFCookie`; типизация `SearchParams`/`LoginResponse` и единый query-параметр `repository` в `uploadComponent`; очистка неиспользуемых ключей `web/src/i18n/ru.json`.
- [x] **T4.4 (`DEAD-01`..`DEAD-06`, `CORE-27`):** Удалены `blobMeta`, `internal/formats/plugin.go`, `selector.Evaluate`/`EvalTarget`, публичный экспорт `mime.Detect` (сведён к `detect`), неиспользуемые методы `getSystemInfo`/`listFormats`/`deleteComponent` в `client.ts` и 13 мёртвых ключей в `ru.json`; маршрут `GET /api/v1/search/assets/download` проверен и сохранён как контрактный API-эндпоинт ТЗ для прямых интеграций.
- [x] **Верификация `1.1.8-5`:** `tsc --noEmit` + `vite build`, `govulncheck ./...` (0 уязвимостей), `go vet ./...`, `go test -race -count=1 ./...` (21 тестовый пакет PASS), сборка `1.1.8-5` и `.deb`/`.rpm`, деплой и проверка на стенде `172.31.6.8` (новый бандл `index-BurErPpO.js`, `version: 1.1.8-5`, кэш `auth/me` и мгновенная инвалидация при `logout`, сортированный список репозиториев, сниппеты APT/RPM) и клиенте `172.31.6.9` (`dnf makecache --refresh`, `npm ping`, `pip download`, `docker pull`).

---

## Этап 5 — Гигиена сборки, конфигов и документации (`1.1.8-6`)

- [x] **T5.1 (`ARCH-05`, `ARCH-06`, `ARCH-08`, `BUG-05`, `FE-14`, `FE-15`):** `go mod tidy`; `Makefile` (`lint`, `PG_BIN`, `.gitkeep` в `clean`); `build-packages.sh` (универсальный sed версии, `postgresql >= 16`); `tsconfig` (`noUnusedLocals`/`noUnusedParameters`); `package.json` версия; CI-проверка PR.
- [x] **T5.2 (`ARCH-07`, `ARCH-09`..`ARCH-15`, `CORE-16`, `CORE-17`, `CONTRA-05`..`CONTRA-10`):** Синхронизация примеров конфигов (`trusted_proxies`, `metrics_public`, дефолты) и `systemd`-юнитов; логирование ошибок Фазы 8 и advisory lock; второй сигнал и таймаут rollback; фикс `down`-миграции `00005`; статус `GET /api/v1/system/read-only`.
- [x] **T5.3 (`CONTRA-01`..`CONTRA-04`, `CONTRA-07`, `CONTRA-08`, `CONTRA-10`):** Актуализация `readme.md` в корне проекта (версия, требования Go, список миграций `00001`–`00006`, `/api/openapi` + `/api/schemas`, задачи планировщика) и остальной документации (`INSTALLATION.md`, `ROADMAP.md`, `TECHNICAL_SPEC_GO.md`, `SESSION_HANDOFF.md`: `EPL-2.0`, `goose + pgx/v5`, 11 задач и описание `blobstore.cleanup-unused`).

  В рамках T5.3 по readme.md будут обновлены:

  • шапка релиза (Текущая версия и таблица форматов) до v1.1.8-6;
  • ссылки API в разделе 1 (/api/openapi.json → /api/openapi и /api/schemas);
  • таблица стека в разделе 3.2 (версия Go по go.mod и список миграций 00001_core_storage … 00006_ssl_cert_metadata);
  • структура репозитория в разделе 3.5 (deploy/packaging/, docs/standalone_install/, docs/audit/, docs/adr/);
  • пример вывода ./bin/artifact-registry version в разделе 5.4 (artifact-registry 1.1.8-6).


- [x] **Верификация `1.1.8-6`:** `go1.27.5` (`go.mod`), `tsc -b --noEmit` + `vite build`, `npm audit --audit-level=high`, `govulncheck ./...` (exit 0, 0 CVE), `go vet ./...`, `go test -race -count=1 ./...` (22 тестовых пакета PASS), изолированный PostgreSQL E2E smoke-тест (`00005` down+up, `/api/openapi.json`/`yaml` 200, `read-only` 401/200), собраны `.deb`/`.rpm` + `SHA256SUMS-1.1.8-6`, развёрнут на стенде `172.31.6.8` (`artifact-registry 1.1.8-6`, `/healthz`/`/readyz`, `/api/openapi.*`, `/metrics` 200/401, `read-only` 401/200) и проверен на клиенте `172.31.6.9` (`https://repo.cisec.local`, `dnf makecache --refresh`, `npm ping`, `pip download`, `docker pull`).
