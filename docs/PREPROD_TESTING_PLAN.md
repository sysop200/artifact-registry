# План тестирования Artifact Registry v1.1.10-2 в препрод-среде на реальных репозиториях

Настоящий документ содержит пошаговый план приёмочного тестирования собранного бинарника **Artifact Registry v1.1.10-2** в препрод-среде (pre-production) с использованием реальных пакетных менеджеров (`curl`, `apt-get`, `dnf`/`yum`, `pip`, `twine`, `npm`, `docker`/`podman`, `helm`, `mvn`, `dotnet`, `go`, `cargo`) и реальных внешних upstream-репозиториев.

---

## 1. Подготовка препрод-стенда

### 1.1. Переменные окружения для тестовых команд
Задайте переменные в терминале тестировщика (замените на реальные адреса вашего стенда):

```bash
export AR_HOST="registry-preprod.example.com"          # или IP:8081
export AR_URL="https://${AR_HOST}"                     # или http://IP:8081
export AR_OCI_PORT="5000"                              # выделенный порт для теста OCI
export AR_ADMIN_USER="admin"
export AR_ADMIN_PASS="ВашНовыйПарольАдмина123!"
export AR_DEV_USER="ci-deployer"
export AR_DEV_PASS="CiDeployerPass123!"
```

### 1.2. Инструменты на клиентской машине тестировщика
- `curl`, `jq`, `gpg`, `openssl`
- `dpkg-deb`, `rpmbuild` (или Docker-контейнеры `debian:12`, `rockylinux:9`)
- `python3`, `pip`, `build`, `twine`
- `node`, `npm`
- `docker` (или `podman`), `helm` v3.10+
- `mvn` (Maven 3+), `dotnet` SDK (опционально для NuGet v3), `go` 1.24+, `cargo` 1.68+ (Sparse Registry)

---

## 2. Этап 1 — Базовые проверки (Smoke & Security)

| ID | Тест-кейс | Команда / Действие | Ожидаемый результат |
|---|---|---|---|
| **S-01** | Liveness / Readiness / Metrics | `curl -fsS $AR_URL/healthz && curl -fsS $AR_URL/readyz && curl -fsS $AR_URL/metrics \| head -n 5` | `200 OK`, `{"status":"ok"}`, `{"status":"ready"}`, метрики Prometheus |
| **S-02** | OpenAPI 3.1 спецификация и Web UI | Открыть `$AR_URL/` и `$AR_URL/api/docs` в браузере | Открывается SPA (сине-бежевая тема, RU, иконка `favicon.ico`/`favicon.svg`, заголовок «Портал корпоративного репозитория»), `/api/docs` отображает схему `1.1.10-2` |
| **S-03** | Принудительная смена пароля `admin` | Войти с паролем из `admin.password`, сменить пароль | После смены `admin.password` удалён с диска, вход работает только с новым паролем |
| **S-04** | RBAC: роли, описания привилегий, User Token | В Web UI → *Безопасность*: проверить таблицы «Привилегия / Назначение» и «Роль / Назначение» со скроллингом; создать роль `ci-role`, пользователя `ci-deployer`, выпустить **User Token** (`nameCode:passCode`) | Токен работает для Basic/Bearer аутентификации в CLI, пользователь без прав получает `403 Forbidden` |
| **S-05** | Строгий анонимный доступ (RBAC) | 1) По умолчанию: `curl -i $AR_URL/api/v1/repositories` без заголовков → `401`. 2) Включить анонимный доступ, выдать роли `anonymous` только `read/browse` на 1 выбранный репозиторий | Гость видит **только** явно разрешённый репозиторий (без `wildcard`), не имеет доступа к админ-разделам, SSE и GPG-ключам чужих репо (`403`) |
| **S-06** | BlobStore | Web UI → *Хранилища (BlobStores)*: проверить `default`, создать доп. `preprod-blobs` | Оба BlobStore активны, отображают счётчик блобов и объём |
| **S-07** | Редактирование репозитория и инструкции ОС | Web UI → *Репозитории*: отредактировать существующий репозиторий (описание, `write_policy`, `online`); в *Обзор* кликнуть на любой репозиторий | Изменения сохраняются без пересоздания; в *Обзор* сразу отображается готовая инструкция подключения (`apt`, `dnf`, `pip`, `npm`, `docker`, `curl`) |
| **S-08** | Реальная проверка доступности upstream | Web UI → *Репозитории*: нажать иконку проверки (`Activity`) или «Проверить upstream» для `proxy`/`mirroring` (или `POST /api/v1/repositories/{name}/check-upstream`); проверить также `hosted` | Для `proxy`/`mirroring` модалка отображает реальные HTTP-коды, прочитанные байты, задержку и цепочку редиректов `→` (без изменения кэша и `BlobStore`), ловит `302 → 403` на CDN; для `hosted` API возвращает `400` |

