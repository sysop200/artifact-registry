# Результаты нагрузочного и регрессионного тестирования — Artifact Registry `v1.1.10-7`

> **Дата проверки:** `2026-12-24`  
> **Проверяемая версия:** **`v1.1.10-7`** (артефакты `dist/artifact-registry_1.1.10-7_amd64.deb`, `dist/artifact-registry-1.1.10-7.x86_64.rpm`, `SHA256SUMS-1.1.10-7`)  
> **Стенд (лаборатория):**
> - **Сервер:** `172.31.6.8` (`repo.cisec.local`) — RED OS `8.0.3`, `2 vCPU`, `3,8 GiB RAM`, `/opt` (`200 ГБ ext4`), PostgreSQL `18.6` (`max_connections = 100`, пул приложения `max_conns = 40`), Nginx `1.30.7` (TLS), `Environment=TMPDIR=/opt/artifact-registry/data/tmp`, `/etc/logrotate.d/artifact-registry`, миграция БД `7`, `20` репозиториев.
> - **Клиент №1 (RPM / PyPI / npm / OCI / Go / Cargo):** `172.31.6.9` — RED OS `8.0.3 (Standard Server Minimal)`.
> - **Клиент №2 (APT / DEB):** `172.31.6.10` (`astra-funtst`) — Astra Linux `1.8.7` (`1.8_x86-64`, `se`).

---

## 1. Модульные тесты, статический анализ и Security Gate (локально)

| Проверка | Команда | Результат |
| --- | --- | --- |
| Статический анализ Go | `go vet ./...` | **PASS** |
| Модульные и race-тесты | `go test -race -count=1 ./...` | **PASS** (29 пакетов на `1.1.10-5`; повторно 7 затронутых пакетов на `1.1.10-7` — PASS) |
| Поиск уязвимостей Go | `govulncheck ./...` | **`No vulnerabilities found.`** |
| Аудит зависимостей Web UI | `cd web && npm audit --audit-level=high` | **0 high/critical** *(1 moderate в `i18next <26.3.4`, требует мажорного обновления `27.2.16`, не менялось)* |
| Статический сканер безопасности | `gosec -severity=medium ./...` | 67 замечаний (в основном протокольные `MD5`/`SHA1`, `G704` при Anti-SSRF в `DialContext`, `G101` дефолтный dev DSN и пр.); 2 реальных `G120` в `pypi.go` и `apt.go` устранены снижением `ParseMultipartForm` до `4 << 20` + `defer RemoveAll()` |
| Бенчмарк хэширования (`i5-4210U`) | `go test -bench=Benchmark ./internal/blobstore/file/` | 4 хэша (`MD5+SHA1+SHA256+SHA512`): `112.87 MB/s`; только `SHA-256`: `291.63 MB/s` (`2.58×`); `FileBlobStore.Create(16 MiB)`: `107.73 MB/s` *(все 4 хэша сохранены для совместимости `apt`/`maven2`/`mirror`/`search`)* |

---

## 2. Нагрузочный (стресс-) тест на сервере `172.31.6.8`

### 2.1. Параллельные загрузки `16 × 32.01 MiB` (`npm` multipart streaming, до и после `v1.1.10-7`)

| Метрика | `v1.1.10-6` (`32 MiB`, `/tmp` `tmpfs`, без `RemoveAll`) | `v1.1.10-7` (`4 MiB`, `RemoveAll`, `TMPDIR=/opt/.../data/tmp`) |
| --- | --- | --- |
| Ответы (`uploadSem = 8`) | `{201: 8, 429: 8}` (`26.12 с`) | **`{201: 8, 429: 8}`** (`29.48 с`) |
| Базовый `RSS` | `25.9 MiB` | `25.7 MiB` |
| **Пик `RSS` (`VmHWM`)** | `786 MiB` (`764.2 MiB` poll) | **`154.7 MiB`** (`158 432 kB`, **−5.1×**) |
| **`tmpfs /tmp` (RAM)** | `257M` (утечка до рестарта) | **`4.0K` (не используется)** |
| **Файлы в `/opt/artifact-registry/data/tmp`** | — | пик `16` → после завершения **`0`** |
| Временный репозиторий `stress-npm-tmp` | удалён (`204`) | удалён (`204`) |
| Ошибки `ERROR` / `panic` в `registry.log` | `0` | **`0`** |

