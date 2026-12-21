# Инструкция по развёртыванию Artifact Registry v1.1.10-1 на распределённых серверах (RHEL-совместимые ОС)

Настоящее руководство описывает полную пошаговую установку **Artifact Registry v1.1.10-1** на двух раздельных серверах:
- **Сервер БД (`<DB_IP>`)** — выделенный сервер **PostgreSQL 16+**;
- **Сервер приложений (`<APP_IP>`)** — **RHEL / Rocky Linux / AlmaLinux / Oracle Linux / РЕД ОС** (x86_64) со статическим бинарником `artifact-registry` (`CGO_ENABLED=0`, без зависимости от системной `glibc`), `systemd`, `firewalld`, `SELinux` и опциональным Nginx TLS Reverse Proxy.

> **Приёмочное тестирование после установки:** чек-лист проверки всех 11 форматов (`raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`, `maven2`, `helm` classic, `nuget` v3, `go`, `cargo`), зеркалирования (`mirroring`) и эксплуатационных функций находится в [../PREPROD_TESTING_PLAN.md](../PREPROD_TESTING_PLAN.md).

---

## Состав файлов в каталоге `docs/standalone_install/`

| Файл | Назначение | Куда копировать |
|---|---|---|
| [README.md](README.md) | Настоящая пошаговая инструкция | — |
| [init-db.sql](init-db.sql) | SQL-скрипт создания роли `registry`, БД `artifact_registry` и расширений `pgcrypto`, `pg_trgm` | На **Сервер БД** (выполняется разово от `postgres`) |
| [config.yaml](config.yaml) | Шаблон конфигурации для работы с удалённым PostgreSQL | На **Сервер приложений**: `/etc/artifact-registry/config.yaml` |
| [artifact-registry.service](artifact-registry.service) | `systemd`-юнит для распределённой схемы (без локального `postgresql.service`) | На **Сервер приложений**: `/etc/systemd/system/artifact-registry.service` |
| [nginx-artifact-registry.conf](nginx-artifact-registry.conf) | Опциональный конфиг Nginx (HTTPS + OCI streaming + SSE) | На **Сервер приложений**: `/etc/nginx/conf.d/artifact-registry.conf` |

---

## 1. Архитектура и сетевая матрица

```mermaid
flowchart LR
    Clients["Клиенты и CI/CD<br/>(Browser, dnf/apt, pip, npm, docker/helm, mvn, dotnet, go, cargo)"] -->|HTTPS 443 или HTTP 8081| App["Сервер приложений (&lt;APP_IP&gt;)<br/>RHEL / Rocky / РЕД ОС<br/>artifact-registry v1.1.10-1 + FileBlobStore"]
    App -->|TCP 5432 TLS<br/>pgx/v5| DB[("Сервер БД (&lt;DB_IP&gt;)<br/>PostgreSQL 16+<br/>pgcrypto + pg_trgm")]
    App -.->|HTTPS 443 outbound<br/>Proxy / Mirroring| Upstream["Внешние / внутренние<br/>upstream-репозитории"]
```

### Сетевые доступы
| Откуда | Куда | Порт / Протокол | Назначение |
|---|---|---|---|
| Пользователи, CI/CD, хосты ОС | `<APP_IP>` | `443/TCP` (или `8081/TCP`) | Web UI, REST API, `/repository/*`, `/v2/*` (OCI Path-routing) |
| Пользователи Docker/OCI *(опционально)* | `<APP_IP>` | `5000+/TCP` | Выделенные порты OCI-репозиториев (если включены в настройках) |
| `<APP_IP>` | `<DB_IP>` | `5432/TCP` | Подключение к PostgreSQL (ограничить источником `<APP_IP>/32`) |
| `<APP_IP>` | Upstream-реестры | `443/TCP`, `80/TCP` | Только если используются `proxy` или `mirroring` репозитории |

### Минимальные и рекомендуемые ресурсы
- **Сервер приложений (`<APP_IP>`):** Linux x86_64 (RHEL 8/9, Rocky 9, AlmaLinux 9, РЕД ОС 8), 2–8 vCPU, 2–8 ГБ RAM, диск SSD/NVMe под `FileBlobStore` (с запасом ≥ 30% свободного места под пакеты и зеркала).
- **Сервер БД (`<DB_IP>`):** PostgreSQL **16+** (+ пакет `contrib`), 2–4 vCPU, 2–8 ГБ RAM, SSD под `PGDATA`.

---

## 2. Шаг 1 — Настройка Сервера БД (`<DB_IP>`)

### 2.1. Установка PostgreSQL 16+ и обязательного пакета `contrib`
Миграция `00001_core_storage.sql` использует расширения `pgcrypto` и `pg_trgm`, поэтому на сервере БД обязательно должен быть установлен пакет `contrib`:

```bash
# Вариант для официального репозитория PGDG (RHEL / Rocky / AlmaLinux 9):
sudo dnf install -y postgresql16-server postgresql16-contrib

# Вариант для системного репозитория (РЕД ОС / AppStream):
# sudo dnf install -y postgresql-server postgresql-contrib
```

Если кластер БД ещё не инициализирован:
```bash
sudo /usr/pgsql-16/bin/postgresql-16-setup initdb   # для PGDG
# либо: sudo postgresql-setup --initdb              # для системного пакета
sudo systemctl enable --now postgresql-16           # или postgresql
```

### 2.2. Создание роли, БД и расширений через `init-db.sql`
Скопируйте [init-db.sql](init-db.sql) на Сервер БД, **замените пароль `CHANGE_ME_STRONG_PASSWORD` на надёжный** и выполните:

```bash
sed -i "s/CHANGE_ME_STRONG_PASSWORD/ВАШ_НАДЁЖНЫЙ_ПАРОЛЬ/g" init-db.sql
sudo -u postgres psql -v ON_ERROR_STOP=1 -f init-db.sql
```
В конце вывода должны отобразиться оба расширения: `pgcrypto` и `pg_trgm`.

### 2.3. Сетевые настройки `postgresql.conf` и `pg_hba.conf`
Путь к конфигам PostgreSQL на RHEL-совместимых ОС обычно `/var/lib/pgsql/16/data/` (PGDG) или `/var/lib/pgsql/data/` (системный пакет).

1. В **`postgresql.conf`** проверьте/задайте:
   ```ini
   listen_addresses = '*'                # или конкретный внутренний IP <DB_IP>
   port = 5432
   max_connections = 100                 # должно быть больше database.max_conns (25) с запасом
   password_encryption = scram-sha-256
   ssl = on                              # рекомендуется для межсерверного трафика
   ```
   *(Если `ssl = on`, убедитесь, что в `PGDATA` лежат `server.crt` и `server.key` с владельцем `postgres:postgres` и правами `0600` на ключ.)*

2. В **`pg_hba.conf`** добавьте правило доступа **только с IP Сервера приложений `<APP_IP>`**:
   ```text
   # TYPE   DATABASE           USER      ADDRESS           METHOD
   hostssl  artifact_registry  registry  <APP_IP>/32       scram-sha-256
   ```
   *(Если серверы находятся в изолированном VLAN и TLS для PostgreSQL не используется, укажите `host` вместо `hostssl`, а в `config.yaml` — `sslmode=disable`.)*

3. Перезапустите PostgreSQL и откройте порт `5432` в `firewalld` **только для `<APP_IP>`**:
   ```bash
   sudo systemctl restart postgresql-16   # или postgresql
   sudo ss -tlnp | grep 5432

   sudo firewall-cmd --permanent \
     --add-rich-rule='rule family="ipv4" source address="<APP_IP>/32" port protocol="tcp" port="5432" accept'
   sudo firewall-cmd --reload
   sudo firewall-cmd --list-rich-rules
   ```

---

## 3. Шаг 2 — Проверка связности с Сервера приложений (`<APP_IP>`)

Выполните на **Сервере приложений** до установки сервиса:

```bash
# 1. Проверка доступности TCP-порта 5432 на Сервере БД
timeout 5 bash -c '</dev/tcp/<DB_IP>/5432' && echo "TCP 5432 OK"

# 2. Проверка аутентификации, TLS и расширений (если установлен клиент psql)
psql "postgres://registry:<DB_PASSWORD>@<DB_IP>:5432/artifact_registry?sslmode=require&connect_timeout=10" \
  -c "SELECT version();" \
  -c "SELECT extname FROM pg_extension WHERE extname IN ('pgcrypto', 'pg_trgm');"
```

---

## 4. Шаг 3 — Установка Artifact Registry v1.1.10-1 на Сервере приложений (`<APP_IP>`)

### 4.1. Скачивание бинарника и проверка контрольной суммы SHA-256
```bash
curl -fSL -o artifact-registry-linux-amd64 \
  "https://git.cisec.ru/admin/artifact-registry/releases/download/v1.1.10-1/artifact-registry-linux-amd64"
curl -fSL -o artifact-registry-linux-amd64.sha256 \
  "https://git.cisec.ru/admin/artifact-registry/releases/download/v1.1.10-1/artifact-registry-linux-amd64.sha256"

sha256sum -c artifact-registry-linux-amd64.sha256
```
*(Если на препрод-сервере нет прямого доступа к `git.cisec.ru`, скопируйте оба файла через `scp`/`rsync` и также выполните `sha256sum -c`.)*