---

## 3. Этап 2 — Тестирование всех 11 форматов на реальных репозиториях

### 3.1. Формат `raw` (Hosted + Proxy)

**Создание репозиториев (Web UI или API):**
- `raw-hosted` (`format: raw`, `type: hosted`, `blob_store_name: default`)
- `raw-proxy` (`format: raw`, `type: proxy`, `remote_url: https://ftp.gnu.org/gnu/hello/`)

**Проверки:**
1. **Hosted PUT / GET / HEAD / DELETE:**
   ```bash
   echo "preprod raw artifact v1" > /tmp/sample.txt
   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" -T /tmp/sample.txt \
     "$AR_URL/repository/raw-hosted/releases/app/1.0.0/sample.txt"

   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     "$AR_URL/repository/raw-hosted/releases/app/1.0.0/sample.txt"
   # Ожидается: "preprod raw artifact v1" и заголовок ETag / SHA256
   ```
2. **Proxy к реальному upstream (`ftp.gnu.org`):**
   ```bash
   # Первый запрос — скачивается с upstream и кэшируется в BlobStore
   curl -fsSL -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     "$AR_URL/repository/raw-proxy/hello-2.12.1.tar.gz" -o /tmp/hello.tar.gz
   ls -lh /tmp/hello.tar.gz

   # Повторный запрос — отдаётся из локального кэша (проверить рост download_count в Web UI)
   curl -fsSI -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     "$AR_URL/repository/raw-proxy/hello-2.12.1.tar.gz"
   ```
3. **Проверка защиты от перезаписи (`write_policy: allow_once`):** повторный `PUT` по тому же пути возвращает `409 Conflict`.

---

### 3.2. Формат `apt` / DEB (Hosted + GPG + реальный `apt-get` & Proxy к Debian)

**Создание репозиториев:**
- `apt-hosted` (`format: apt`, `type: hosted`, `distribution: bookworm`, `component: main`, автогенерация GPG-ключа)
- `apt-debian-proxy` (`format: apt`, `type: proxy`, `remote_url: http://deb.debian.org/debian`)

**Проверки Hosted (`apt-hosted`) с реальным Debian-контейнером:**
1. Соберите тестовый `.deb`-пакет (например, `preprod-demo_1.0.0_amd64.deb`) и загрузите через multipart API или Web UI:
   ```bash
   mkdir -p /tmp/debpkg/DEBIAN /tmp/debpkg/usr/local/bin
   cat > /tmp/debpkg/DEBIAN/control <<'EOF'
   Package: preprod-demo
   Version: 1.0.0
   Section: utils
   Priority: optional
   Architecture: amd64
   Maintainer: Preprod QA <qa@example.com>
   Description: Preprod test package for Artifact Registry
   EOF
   printf '#!/bin/sh\necho "preprod-demo OK"\n' > /tmp/debpkg/usr/local/bin/preprod-demo
   chmod 0755 /tmp/debpkg/usr/local/bin/preprod-demo
   dpkg-deb --build /tmp/debpkg /tmp/preprod-demo_1.0.0_amd64.deb

   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     -F "repository=apt-hosted" \
     -F "file=@/tmp/preprod-demo_1.0.0_amd64.deb" \
     "$AR_URL/api/v1/components"
   ```