### 2.2. Кэш горячих метаданных прокси (`500` запросов, `25` воркеров)

| Параметр | Значение |
| --- | --- |
| Цель | `HEAD /repository/astralinux-1.8-proxy/repository-main/pool/main/b/bash/bash_5.2.15-2.astra.se3b1_amd64.deb` |
| Результат | **`{200: 500}`** за **`1.28 с`** (**`390.9 rps`**) |
| Задержка (`ms`) | `p50 = 62.8` · `p95 = 69.1` · `p99 = 72.0` · `max = 75.9` |
| `metaCache` (`artifact_registry_proxy_meta_cache_*`) | **`hits = 500`, `misses = 0`** (100% из памяти, 0 SQL) |

### 2.3. Защита аутентификации (`12` параллельных `Argon2id`-логинов с `1` IP)

| Параметр | Значение |
| --- | --- |
| Учётная запись | временный пользователь `stress-user-tmp` (удалён `204`) |
| Результат (`maxArgonPerIP = 2`) | **`{200: 4, 429: 8}`** за **`0.46 с`** |
| Задержка (`ms`) | `p50 = 129.3` · `max = 455.1` |
| Совместимость со старыми хэшами | Вход `admin` со старым PHC-хэшем (`m=64 MiB, p=4`) → `HTTP 200` |

### 2.4. Целевые проверки механизмов аудита (`P0` / `P1` / `P2` + миграция `00007`)

| Механизм | Результат |
| --- | --- |
| Потоковый `npm` upload (`audit-npm-tmp`) | `POST /api/v1/components` → `201`, скачивание `.tgz` → `200 (exact_match=True)`, packument → `200 (latest=1.0.0)`, удалён (`204`) |
| Выделенный advisory lock + `RunNow` limit | `blobstore.recalculate` → `succeeded` (13 хранилищ); burst `7×` → `[200, 200, 200, 200, 200, 429, 429]` |
| Keyset-пагинация поиска + индексы `00007` | `/api/v1/search` и `/api/v1/search/assets`: курсоры `k:...`, `overlap=False`, legacy offset-токен `=2` → `matches_page2=True`; `EXPLAIN` (with `enable_seqscan=off`): `Index Only Scan` по `idx_search_keyset_modified` и `idx_assets_keyset_updated` |
| Пул БД и Prometheus `/metrics` | `artifact_registry_db_pool_max_conns 40`, все 7 метрик пула активны |
| SPA `index.html` кэш / `ETag` | `GET /` → `200`, `Cache-Control: no-cache`, `ETag` задан; `If-None-Match` → **`304` (`len=0`)** |
| `MaxHeaderBytes: 32 KiB` | Заголовок `40 KiB` → `400` (Nginx) и **`431`** (напрямую на `127.0.0.1:8081`) |
| Лимит API `/api/v1/search` (`60/мин`) | Вернул **`429`** на 60-м запросе |
| SSE `/api/v1/events/stream` | Авторизованный → `200 event: connected`; анонимный → **`401`** |
| Ротация логов `logrotate` | `sudo logrotate -d /etc/logrotate.d/artifact-registry` — без ошибок |

---

## 3. Регрессионная проверка на реальных клиентах и эксплуатация (`v1.1.10-7`)

### 3.1. Клиент №1 — RED OS `8.0.3` (`172.31.6.9`)

| Клиент / формат | Команда | Результат |
| --- | --- | --- |
| `dnf` (RPM proxy/hosted/mirror + GPG) | `sudo dnf -y makecache --refresh` | **PASS** — кэш создан для `ar-rpm-hosted`, `base`, `nexus-mirror`, `updates`; импортированы GPG-ключи `0x7CC74608`, `0xF8AC18EE` |
| `pip` (PyPI proxy) | `pip3 download --no-cache-dir --no-deps requests==2.32.3` | **PASS** — скачаны `.whl.metadata` (PEP 658) и `requests-2.32.3-py3-none-any.whl` (`64K`) |
| `npm` (npm proxy) | `npm ping && npm view lodash@4.17.21 version` | **PASS** — `PONG 80ms`, `4.17.21` |
| `docker` (OCI proxy) | `docker pull` + `docker run hello-world:latest` | **PASS** — `Digest: sha256:8c1bdbe9...`, контейнер выполнен штатно |
| `helm` (OCI) | `helm pull oci://repo.cisec.local/ghcr-proxy/stefanprodan/charts/podinfo --version 6.7.1` | **PASS** — `podinfo-6.7.1.tgz` (`15K`, `Digest: sha256:4d5bd356...`) |