### 4.2. Создание пользователя, каталогов и установка бинарника
```bash
sudo useradd --system --home-dir /var/lib/artifact-registry --shell /sbin/nologin artifact-registry

sudo mkdir -p /etc/artifact-registry \
              /var/lib/artifact-registry/blobs/default \
              /var/log/artifact-registry

sudo install -m 0755 ./artifact-registry-linux-amd64 /usr/local/bin/artifact-registry

sudo chown -R artifact-registry:artifact-registry /var/lib/artifact-registry /var/log/artifact-registry
sudo chmod 0750 /var/lib/artifact-registry /var/log/artifact-registry
```

> **Выделенный диск под BlobStore (рекомендуется для препрода/продакшена):**
> Если пакеты и зеркала хранятся на отдельном разделе (например `/mnt/artifacts`):
> ```bash
> sudo mkdir -p /mnt/artifacts/blobs/default
> sudo chown -R artifact-registry:artifact-registry /mnt/artifacts
> sudo chmod 0750 /mnt/artifacts
> ```
> Укажите `default_blobstore_path: "/mnt/artifacts/blobs/default"` в `config.yaml` и добавьте `/mnt/artifacts` в `ReadWritePaths=` файла `artifact-registry.service`.

### 4.3. Восстановление SELinux-контекстов и проверка бинарника (RHEL / Rocky / РЕД ОС)
При копировании бинарника из `/home` или `/tmp` на RHEL-совместимых ОС с SELinux `Enforcing` важно восстановить контексты, иначе `systemd` получит `Permission denied`:

```bash
sudo restorecon -Rv /usr/local/bin/artifact-registry \
                    /etc/artifact-registry \
                    /var/lib/artifact-registry \
                    /var/log/artifact-registry

/usr/local/bin/artifact-registry version
# Ожидаемый вывод: artifact-registry 1.1.10-1
```

### 4.4. Установка и редактирование `config.yaml`
Скопируйте [config.yaml](config.yaml) в `/etc/artifact-registry/config.yaml`:

```bash
sudo cp ./config.yaml /etc/artifact-registry/config.yaml
sudo chown root:artifact-registry /etc/artifact-registry/config.yaml
sudo chmod 0640 /etc/artifact-registry/config.yaml
sudo nano /etc/artifact-registry/config.yaml
```

Обязательно проверьте и заполните в `/etc/artifact-registry/config.yaml`:
1. `server.host`: `"127.0.0.1"` (если ставите Nginx на этот же сервер) или `"0.0.0.0"` (если работаете напрямую на порту `8081`).
2. `server.base_url` и `server.cors.allowed_origins`: реальный URL препрода (без `/` в конце).
3. `database.dsn`: актуальные `<DB_PASSWORD>`, `<DB_IP>` и `sslmode`.
4. `security.cookie_secure`: **`true`** при работе по HTTPS; **`false`** — только если временно тестируете по чистому HTTP (`http://<APP_IP>:8081`), иначе браузер не сохранит cookie сессии `AR_SESSION`.
5. `outbound.allow_private_cidrs`: укажите корпоративные подсети (например `["10.0.0.0/8", "192.168.0.0/16"]`), если будете проксировать/зеркалировать внутренние репозитории.

### 4.5. Применение миграций на удалённой БД
Запустите миграции явно от имени системного пользователя `artifact-registry` (создадутся таблицы версий `00001`–`00005`):

```bash
sudo -u artifact-registry /usr/local/bin/artifact-registry migrate -c /etc/artifact-registry/config.yaml
```
Успешный выход с кодом `0` подтверждает корректность DSN, пароля, TLS и прав на удалённом PostgreSQL.

### 4.6. Установка `systemd`-юнита и запуск сервиса
```bash
sudo cp ./artifact-registry.service /etc/systemd/system/artifact-registry.service
sudo restorecon -v /etc/systemd/system/artifact-registry.service
sudo systemctl daemon-reload
sudo systemctl enable --now artifact-registry
sudo systemctl status artifact-registry
```

Просмотр логов старта:
```bash
sudo journalctl -u artifact-registry -n 50 --no-pager
```

### 4.7. Настройка `firewalld`
- **Вариант А — прямой доступ на порт `8081` (без Nginx):**
  ```bash
  sudo firewall-cmd --permanent --add-port=8081/tcp
  sudo firewall-cmd --reload
  ```
- **Вариант Б — работа за Nginx (HTTPS `443`, рекомендуется):**
  1. Установите Nginx и скопируйте [nginx-artifact-registry.conf](nginx-artifact-registry.conf):
     ```bash
     sudo dnf install -y nginx
     sudo cp ./nginx-artifact-registry.conf /etc/nginx/conf.d/artifact-registry.conf
     # Отредактируйте server_name и пути к ssl_certificate / ssl_certificate_key:
     sudo nano /etc/nginx/conf.d/artifact-registry.conf
     ```
  2. Разрешите Nginx сетевые подключения в SELinux и откройте порты `80`/`443`:
     ```bash
     sudo setsebool -P httpd_can_network_connect 1
     sudo nginx -t
     sudo systemctl enable --now nginx

     sudo firewall-cmd --permanent --add-service=http
     sudo firewall-cmd --permanent --add-service=https
     sudo firewall-cmd --reload
     ```