2. Проверьте подпись `InRelease` и установку через реальный `apt-get` внутри контейнера `debian:12`:
   ```bash
   docker run --rm --network host debian:12 bash -c "
     apt-get update && apt-get install -y curl ca-certificates gnupg &&
     curl -fsSL '$AR_URL/api/v1/repositories/apt-hosted/gpg-key' | gpg --dearmor -o /usr/share/keyrings/ar-apt.gpg &&
     echo 'machine $AR_HOST login $AR_ADMIN_USER password $AR_ADMIN_PASS' > /etc/apt/auth.conf.d/ar.conf &&
     chmod 600 /etc/apt/auth.conf.d/ar.conf &&
     echo 'deb [signed-by=/usr/share/keyrings/ar-apt.gpg] $AR_URL/repository/apt-hosted bookworm main' > /etc/apt/sources.list.d/ar.list &&
     apt-get update &&
     apt-get install -y preprod-demo &&
     preprod-demo
   "
   # Ожидаемый результат: пакет скачивается, GPG-подпись валидна, вывод 'preprod-demo OK'
   ```
3. **Проверка Proxy (`apt-debian-proxy`) к реальному `deb.debian.org`:**
   ```bash
   docker run --rm --network host debian:12 bash -c "
     echo 'machine $AR_HOST login $AR_ADMIN_USER password $AR_ADMIN_PASS' > /etc/apt/auth.conf.d/ar.conf &&
     chmod 600 /etc/apt/auth.conf.d/ar.conf &&
     echo 'deb [trusted=yes] $AR_URL/repository/apt-debian-proxy bookworm main' > /etc/apt/sources.list &&
     rm -rf /etc/apt/sources.list.d/* &&
     apt-get update &&
     apt-get install -y --no-install-recommends jq &&
     jq --version
   "
   ```
   Убедитесь в Web UI → *Обзор* → `apt-debian-proxy`, что индексы `dists/bookworm/...` и `.deb`-файлы кэшированы в хранилище.

---

### 3.3. Формат `rpm` / YUM / DNF (Hosted + GPG + реальный `dnf` & Proxy к EPEL/Rocky)

**Создание репозиториев:**
- `rpm-hosted` (`format: rpm`, `type: hosted`, `repodata_depth: 0`, `gpg_sign: true`)
- `rpm-epel-proxy` (`format: rpm`, `type: proxy`, `remote_url: https://dl.fedoraproject.org/pub/epel/9/Everything/x86_64`)

**Проверки Hosted (`rpm-hosted`) с реальным контейнером `rockylinux:9`:**
1. Загрузите реальный `.rpm`-пакет (собранный `rpmbuild` или скачанный тестовый `.rpm`) через Web UI или `PUT`:
   ```bash
   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     -T /path/to/preprod-demo-1.0.0-1.x86_64.rpm \
     "$AR_URL/repository/rpm-hosted/preprod-demo-1.0.0-1.x86_64.rpm"
   ```
2. Проверьте наличие `repodata/repomd.xml` и подписи `repodata/repomd.xml.asc`:
   ```bash
   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" "$AR_URL/repository/rpm-hosted/repodata/repomd.xml" | head -n 20
   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" "$AR_URL/repository/rpm-hosted/repodata/repomd.xml.asc" | head -n 5
   ```
3. Проверьте установку через реальный `dnf` в `rockylinux:9`:
   ```bash
   docker run --rm --network host rockylinux:9 bash -c "
     cat > /etc/yum.repos.d/ar-hosted.repo <<EOF
   [ar-hosted]
   name=Artifact Registry Preprod RPM
   baseurl=$AR_URL/repository/rpm-hosted/
   enabled=1
   repo_gpgcheck=1
   gpgcheck=0
   gpgkey=$AR_URL/api/v1/repositories/rpm-hosted/gpg-key
   username=$AR_ADMIN_USER
   password=$AR_ADMIN_PASS
   EOF
     dnf makecache --disablerepo='*' --enablerepo=ar-hosted &&
     dnf repoquery --disablerepo='*' --enablerepo=ar-hosted -a
   "
   ```