*(На `172.31.6.9` также установлены `go 1.27.5` и `cargo 1.99.1`, их сквозная проверка с репозиториями `go`/`cargo` выполнялась в `v1.1.10`.)*

### 3.2. Клиент №2 — Astra Linux `1.8.7` (`172.31.6.10`)

| Клиент / формат | Команда | Результат |
| --- | --- | --- |
| `apt` (APT proxy + GPG `InRelease`) | `sudo apt-get update` | **PASS** — `repository-main` и `repository-extended` `1.8_x86-64 InRelease` проверены без ошибок |
| `apt` download | `apt-get download bash` | **PASS** — `1 526 kB` за `0 с` (`8 651 kB/s`) |

### 3.3. Эксплуатационные проверки на сервере `172.31.6.8`

| Проверка | Результат |
| --- | --- |
| Support ZIP + маскирование секретов | `HTTP 200`, `81 865` байт, `8` файлов (`sysinfo.json`, `config.sanitized.json`, `blobstores.json`, `repositories.json`, `goroutines.txt`, `recent.log`, `registry.log`, `audit_logs.json`), `REDACTED` присутствует, **утечек пароля БД нет** |
| Журнал аудита (`actor_ip`) | `HTTP 200`, фиксируется реальный IP клиента (`"actor_ip": "172.31.6.5"`) |
| `mirroring` (`redos-nexus-mirror`) | `PUT` → **`403 Forbidden`**; `POST .../mirror/dry-run` → `200 (matching=3, to_download=0, enough_space=True)` |
| Резервное копирование БД | `pg_dump -Fc artifact_registry` (`1.2M`) + `pg_restore --list` → **`32` `TABLE DATA`** |
| Перезапуск `systemd` (`< 5 с`) | `systemctl restart artifact-registry` → `/readyz` за **`0.56 с`** |
| Проверка upstream (`check-upstream`) | `redos-8.0-proxy`, `astralinux-1.8-proxy`, `pypi-proxy`, `npm-proxy` → все **`HTTP 200, ok=True`** |
| Логи приложения за `2026-12-24` | **`0` строк `ERROR` / `panic`** |
| Итоговое состояние стенда | `20` репозиториев (временные данные удалены), `/healthz` = `200`, `/readyz` = `200`, `tmpfs /tmp` = `4.0K`, `/opt/artifact-registry/data/tmp` = `0` файлов |

---

## 4. Собранные пакеты релиза `v1.1.10-7`

| Файл | Размер | SHA-256 |
| --- | --- | --- |
| `dist/artifact-registry_1.1.10-7_amd64.deb` | `6.1M` | `2e442e2ec5414982695cc20d4ac12bd46506ec5406a408d7f44c3d5c8f6a884a` |
| `dist/artifact-registry-1.1.10-7.x86_64.rpm` | `6.6M` | `c1b9183b87556d3ddd33019667fd72043d91e4cfa2dded28521729d24c684b85` |

Оба пакета проверены (`dpkg-deb -c` / `rpm -qlp`) — содержат `/etc/logrotate.d/artifact-registry` и `/opt/artifact-registry/data/tmp`.

---

## 5. Итог и ограничения

Система **`v1.1.10-7`** успешно прошла нагрузочную, security- и регрессионную проверку на лабораторном стенде (сервер + RED OS `8.0.3` + Astra Linux `1.8.7`) и **готова к выпуску релиза**.

**Ограничения, отмеченные честно:**
- В этом прогоне проверялись `pg_dump -Fc` + `pg_restore --list`, без полного восстановления в отдельную тестовую БД.
- Сквозные клиенты `go`, `cargo`, `maven2`, `nuget`, `helm` classic и `raw` повторно не гонялись (проверялись в `v1.1.9`–`v1.1.10`).
- В `npm audit` остаётся `1` moderate-уведомление (`i18next <26.3.4`), требующее мажорного обновления `27.2.16`.