---

## 5. Шаг 4 — Первичная проверка и защита ключей

1. **Проверьте пробы здоровья и готовности** (`/readyz` выполняет реальный `pgx.Ping` до удалённого PostgreSQL):
   ```bash
   curl -fsS http://127.0.0.1:8081/healthz && echo
   curl -fsS http://127.0.0.1:8081/readyz && echo
   curl -fsS http://127.0.0.1:8081/metrics | head -n 5
   ```
   Ожидается `{"status":"ok"}` и `{"status":"ready"}`.

2. **Получите одноразовый пароль администратора `admin`:**
   ```bash
   sudo cat /var/lib/artifact-registry/admin.password
   ```
   Откройте Web UI по `base_url`, войдите как `admin` и сразу смените пароль — файл `admin.password` удалится автоматически.

3. **Сделайте резервную копию мастер-ключа шифрования `master.key`:**
   ```bash
   sudo ls -la /var/lib/artifact-registry/master.key
   ```
   Сохраните этот файл в защищённом хранилище секретов (Vault/KMS/офлайн-сейф). Без `master.key` при восстановлении БД на новом сервере будет невозможно расшифровать сохранённые GPG-ключи APT/RPM, пароли upstream-прокси и SMTP.

4. **Проведите приёмочное тестирование** по полному плану: [../PREPROD_TESTING_PLAN.md](../PREPROD_TESTING_PLAN.md).

---

## 6. Эксплуатация распределённой схемы (бэкап и обновление)

### Консистентное резервное копирование
1. Включите режим **Read-Only Freeze** (Web UI → *Система → Read-Only* или API `PUT /api/v1/system/read-only` с `{"frozen":true}`).
2. Выполните дамп удалённой БД:
   ```bash
   pg_dump -Fc "postgres://registry:<DB_PASSWORD>@<DB_IP>:5432/artifact_registry?sslmode=require" \
     > /backup/ar-db-$(date +%F).dump
   ```
3. Скопируйте данные `FileBlobStore`, ключ и конфиг с App-сервера:
   ```bash
   rsync -aH --delete /var/lib/artifact-registry/blobs/ /backup/ar-blobs/
   cp /var/lib/artifact-registry/master.key /backup/ar-master.key
   cp /etc/artifact-registry/config.yaml /backup/ar-config.yaml
   ```
4. Отключите **Read-Only Freeze** (`{"frozen":false}`).

### Обновление версии
1. Выполните резервное копирование.
2. Остановите сервис на App-сервере: `sudo systemctl stop artifact-registry`.
3. Замените `/usr/local/bin/artifact-registry` новым бинарником (проверив `sha256sum -c`) и выполните `sudo restorecon -v /usr/local/bin/artifact-registry`.
4. Примените миграции: `sudo -u artifact-registry /usr/local/bin/artifact-registry migrate -c /etc/artifact-registry/config.yaml`.
5. Запустите сервис: `sudo systemctl start artifact-registry` и проверьте `/readyz`.

---

## 7. Быстрая диагностика типовых проблем на RHEL-совместимых ОС

| Симптом | Вероятная причина | Решение |
|---|---|---|
| `systemd`: `status=203/EXEC` или `Permission denied` при старте | Неверный SELinux-контекст бинарника `/usr/local/bin/artifact-registry` | `sudo restorecon -v /usr/local/bin/artifact-registry` |
| Nginx отдаёт `502 Bad Gateway` при работающем `:8081` | SELinux запрещает `httpd` подключаться к бэкенду | `sudo setsebool -P httpd_can_network_connect 1` |
| Вход в Web UI проходит (`200 OK`), но сразу сбрасывается на `/login` | Включён `cookie_secure: true`, а доступ идёт по `http://` | Включите HTTPS либо временно поставьте `cookie_secure: false` |
| `migrate` падает на `CREATE EXTENSION pgcrypto/pg_trgm` | Не установлен `postgresql-contrib` на сервере БД или расширения не созданы | Установите `postgresql16-contrib` и выполните [init-db.sql](init-db.sql) от `postgres` |
| `proxy` / `mirroring` не подключается к внутреннему серверу (`SSRF blocked`) | Внутренняя подсеть не добавлена в белый список Anti-SSRF | Добавьте CIDR в `outbound.allow_private_cidrs` в `config.yaml` и перезапустите сервис |
| Ошибка записи в BlobStore на отдельном диске `/mnt/...` | `ProtectSystem=strict` в `systemd` блокирует запись вне `ReadWritePaths` | Добавьте путь тома в `ReadWritePaths=` в `artifact-registry.service` + `daemon-reload` |