4. **Проверка Proxy (`rpm-epel-proxy`) к реальному EPEL 9:**
   Настройте `baseurl=$AR_URL/repository/rpm-epel-proxy/` в `rockylinux:9`, выполните `dnf install -y --disablerepo='*' --enablerepo=ar-epel htop` (или `jq`). Убедитесь, что `repodata/` и `.rpm` закэшированы в Artifact Registry.

---

### 3.4. Формат `pypi` (Hosted `twine`/`pip` + Proxy к `https://pypi.org`)

**Создание репозиториев:**
- `pypi-hosted` (`format: pypi`, `type: hosted`)
- `pypi-proxy` (`format: pypi`, `type: proxy`, `remote_url: https://pypi.org`)

**Проверки Hosted (`pypi-hosted`):**
1. Соберите тестовый wheel-пакет `preprod-py-pkg` и опубликуйте через `twine`:
   ```bash
   mkdir -p /tmp/pypkg/preprod_py_pkg
   cat > /tmp/pypkg/pyproject.toml <<'EOF'
   [build-system]
   requires = ["setuptools"]
   build-backend = "setuptools.build_meta"
   [project]
   name = "preprod-py-pkg"
   version = "1.0.0"
   description = "Preprod test package"
   EOF
   echo 'def hello(): return "preprod-pypi-ok"' > /tmp/pypkg/preprod_py_pkg/__init__.py

   python3 -m build /tmp/pypkg
   twine upload --repository-url "$AR_URL/repository/pypi-hosted/" \
     -u "$AR_ADMIN_USER" -p "$AR_ADMIN_PASS" /tmp/pypkg/dist/*
   ```
2. Установите пакет через `pip` в чистое venv и проверьте PEP 691 JSON:
   ```bash
   python3 -m venv /tmp/venv-hosted
   /tmp/venv-hosted/bin/pip install --no-cache-dir \
     --index-url "https://${AR_ADMIN_USER}:${AR_ADMIN_PASS}@${AR_HOST}/repository/pypi-hosted/simple/" \
     preprod-py-pkg==1.0.0
   /tmp/venv-hosted/bin/python -c "import preprod_py_pkg; print(preprod_py_pkg.hello())"

   # Проверка PEP 691 JSON API
   curl -fsS -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     -H "Accept: application/vnd.pypi.simple.v1+json" \
     "$AR_URL/repository/pypi-hosted/simple/preprod-py-pkg/" | jq .
   ```
3. **Проверка Proxy (`pypi-proxy`) к реальному `pypi.org`:**
   ```bash
   python3 -m venv /tmp/venv-proxy
   /tmp/venv-proxy/bin/pip install --no-cache-dir \
     --index-url "https://${AR_ADMIN_USER}:${AR_ADMIN_PASS}@${AR_HOST}/repository/pypi-proxy/simple/" \
     requests==2.32.3
   ```
   Убедитесь, что `requests`, `urllib3`, `idna`, `certifi`, `charset-normalizer` появились в `pypi-proxy` (Web UI → *Обзор*), а повторная установка работает быстрее из локального кэша.

---

### 3.5. Формат `npm` (Hosted `npm login`/`publish`/`dist-tag` + Proxy к `https://registry.npmjs.org`)

**Создание репозиториев:**
- `npm-hosted` (`format: npm`, `type: hosted`)
- `npm-proxy` (`format: npm`, `type: proxy`, `remote_url: https://registry.npmjs.org`)

**Проверки Hosted (`npm-hosted`):**
1. Авторизация и публикация scoped-пакета `@preprod/hello-lib`:
   ```bash
   mkdir -p /tmp/npm-pkg && cd /tmp/npm-pkg
   cat > package.json <<'EOF'
   {
     "name": "@preprod/hello-lib",
     "version": "1.0.0",
     "main": "index.js",
     "description": "Preprod scoped npm package"
   }
   EOF
   echo 'module.exports = () => "preprod-npm-ok";' > index.js

   # Авторизация (получение Bearer-токена)
   npm login --registry="$AR_URL/repository/npm-hosted/"
   npm whoami --registry="$AR_URL/repository/npm-hosted/"

   # Публикация, управление dist-tag и поиск
   npm publish --registry="$AR_URL/repository/npm-hosted/"
   npm dist-tag add @preprod/hello-lib@1.0.0 stable --registry="$AR_URL/repository/npm-hosted/"
   npm dist-tag ls @preprod/hello-lib --registry="$AR_URL/repository/npm-hosted/"
   ```
2. Установка опубликованного пакета в чистый проект:
   ```bash
   mkdir -p /tmp/npm-consumer && cd /tmp/npm-consumer
   npm init -y
   npm install @preprod/hello-lib --registry="$AR_URL/repository/npm-hosted/"
   node -e 'console.log(require("@preprod/hello-lib")())'
   # Ожидается: preprod-npm-ok
   ```
3. **Проверка Proxy (`npm-proxy`) к реальному `registry.npmjs.org`:**
   ```bash
   mkdir -p /tmp/npm-proxy-test && cd /tmp/npm-proxy-test
   npm init -y
   npm install --cache /tmp/npm-empty-cache \
     --registry="$AR_URL/repository/npm-proxy/" \
     lodash@4.17.21 @types/node@22.10.0
   ```
   Убедитесь в Web UI, что и обычный (`lodash`), и scoped (`@types/node`) пакеты закэшировались.

---

### 3.6. Формат `oci` (Docker образы + Helm OCI + Path-routing + Выделенный порт + Proxy)

**Создание репозиториев:**
- `oci-hosted` (`format: oci`, `type: hosted`, `http_port: 5000` — для проверки обоих режимов: Path-routing и выделенный порт)
- `oci-dockerhub-proxy` (`format: oci`, `type: proxy`, `remote_url: https://registry-1.docker.io`)

**Проверки Hosted (`oci-hosted`):**
1. **Path-routing на основном порту:**
   ```bash
   echo "$AR_ADMIN_PASS" | docker login "$AR_HOST" -u "$AR_ADMIN_USER" --password-stdin

   docker pull alpine:3.21
   docker tag alpine:3.21 "$AR_HOST/oci-hosted/demo/alpine:3.21"
   docker push "$AR_HOST/oci-hosted/demo/alpine:3.21"

   # Удаляем локальный тег и скачиваем обратно из Artifact Registry
   docker rmi "$AR_HOST/oci-hosted/demo/alpine:3.21"
   docker pull "$AR_HOST/oci-hosted/demo/alpine:3.21"
   ```
2. **Выделенный порт (`$AR_OCI_PORT`, без префикса репозитория в имени образа):**
   ```bash
   echo "$AR_ADMIN_PASS" | docker login "${AR_HOST}:${AR_OCI_PORT}" -u "$AR_ADMIN_USER" --password-stdin
   docker tag alpine:3.21 "${AR_HOST}:${AR_OCI_PORT}/demo/alpine:dedicated"
   docker push "${AR_HOST}:${AR_OCI_PORT}/demo/alpine:dedicated"
   docker pull "${AR_HOST}:${AR_OCI_PORT}/demo/alpine:dedicated"
   ```
3. **Helm OCI чарт:**
   ```bash
   helm create /tmp/preprod-chart
   helm package /tmp/preprod-chart -d /tmp
   echo "$AR_ADMIN_PASS" | helm registry login "$AR_HOST" -u "$AR_ADMIN_USER" --password-stdin
   helm push /tmp/preprod-chart-0.1.0.tgz "oci://${AR_HOST}/oci-hosted/charts"
   helm pull "oci://${AR_HOST}/oci-hosted/charts/preprod-chart" --version 0.1.0 -d /tmp/helm-out
   ```
4. **Проверка Proxy (`oci-dockerhub-proxy`) к реальному Docker Hub:**
   ```bash
   docker pull "${AR_HOST}/oci-dockerhub-proxy/library/busybox:1.36"
   docker run --rm "${AR_HOST}/oci-dockerhub-proxy/library/busybox:1.36" echo "oci-proxy-ok"
   ```
   Убедитесь, что манифест и слои (`blobs`) сохранились в BlobStore и видны в Web UI → *Обзор* → `oci-dockerhub-proxy`.

---

### 3.7. Зеркалирование (`type: mirroring`) для `rpm` и `apt` (новое в v1.1.0)

**Создание репозиториев (Web UI → *Репозитории* → тип `mirroring`):**
- `rpm-mirror-resign` (`format: rpm`, `type: mirroring`, `signing_mode: re_sign`, `prune: false`, `architectures: ["x86_64", "noarch"]`, `exclude_debuginfo: true`, `keep_last_n_versions: 2`)
- `rpm-mirror-verbatim` (`format: rpm`, `type: mirroring`, `signing_mode: upstream_verbatim`, `prune: false`)
- `apt-mirror-resign` (`format: apt`, `type: mirroring`, `signing_mode: re_sign`, `prune: true`, `distribution: bookworm`, `components: ["main"]`, `architectures: ["amd64"]`)

**Проверки:**
1. **Предпросмотр объёма (`Dry-Run`) до скачивания:**
   ```bash
   curl -fsS -X POST -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" \
     "$AR_URL/api/v1/repositories/rpm-mirror-resign/mirror/dry-run" | jq .
   ```
   Ожидается: JSON с полями `total_packages`, `filtered_packages`, `to_download_count`, `to_download_bytes`, `skipped_count`, `to_prune_count`, `free_disk_bytes`, `sufficient_disk`.
2. **Запуск синхронизации, живой прогресс (SSE) и режим `re_sign`:**
   - В Web UI откройте карточку `rpm-mirror-resign` и нажмите **Синхронизировать** (или `POST /api/v1/repositories/rpm-mirror-resign/mirror/sync`).
   - Проконтролируйте live progress-bar (скачано / пропущено / ошибок / объём) и появление записи в истории (`GET .../mirror/runs`) со статусом `success`.
   - Проверьте, что сгенерирован локальный `repodata/repomd.xml` и подпись `repodata/repomd.xml.asc`, а `dnf makecache` с локальным ключом `/api/v1/repositories/rpm-mirror-resign/gpg-key` проходит успешно.
3. **Инкрементальная повторная синхронизация и защита `prune`:**
   - Повторно запустите синхронизацию — все уже скачанные пакеты пропускаются (`packages_skipped > 0`, `packages_downloaded == 0`).
   - При `prune: false` пакеты, удалённые на upstream, сохраняются в локальном зеркале; при `prune: true` (например, в `apt-mirror-resign`) они удаляются **только** при завершении синхронизации с `0` ошибок.
4. **Режим `upstream_verbatim` (1-в-1):**
   - Выполните синхронизацию `rpm-mirror-verbatim` — локальный `repodata/repomd.xml` и его `repomd.xml.asc` побайтово совпадают с upstream и валидируются исходным ключом вендора.
5. **Строгий Read-Only для клиентской записи:**
   ```bash
   curl -i -u "$AR_ADMIN_USER:$AR_ADMIN_PASS" -T /tmp/sample.txt \
     "$AR_URL/repository/rpm-mirror-resign/forbidden.rpm"
   # Ожидается: HTTP 403 Forbidden
   ```
6. **Остановка синхронизации и Cron-задача:**
   - Проверьте прерывание долгой синхронизации кнопкой **Остановить** (`POST .../mirror/stop` → статус `cancelled`).
   - В *Задачи (Cron)* убедитесь, что доступна и выполняется задача `repository.mirror-sync`.

### 3.8. Дополнительные форматы v2 (`maven2`, `helm` classic, `nuget` v3, `go`, `cargo`) — новое в `v1.1.9`–`v1.1.10-2`

- **`maven2` (`hosted` / `proxy` → `https://repo1.maven.org/maven2`):** проверить `PUT` `.jar`/`.pom`/timestamped `SNAPSHOT`, генерацию `maven-metadata.xml`, `archetype-catalog.xml` и checksum sidecars (`.md5`/`.sha1`/`.sha256`/`.sha512`), `STRICT` layout (`400` на некорректный путь), задачи `maven.rebuild-metadata` и `maven.remove-snapshots`.
- **`helm` classic (`hosted` / `proxy` → `https://prometheus-community.github.io/helm-charts`):** проверить `helm package` + `POST /api/charts`, `index.yaml` с `SHA-256` `digest`, `helm repo add` / `helm repo update` / `helm search repo` / `helm pull`, задачу `helm.rebuild-index`.
- **`nuget` v3 (`hosted` / `proxy` → `https://api.nuget.org/v3/index.json`):** проверить `PUT /api/v2/package` с заголовком `X-NuGet-ApiKey: ar_pat_...`, `/v3/index.json`, `v3/flatcontainer`, `v3/registration`, `v3/search` и `DELETE`. *(Windows не требуется.)*
- **`go` (`hosted` / `proxy` → `https://proxy.golang.org`):** проверить `go get` / `go run` с `GOPROXY`, `GONOSUMDB`, `~/.netrc` и case-encoding (`!a` ↔ `A`), `@v/list`, `@latest`, задачу `go.rebuild-index`.
- **`cargo` (`hosted` / `proxy` → `https://index.crates.io`):** проверить `config.json` (`auth-required` и перезапись `dl`), `cargo publish` (с `Authorization: ar_pat_...`), `cargo run` (зависимости из `hosted` и `proxy`), `yank`/`unyank`, задачу `cargo.rebuild-index`.

---

## 4. Этап 3 — Поиск, политики, планировщик и эксплуатационные функции

| ID | Подсистема | Сценарий проверки | Ожидаемый результат |
|---|---|---|---|
| **O-01** | **BrowseNode & FTS Search** | Web UI → *Поиск*: поиск по имени `preprod`, по формату (`pypi`, `npm`, `oci`), по SHA-256 загруженного файла | Точные совпадения, работают переходы в карточку ассета и скачивание |
| **O-02** | **Routing Rules** | Создать правило `BLOCK` с regex `^/forbidden/.*` и привязать к `raw-hosted`. Выполнить `GET/PUT` в `/repository/raw-hosted/forbidden/test.txt` | HTTP `403 Forbidden`, остальные пути доступны |
| **O-03** | **Content Selectors (CSEL)** | Создать селектор `format == "raw" and path =^ "/releases/"`, нажать **Предпросмотр (Preview)** | Возвращаются только ассеты из `/releases/` в `raw`-репозиториях |
| **O-04** | **Cleanup Policies + CSV Dry-Run** | Создать политику для `raw-hosted` (например, `asset_regex: .*sample\.txt`, `retain_last_n: 0`), выполнить **Preview**, скачать **CSV Dry-Run**, затем привязать к репозиторию и запустить задачу `repository.cleanup` | Preview и CSV показывают точный список кандидатов; после `repository.cleanup` ассеты удалены |
| **O-05** | **Cron Scheduler (16 задач)** | Поочерёдно вручную запустить ключевые задачи: `repository.browse-rebuild`, `repository.search-rebuild`, `apt.rebuild-metadata`, `rpm.rebuild-metadata`, `maven.rebuild-metadata`, `maven.remove-snapshots`, `helm.rebuild-index`, `go.rebuild-index`, `cargo.rebuild-index`, `repository.mirror-sync`, `oci.gc-unreferenced-blobs`, `blobstore.recalculate`, `blobstore.compact` | Все задачи завершаются со статусом `SUCCESS`, в истории отображаются логи, в реальном времени приходят SSE-уведомления |
| **O-06** | **SSL TrustStore** | Импортировать корпоративный CA (PEM или через *Импорт с хоста `host:443`*), затем протестировать проксирование на HTTPS-репозиторий с этим CA | Hot-reload без рестарта сервера, SSL-верификация проходит успешно |
| **O-07** | **Outbound HTTP Proxy** | Настроить корпоративный HTTP-прокси и `NonProxyHosts` в Web UI → *HTTP-прокси* | Запросы к внешним upstream идут через прокси, локальные хосты — напрямую |
| **O-08** | **Email (SMTP)** | Задать параметры SMTP в Web UI → *Email (SMTP)* и нажать «Отправить тестовое письмо» | Письмо доставлено, пароль в БД зашифрован (AES-256-GCM) |
| **O-09** | **Webhooks (HMAC-SHA256)** | Настроить webhook на тестовый приёмник (например, `webhook.site` / локальный эхо-сервер) с секретом. Загрузить файл в `raw-hosted` | Приёмник получает `POST` с событием `asset.created` и валидной подписью `X-ArtifactRegistry-Signature-256` |
| **O-10** | **Audit Log (с IP клиента)** | Web UI → *Журнал аудита*: проверить столбцы `Дата / Время`, `Пользователь`, `IP`, `Действие`, `Объект`, `Статус`; отфильтровать по `admin` и действию `create` / `login` | Зафиксированы все административные действия с реальным IP-адресом клиента (`X-Forwarded-For` / `X-Real-IP` / `RemoteAddr`), временем и статусом |
| **O-11** | **Live Logs & динамический `slog`** | Web UI → *Поддержка и логи*: переключить уровень логирования `info` → `debug` → `info` | В потоке Live Logs немедленно появляются `DEBUG`-записи без перезапуска сервиса |
| **O-12** | **Support ZIP** | Скачать Support ZIP, распаковать и проверить содержимое | Архив содержит `config.json` (все секреты и DSN-пароли заменены на `***REDACTED***`), `sysinfo.json`, `goroutines.txt`, `blobstores.json`, `repositories.json`, `recent.log` |

---

## 5. Этап 4 — Надёжность, отказ и нагрузочный тест

1. **Read-Only Freeze:**
   - Включите *Read-Only Freeze* в Web UI.
   - Попытайтесь загрузить артефакт (`PUT` в `raw-hosted` или `docker push`) → ожидается `503 Service Unavailable`.
   - Попытайтесь скачать существующий артефакт (`GET`, `docker pull`) → ожидается `200 OK`.
   - Выключите *Read-Only Freeze* → запись снова работает.
2. **Персистентность после рестарта:**
   - Перезапустите сервис: `sudo systemctl restart artifact-registry`.
   - Проверьте, что все репозитории, выделенный порт OCI (`5000`), расписания Cron, SSL TrustStore и ранее загруженные артефакты доступны без потери данных.
3. **Устойчивость к сбою upstream (Proxy Negative Cache & Offline):**
   - Временно заблокируйте доступ к upstream (или укажите недоступный порт) — убедитесь, что уже закэшированные артефакты продолжают отдаваться клиентам.
4. **Базовый нагрузочный тест (параллельные загрузки/скачивания):**
   - Запустите 20–50 конкурентных `curl` / `docker pull` / `pip install` потоков (например, через `hey` или `k6`) на 5–10 минут.
   - Контролируйте `/metrics` (отсутствие утечек горутин, стабильный RSS, доля ошибок `5xx == 0%`, отсутствие deadlocks в PostgreSQL).

---

## 6. Критерии приёмки (Go / No-Go для выката в Production)

Выход в production разрешён (**GO**), если выполнены все условия:
- [ ] Пройдены 100% Smoke и Security тестов (**S-01 – S-07**), включая строгий гранулярный анонимный доступ и редактирование репозиториев.
- [ ] Подтверждена работа всех 11 форматов (`raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`, `maven2`, `helm` classic, `nuget` v3, `go`, `cargo`) в режимах `hosted` и `proxy` с реальными клиентами и реальными upstream-репозиториями.
- [ ] Подтверждена работа Mirroring (`rpm` и `apt`) в режимах `re_sign` и `upstream_verbatim`, `Dry-Run`, переключателя `prune`, строгого `PUT 403` и Cron-задачи `repository.mirror-sync`.
- [ ] Подписи GPG для `apt` и `rpm` проходят проверку стандартными утилитами `apt-get` и `dnf`.
- [ ] Docker/Podman `push/pull` и Helm OCI работают без буферизационных ошибок и таймаутов через Reverse Proxy.
- [ ] Пройдены эксплуатационные тесты (**O-01 – O-12**), включая фиксацию клиентского IP в *Журнале аудита* и маскирование секретов в Support ZIP.
- [ ] Выполнено и проверено резервное копирование + восстановление тестового дампа БД и BlobStore.
- [ ] При нагрузочном тестировании `5xx == 0%`, перезапуск `systemd` занимает < 5 секунд без потери данных.
