# Развёртывание лабораторного стенда Artifact Registry (`repo.cisec.local`)

Настоящий документ фиксирует структуру лабораторного стенда и все шаги по развёртыванию полного стека тестирования **Artifact Registry** (первично `v1.1.1`, обновлён до **`v1.1.10-2`**) на серверной ВМ под управлением **RED OS 8.0.3 (x86_64)**.

---

## 1. Структура лабораторного стенда (Сервер + Клиенты)

```mermaid
flowchart LR
    Workstation["Рабочая станция инженера<br/>Web Browser + SSH/SCP<br/>hosts: 172.31.6.8 repo.cisec.local"] -->|HTTPS 443 / SSH 22| Server
    ClientRpm["Клиентская АРМ №1 (ВМ)<br/>172.31.6.9 · RED OS 8.0.3<br/>dnf / pip / npm / docker / helm / go / cargo<br/>SELinux: Disabled · без firewalld"] -->|HTTPS 443 (TLS truststore)<br/>repo.cisec.local| Server["Сервер Artifact Registry (ВМ)<br/>172.31.6.8 · repo.cisec.local<br/>RED OS 8.0.3 · /opt (200 ГБ ext4)<br/>Nginx 1.30.7 → AR v1.1.10-2 (:8081)<br/>PostgreSQL 18.6 (:5432)"]
    ClientApt["Клиентская АРМ №2 (ВМ)<br/>172.31.6.10 · astra-funtst<br/>Astra Linux 1.8.5 SE (x86_64)<br/>apt / dpkg / curl / python3"] -->|HTTPS 443<br/>repo.cisec.local| Server
    Server -->|HTTPS 443 outbound<br/>Proxy / Mirroring| Upstream["Внешние репозитории<br/>repo2.red-soft.ru, deb.debian.org,<br/>pypi.org, registry.npmjs.org, Docker Hub"]
```

### Узлы лабораторного стенда

| Узел | IP / FQDN | ОС и ресурсы | Роль и ключевое состояние |
|---|---|---|---|
| **Сервер Artifact Registry** | `172.31.6.8` / `repo.cisec.local` | RED OS 8.0.3 (`x86_64`), `2 vCPU`, `4 ГБ RAM`, `/` (`44 ГБ`) + `/opt` (`200 ГБ ext4`, `/dev/nvme0n2p1`) | **Nginx 1.30.7** (TLS 443 + HTTP→HTTPS 301) → **Artifact Registry `v1.1.10-2`** (`127.0.0.1:8081`, `/opt/artifact-registry`, 13 BlobStore: `default`, `astralinux`, `pypi`, `npm`, `docker`, `redos-nexus`, `apt-hosted`, `rpm-hosted`, `maven2`, `helm`, `nuget`, `go`, `cargo`; 20 репозиториев) + **PostgreSQL 18.6** (`127.0.0.1:5432`). SELinux `Disabled`, `firewalld` неактивен, включён анонимный доступ на чтение. |
| **Клиентская АРМ №1 (RPM)** | `172.31.6.9` | RED OS 8.0.3 (`x86_64`, обновлена с 8.0 через `redos-8.0-proxy`), `2 vCPU`, `2 ГБ RAM`, `/` (`46 ГБ`) | Клиентская ОС для тестирования (`dnf`, `pip`, `npm`, `docker-ce 29.9.3`, `helm 4.3.0`, `curl`). SELinux `Disabled`, `firewalld` удалён, `/etc/hosts` (`172.31.6.8 repo.cisec.local`), CA truststore, `/etc/yum.repos.d/RedOS-{Base,Updates}.repo` → `redos-8.0-proxy` (оригиналы в `/home/localadmin/yum.repos.d.backup/`), `python3-pip 25.1.1` (`~/.config/pip/pip.conf` + `~/.netrc` → `pypi-proxy`), `nodejs v26.13.0` + `npm 11.20.0` (`~/.npmrc` + PAT → `npm-proxy`), `docker` / `helm` (`docker login` / `helm registry login repo.cisec.local`). |
| **Клиентская АРМ №2 (APT/DEB)** | `172.31.6.10` (`astra-funtst`) | Astra Linux `1.8.7` (`1.8_x86-64`, Variant `se`, обновлена с `1.8.5` через `astralinux-1.8-proxy`, ядро `6.12.95-1-generic`), `2 vCPU`, `1.9 GiB RAM` (+ `4 GiB` swap), диск `50 ГБ` LVM (`/` `15G`, `/home` `11G`, `/boot` `1G`) | Клиентская ОС для тестирования APT/DEB (`apt 2.6.1`, `dpkg 1.21.22`, `dpkg-deb`, `curl`, `wget`, `gpg`, `openssl`, `python3 3.11.2`). Переведена в `multi-user.target` без GUI и лишних пакетов, `firewalld`/`ufw`/`apparmor` неактивны, в `/etc/hosts` добавлено `172.31.6.8 repo.cisec.local`, самоподписной сертификат `repo.cisec.local.crt` добавлен в системный CA truststore, `/etc/apt/sources.list` переключён на `https://repo.cisec.local/repository/astralinux-1.8-proxy/{repository-main,repository-extended}/` (оригинал сохранён в `/home/localadmin/apt.sources.list.backup`). |

> **Разрешение на работу с клиентскими ВМ стенда:** на лабораторном стенде на клиентских ВМ **`172.31.6.9`** и **`172.31.6.10`** разрешено выполнять любые команды (включая установку/удаление пакетов, настройку ОС, перезагрузку и отключение) **без дополнительных запросов подтверждения**.

### Сводка параметров сервера (`172.31.6.8`)

| Параметр | Значение |
|---|---|
| **IP-адрес ВМ** | `172.31.6.8` |
| **FQDN (имитация)** | `repo.cisec.local` |
| **ОС** | RED OS 8.0.3 (`x86_64`) |
| **Том для ПО и BlobStore** | `/opt` (`/dev/nvme0n2p1`, `ext4`, `200 ГБ`, `defaults,noatime`) |
| **СУБД** | **PostgreSQL 18.6** (`postgresql-18.service`, `127.0.0.1:5432`) |
| **БД / Роль / Пароль** | `artifact_registry` / `registry` / `ArLabPg2026Strong91` |
| **Приложение** | **Artifact Registry `1.1.10-2`** (`/opt/artifact-registry/bin/artifact-registry`, слушает `127.0.0.1:8081`, миграция БД `6`) |
| **Каталог данных и BlobStore** | `/opt/artifact-registry/data` (BlobStore `default`: `/opt/artifact-registry/data/blobs/default`) |
| **Лог приложения** | `/opt/artifact-registry/logs/registry.log` (JSON) |
| **Reverse Proxy** | **Nginx `1.30.7`** (`80/TCP` → `301 HTTPS`, `443/TCP` TLS 1.2/1.3 + HTTP/2) |
| **TLS-сертификат** | Самоподписной RSA 4096 (`/etc/nginx/ssl/repo.cisec.local.crt`), срок `36500` дней (`2026-12-03` — `2126-11-09`), SAN: `DNS:repo.cisec.local`, `IP:172.31.6.8` |
| **Web UI URL** | `https://repo.cisec.local` (OpenAPI 3.1: `https://repo.cisec.local/api/docs`) |
| **Учётные данные Web UI** | Логин: **`admin`**, пароль: **`12345678`** |

---

## 2. Шаг 1 — Установка пакетов PostgreSQL 18 и Nginx

Установлены 64-разрядные пакеты **PostgreSQL 18** (`18.6`) с расширениями `contrib` и **Nginx** (`1.30.7`) из штатного репозитория `updates` RED OS:

```bash
sudo dnf install -y postgresql18-server.x86_64 postgresql18-contrib.x86_64 nginx.x86_64
```

---

## 3. Шаг 2 — Инициализация и настройка PostgreSQL 18

1. Инициализирован кластер БД (`/var/lib/pgsql/18/data`):
   ```bash
   sudo /usr/pgsql-18/bin/postgresql-18-setup initdb
   ```

2. В `/var/lib/pgsql/18/data/pg_hba.conf` включена парольная аутентификация `scram-sha-256` для локальных TCP-подключений (`127.0.0.1/32` и `::1/128`):
   ```bash
   PGDATA=/var/lib/pgsql/18/data
   sudo sed -i -E "s|^(host[[:space:]]+all[[:space:]]+all[[:space:]]+127\.0\.0\.1/32[[:space:]]+).*|\1scram-sha-256|" "$PGDATA/pg_hba.conf"
   sudo sed -i -E "s|^(host[[:space:]]+all[[:space:]]+all[[:space:]]+::1/128[[:space:]]+).*|\1scram-sha-256|" "$PGDATA/pg_hba.conf"
   ```

3. Включён и запущен сервис `postgresql-18`:
   ```bash
   sudo systemctl enable --now postgresql-18
   ```

4. Созданы роль `registry`, база данных `artifact_registry` (`UTF8`) и обязательные расширения `pgcrypto` и `pg_trgm`:
   ```bash
   sudo -u postgres /usr/pgsql-18/bin/psql -v ON_ERROR_STOP=1 <<'SQL'
   CREATE ROLE registry WITH LOGIN PASSWORD 'ArLabPg2026Strong91';
   CREATE DATABASE artifact_registry
     WITH OWNER = registry
          ENCODING = 'UTF8'
          TEMPLATE = template0;
   GRANT ALL PRIVILEGES ON DATABASE artifact_registry TO registry;
   \c artifact_registry
   CREATE EXTENSION IF NOT EXISTS pgcrypto;
   CREATE EXTENSION IF NOT EXISTS pg_trgm;
   GRANT ALL ON SCHEMA public TO registry;
   SQL
   ```

5. Проверено подключение от имени `registry`:
   ```bash
   /usr/pgsql-18/bin/psql "postgres://registry:ArLabPg2026Strong91@127.0.0.1:5432/artifact_registry?sslmode=disable" \
     -c "SELECT version();" \
     -c "SELECT extname FROM pg_extension WHERE extname IN ('pgcrypto','pg_trgm');"
   ```
   Результат: `PostgreSQL 18.6`, активны расширения `pgcrypto` и `pg_trgm`.

---

## 4. Шаг 3 — Развёртывание Artifact Registry v1.1.1 в `/opt/artifact-registry`

1. Статический бинарник `artifact-registry` (`v1.1.1`, `CGO_ENABLED=0`, со встроенным React SPA) скопирован с рабочей станции на ВМ:
   ```bash
   scp -i ~/.ssh/id_ed25519 ./bin/artifact-registry localadmin@172.31.6.8:/tmp/artifact-registry
   ```

2. Создана системная учётная запись `artifact-registry`, структура каталогов в `/opt/artifact-registry` и установлен бинарник (с симлинком в `/usr/local/bin/artifact-registry`):
   ```bash
   sudo useradd --system --home-dir /opt/artifact-registry --shell /sbin/nologin artifact-registry
   sudo mkdir -p /opt/artifact-registry/bin \
                 /opt/artifact-registry/data/blobs/default \
                 /opt/artifact-registry/logs

   sudo install -m 0755 /tmp/artifact-registry /opt/artifact-registry/bin/artifact-registry
   rm -f /tmp/artifact-registry
   sudo ln -sf /opt/artifact-registry/bin/artifact-registry /usr/local/bin/artifact-registry
   ```

3. Создан конфигурационный файл `/opt/artifact-registry/config.yaml`:
   ```yaml
   server:
     host: "127.0.0.1"
     port: 8081
     base_url: "https://repo.cisec.local"
     read_header_timeout: "15s"
     idle_timeout: "120s"
     shutdown_timeout: "30s"
     tls:
       enabled: false
       cert_file: ""
       key_file: ""
     cors:
       enabled: true
       allowed_origins:
         - "https://repo.cisec.local"
       allowed_methods: ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"]
       allowed_headers: ["Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-NuGet-ApiKey"]
       allow_credentials: true

   database:
     dsn: "postgres://registry:ArLabPg2026Strong91@127.0.0.1:5432/artifact_registry?sslmode=disable&application_name=artifact-registry"
     max_conns: 25
     min_conns: 2
     max_conn_lifetime: "30m"
     max_conn_idle_time: "5m"

   storage:
     data_dir: "/opt/artifact-registry/data"
     default_blobstore_name: "default"
     default_blobstore_path: "/opt/artifact-registry/data/blobs/default"
     fsync_writes: true

   security:
     master_key: ""
     jwt_secret: ""
     session_ttl: "30m"
     cookie_name: "AR_SESSION"
     cookie_secure: true
     csrf_enabled: true
     allow_anonymous_by_default: false
     password_min_length: 8

   outbound:
     timeout: "60s"
     dial_timeout: "15s"
     user_agent: "Artifact-Registry/1.1.1"
     allow_private_cidrs: []
     allow_loopback: false

   logging:
     level: "info"
     format: "json"
     file: "/opt/artifact-registry/logs/registry.log"
   ```

4. Выставлены права доступа и применены миграции PostgreSQL (`00001`–`00005`):
   ```bash
   sudo chown -R artifact-registry:artifact-registry /opt/artifact-registry
   sudo chown root:artifact-registry /opt/artifact-registry/config.yaml
   sudo chmod 0640 /opt/artifact-registry/config.yaml
   sudo chmod 0750 /opt/artifact-registry/data /opt/artifact-registry/logs

   /opt/artifact-registry/bin/artifact-registry version
   sudo -u artifact-registry /opt/artifact-registry/bin/artifact-registry migrate -c /opt/artifact-registry/config.yaml
   ```

5. Создан и запущен `systemd`-юнит `/etc/systemd/system/artifact-registry.service`:
   ```ini
   [Unit]
   Description=Artifact Registry — Universal Binary & Package Repository Manager
   Documentation=https://git.cisec.ru/admin/artifact-registry
   After=network-online.target postgresql-18.service
   Wants=network-online.target postgresql-18.service

   [Service]
   Type=simple
   User=artifact-registry
   Group=artifact-registry
   WorkingDirectory=/opt/artifact-registry
   ExecStart=/opt/artifact-registry/bin/artifact-registry serve -c /opt/artifact-registry/config.yaml
   Restart=on-failure
   RestartSec=5s
   TimeoutStopSec=35s
   LimitNOFILE=65536
   NoNewPrivileges=true
   PrivateTmp=true
   ProtectSystem=strict
   ProtectHome=true
   ReadWritePaths=/opt/artifact-registry

   [Install]
   WantedBy=multi-user.target
   ```

   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now artifact-registry
   curl -fsS http://127.0.0.1:8081/healthz
   curl -fsS http://127.0.0.1:8081/readyz
   ```

---

## 5. Шаг 4 — FQDN `repo.cisec.local`, самоподписной сертификат и Nginx Reverse Proxy

1. В `/etc/hosts` на ВМ добавлена запись для локального разрешения FQDN:
   ```bash
   echo "172.31.6.8 repo.cisec.local" | sudo tee -a /etc/hosts
   ```

2. Сгенерирован самоподписной сертификат X.509 v3 (RSA 4096) на максимальный срок **`36500` дней (100 лет: `2026-12-03` — `2126-11-09`)** с расширениями SAN (`DNS:repo.cisec.local`, `IP:172.31.6.8`) и поддержкой импорта как корневого CA:
   ```bash
   sudo mkdir -p /etc/nginx/ssl
   sudo chmod 0755 /etc/nginx/ssl

   sudo tee /etc/nginx/ssl/openssl-repo.cnf >/dev/null <<'EOF'
   [req]
   default_bits       = 4096
   prompt             = no
   default_md         = sha256
   distinguished_name = dn
   x509_extensions    = v3_ext

   [dn]
   C  = RU
   O  = CISEC Lab
   OU = Artifact Registry
   CN = repo.cisec.local

   [v3_ext]
   basicConstraints = critical, CA:TRUE
   keyUsage = critical, digitalSignature, keyEncipherment, keyCertSign
   extendedKeyUsage = serverAuth
   subjectKeyIdentifier = hash
   authorityKeyIdentifier = keyid:always,issuer
   subjectAltName = @alt_names

   [alt_names]
   DNS.1 = repo.cisec.local
   IP.1  = 172.31.6.8
   EOF

   sudo openssl req -x509 -nodes -days 36500 -newkey rsa:4096 \
     -keyout /etc/nginx/ssl/repo.cisec.local.key \
     -out /etc/nginx/ssl/repo.cisec.local.crt \
     -config /etc/nginx/ssl/openssl-repo.cnf

   sudo chmod 0600 /etc/nginx/ssl/repo.cisec.local.key
   sudo chmod 0644 /etc/nginx/ssl/repo.cisec.local.crt
   ```

3. Сертификат добавлен в системное хранилище доверенных CA на самой ВМ:
   ```bash
   sudo cp /etc/nginx/ssl/repo.cisec.local.crt /etc/pki/ca-trust/source/anchors/repo.cisec.local.crt
   sudo update-ca-trust extract
   ```

4. Базовый `/etc/nginx/nginx.conf` сохранён в `/etc/nginx/nginx.conf.orig` и очищен от дефолтного `server`-блока; создан виртуальный хост `/etc/nginx/conf.d/artifact-registry.conf`:
   ```nginx
   upstream artifact_registry {
       server 127.0.0.1:8081;
       keepalive 32;
   }

   server {
       listen 80 default_server;
       listen [::]:80 default_server;
       server_name repo.cisec.local _;
       return 301 https://repo.cisec.local$request_uri;
   }

   server {
       listen 443 ssl default_server;
       listen [::]:443 ssl default_server;
       http2 on;
       server_name repo.cisec.local _;

       ssl_certificate     /etc/nginx/ssl/repo.cisec.local.crt;
       ssl_certificate_key /etc/nginx/ssl/repo.cisec.local.key;
       ssl_protocols       TLSv1.2 TLSv1.3;
       ssl_session_cache   shared:SSL:10m;
       ssl_session_timeout 10m;

       # Без лимита тела запроса (Docker/OCI слои, крупные RPM/DEB/RAW артефакты)
       client_max_body_size 0;
       chunked_transfer_encoding on;

       # Потоковая прокси-передача без буферизации на диск Nginx
       proxy_request_buffering off;
       proxy_buffering off;

       proxy_set_header Host              $http_host;
       proxy_set_header X-Real-IP         $remote_addr;
       proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
       proxy_set_header X-Forwarded-Proto $scheme;
       proxy_set_header Connection        "";

       proxy_connect_timeout 60s;
       proxy_send_timeout    900s;
       proxy_read_timeout    900s;

       # SSE-поток событий реального времени (Live Logs, Mirroring, статус задач)
       location /api/v1/events/stream {
           proxy_pass http://artifact_registry;
           proxy_http_version 1.1;
           proxy_buffering off;
           proxy_cache off;
           proxy_read_timeout 3600s;
       }

       location / {
           proxy_pass http://artifact_registry;
           proxy_http_version 1.1;
       }
   }
   ```

5. Проверена конфигурация и запущен Nginx:
   ```bash
   sudo nginx -t
   sudo systemctl enable --now nginx
   curl -fsS https://repo.cisec.local/healthz
   curl -fsS https://repo.cisec.local/readyz
   ```

---

## 6. Шаг 5 — Первичная настройка Web UI (пароль `admin` → `12345678`) и проверка стека

1. Выполнен первичный onboarding через REST API с одноразовым паролем из `/opt/artifact-registry/data/admin.password` (после выполнения файл `admin.password` удалён автоматически):
   ```bash
   INIT_PASS=$(sudo cat /opt/artifact-registry/data/admin.password)
   curl -fsS -u "admin:${INIT_PASS}" \
     -H "Content-Type: application/json" \
     -d '{"new_password":"12345678","allow_anonymous":false}' \
     https://repo.cisec.local/api/v1/auth/onboarding/complete
   ```

2. Выполнена сквозная проверка работоспособности:
   - `POST https://repo.cisec.local/api/v1/auth/login` с `admin` / `12345678` → `{"user":"admin","onboarding_required":false}`.
   - `GET https://repo.cisec.local/api/v1/auth/me` → `{"authenticated":true,"user":"admin","version":"1.1.1","onboarding":false,"frozen":false}`.
   - `GET http://repo.cisec.local/` → `301 Moved Permanently` → `https://repo.cisec.local/`.
   - `GET https://repo.cisec.local/` → `<title>Artifact Registry — Менеджер артефактов</title>`.
   - `GET https://repo.cisec.local/api/openapi.json` → `{"openapi":"3.1.0","title":"Artifact Registry API","version":"1.1.1"}`.
   - Все 3 сервиса активны (`systemctl is-active postgresql-18 artifact-registry nginx` → `active`).
   - Прослушиваемые порты: `127.0.0.1:5432` (PostgreSQL 18), `127.0.0.1:8081` (Artifact Registry), `0.0.0.0:80` и `0.0.0.0:443` (Nginx).

---

## 7. Подключение с рабочей станции тестировщика

Для открытия Web UI в браузере на локальной рабочей станции добавьте запись в файл `hosts` (`/etc/hosts` на Linux/macOS или `C:\Windows\System32\drivers\etc\hosts` на Windows):

```text
172.31.6.8 repo.cisec.local
```

После этого откройте в браузере **`https://repo.cisec.local`** и войдите под **`admin` / `12345678`**.  
*(При желании исключить предупреждение браузера/клиентов о самоподписном сертификате можно забрать файл `/etc/nginx/ssl/repo.cisec.local.crt` с ВМ и импортировать его в доверенные корневые центры сертификации.)*

---

## 8. Настроенные репозитории на стенде

### 8.1. `redos-8.0-proxy` (RPM Proxy → РЕД ОС 8.0)

- **Имя:** `redos-8.0-proxy`
- **Формат / Тип:** `rpm` / `proxy`
- **Upstream URL:** `https://repo2.red-soft.ru/redos/8.0`
- **BlobStore:** `default` (`/opt/artifact-registry/data/blobs/default`)
- **Политики кэширования:** `content_max_age_minutes: 1440`, `metadata_max_age_minutes: 60`, `negative_cache_enabled: true`, `auto_block: true`
- **URL для `.repo`-файлов клиентов:**
  - Base (`os`): `https://repo.cisec.local/repository/redos-8.0-proxy/$basearch/os`
  - Updates (`updates`): `https://repo.cisec.local/repository/redos-8.0-proxy/$basearch/updates`
- **Проверка:**
  - `dnf makecache` (65 МБ `os` + 114 МБ `updates`) и `dnf repoquery` по обоим путям.
  - Полное обновление клиентской АРМ `172.31.6.9` (`sudo dnf upgrade --refresh -y`, `RED OS 8.0 → 8.0.3`, `gpgcheck=1`): установлено `44` и обновлено `323` пакета (`367` RPM / `513 МБ` за `51 с`, полное время `4 мин 9 с`, ядро `6.12.113-1.red80.x86_64`), **`383 × HTTP 200 OK`** в Nginx, **`0 ERROR / 0 WARN`** в `registry.log`, в BlobStore закэшировано `375` ассетов (`694 МБ`).

### 8.2. `astralinux-1.8-proxy` (Единый APT Proxy → Astra Linux 1.8)

- **Имя:** `astralinux-1.8-proxy`
- **Формат / Тип:** `apt` / `proxy`
- **Upstream URL:** `https://download.astralinux.ru/astra/stable/1.8_x86-64`
- **BlobStore:** `astralinux` (`/opt/artifact-registry/data/blobs/astralinux`)
- **Политики кэширования:** `content_max_age_minutes: 1440`, `metadata_max_age_minutes: 60`, `negative_cache_enabled: true`, `negative_cache_ttl_minutes: 1440`, `auto_block: true`
- **Строки для `/etc/apt/sources.list` клиентов:**
  - Main: `deb https://repo.cisec.local/repository/astralinux-1.8-proxy/repository-main/ 1.8_x86-64 main contrib non-free non-free-firmware`
  - Extended: `deb https://repo.cisec.local/repository/astralinux-1.8-proxy/repository-extended/ 1.8_x86-64 main contrib non-free non-free-firmware`
- **Проверка:**
  - `sudo apt-get update` (`7 927 kB` за `2 с`, полная проверка GPG-подписей `InRelease` ключом `astra-archive.gpg`) и повторный `apt-get update` после перезагрузки (кэш + `304 Not Modified`).
  - Полное обновление клиентской АРМ `172.31.6.10` (`sudo apt-get full-upgrade -y`, `Astra Linux 1.8.5 → 1.8.7`, ядро `6.12.95-1-generic`): обновлено `420` и установлено `17` новых пакетов (`880 MB` за `1 мин 42 с`, общее время `6 мин 7 с`), плюс проверено скачивание пакета `2to3` из `repository-extended`.
  - В Nginx зафиксированы **`1095 × HTTP 200`** и **`2 × HTTP 304`** (единственный `401` — тестовый запуск `apt-get download` без `sudo`), **`0 ERROR / 0 WARN`** в `registry.log`, в BlobStore `astralinux` закэшировано **`447` блобов** (`887 855 912` байт, `850M` на диске: `442` из `repository-main` + `5` из `repository-extended`).

### 8.3. `pypi-proxy` (PyPI Proxy → `https://pypi.org`)

- **Имя:** `pypi-proxy`
- **Формат / Тип:** `pypi` / `proxy`
- **Upstream URL:** `https://pypi.org`
- **BlobStore:** `pypi` (`/opt/artifact-registry/data/blobs/pypi`)
- **Политики кэширования:** `content_max_age_minutes: 1440`, `metadata_max_age_minutes: 60`, `negative_cache_enabled: true`, `negative_cache_ttl_minutes: 1440`, `auto_block: true`
- **URL для `pip` (`~/.config/pip/pip.conf`):** `https://repo.cisec.local/repository/pypi-proxy/simple/` (с системным CA `/etc/pki/tls/certs/ca-bundle.crt` и аутентификацией через `~/.netrc`)
- **Проверка на клиенте `172.31.6.9` (`pip 25.1.1`, `Python 3.11.17`):**
  - Тест 1 (`requests==2.32.3`, холодный кэш, `--no-cache-dir`): установлены `requests-2.32.3`, `urllib3-2.8.0`, `certifi-2026.11.20`, `idna-3.21`, `charset-normalizer-3.5.3` за **`5,89 с`**, `import` успешен.
  - Тест 2 (`rich==13.9.4 pyyaml==6.0.2`, холодный кэш, `--no-cache-dir`): установлены `rich-13.9.4`, `pyyaml-6.0.2`, `pygments-2.21.0`, `markdown-it-py-4.3.0`, `mdurl-0.1.2` (включая бинарный C-wheel `PyYAML`) за **`4,78 с`**, `import` успешен.
  - Тест 3 (`requests==2.32.3` в чистом `venv`, `--no-cache-dir`, повторное получение из кэша AR): установлено за **`2,50 с`**.
  - В Nginx зафиксированы **`48 × HTTP 200`**, **`0 ERROR / 0 WARN`** в `registry.log`, в BlobStore `pypi` закэширован **`31` блоб** (`5 394 952` байт / `5,4M` на диске: `21` `pypi_metadata` + `10` `pypi_package`), `download_bytes: 8 004 412`.

### 8.4. `npm-proxy` (npm Proxy → `https://registry.npmjs.org`)

- **Имя:** `npm-proxy`
- **Формат / Тип:** `npm` / `proxy`
- **Upstream URL:** `https://registry.npmjs.org`
- **BlobStore:** `npm` (`/opt/artifact-registry/data/blobs/npm`)
- **Политики кэширования:** `content_max_age_minutes: 1440`, `metadata_max_age_minutes: 60`, `negative_cache_enabled: true`, `negative_cache_ttl_minutes: 1440`, `auto_block: true`
- **URL для `npm` (`~/.npmrc`):** `https://repo.cisec.local/repository/npm-proxy/` (с `cafile=/etc/pki/tls/certs/ca-bundle.crt` и Bearer `_authToken`, выданным через `PUT /-/user/org.couchdb.user:admin`)
- **Проверка на клиенте `172.31.6.9` (`node v26.13.0`, `npm 11.20.0`):**
  - `npm ping` → `PONG 43ms`, `npm whoami` → `admin`.
  - Тест 1 (`lodash@4.17.21` + scoped `@types/node@22.10.0`, холодный кэш `--cache /tmp/npm-cache-1`): `added 3 packages` за **`4,06 с`**, `require('lodash')` и `@types/node/index.d.ts` проверены.
  - Тест 2 (`axios@1.7.9` с транзитивными зависимостями, холодный кэш): `added 23 packages` за **`6,00 с`**, `require('axios')` проверен.
  - Тест 3 (`lodash@4.17.21` + `@types/node@22.10.0` в новый каталог с пустым локальным кэшем `--cache /tmp/npm-cache-2`, отдача из кэша AR): `added 3 packages` за **`1,22 с`**.
  - В Nginx зафиксированы **`60 × HTTP 200`**, **`1 × HTTP 201`** (`npm login`) и `3 × HTTP 405` (фоновый `POST /-/npm/v1/security/advisories/bulk`), **`0 ERROR`** в `registry.log`, в BlobStore `npm` закэшировано **`52` блоба** (`15 176 361` байт / `15M` на диске: `26` `npm_metadata` + `26` `npm_tarball`), `download_bytes: 27 776 644`.

### 8.5. Docker / OCI Proxy (`dockerhub-proxy`, `ghcr-proxy`, `quay-proxy`)

- **Общий BlobStore:** `docker` (`/opt/artifact-registry/data/blobs/docker`)
- **Настроенные прокси-репозитории (`format: oci`, `type: proxy`, Path-routing `https://repo.cisec.local/v2/<repo>/...`):**
  1. **`dockerhub-proxy`** → `https://registry-1.docker.io` (`oci.index_type: "HUB"` — автоматическое сопоставление коротких имён Docker Hub в `library/*`).
  2. **`ghcr-proxy`** → `https://ghcr.io` (`oci.index_type: "REGISTRY"` — нативные OCI-образы и Helm OCI-чарты).
  3. **`quay-proxy`** → `https://quay.io` (`oci.index_type: "REGISTRY"` — независимый Docker/OCI-реестр с S3/CDN-редиректами).
- **Дополнительные настройки на сервере, выявленные при тесте:**
  - В `/etc/nginx/conf.d/artifact-registry.conf` директива `proxy_set_header Connection "";` перенесена на уровень `server {}` (ранее внутри `location /` она сбрасывала наследование `Host` и `X-Forwarded-Proto`, из-за чего `/v2/` отдавал `realm="http://artifact_registry/v2/token"`).
  - В параметрах исходящего HTTP (`PUT /api/v1/system/http`) `timeout_sec` увеличен с `60` до `300` с для стабильной загрузки слоёв через медленный CloudFront CDN Docker Hub (`~97 КБ/с` на `alpine:3.21`).
- **Проверка на клиенте `172.31.6.9` (`docker-ce 29.9.3`, `helm 4.3.0`):**
  - `docker login repo.cisec.local` и `helm registry login repo.cisec.local` → `Login Succeeded` (Bearer JWT `/v2/token`).
  - `dockerhub-proxy/hello-world:latest`: холодный pull `2,21 с`, запуск контейнера успешен, тёплый pull `0,39 с`.
  - `dockerhub-proxy/alpine:3.21`: холодный pull `39,07 с` (`3.21.10`), тёплый pull `0,56 с`.
  - `ghcr-proxy/stefanprodan/podinfo:6.7.1` (OCI Index, 7 слоёв): холодный pull `5,87 с`, `./podinfo --version` → `6.7.1`, тёплый pull `1,55 с`.
  - `helm pull oci://repo.cisec.local/ghcr-proxy/stefanprodan/charts/podinfo --version 6.7.1` (OCI Manifest): холодный pull `1,64 с` (`podinfo-6.7.1.tgz`), тёплый pull `0,30 с`.
  - `quay-proxy/prometheus/busybox:latest`: холодный pull `3,08 с`, запуск `echo "quay-proxy-ok"` успешен, тёплый pull `0,51 с`.
  - В BlobStore `docker` закэшировано **`30` блобов** (`35 898 049` байт / `35M` на диске), `download_bytes: 71 737 987`; в Nginx по `/v2/*` зафиксированы `73 × HTTP 200` (и `18 × HTTP 401` challenge при handshake), после корректировки таймаута `timeout_sec: 300` — **`0 ERROR`** в `registry.log`.

### 8.6. `redos-nexus-mirror` (RPM Mirror → Yandex RED OS 8.0 3rdparty Nexus)

- **Имя / BlobStore:** `redos-nexus-mirror` / `redos-nexus` (`/opt/artifact-registry/data/blobs/redos-nexus`)
- **Формат / Тип / Режим подписи:** `rpm` / `mirroring` / `re_sign` (`prune: true`, `gpg_sign: true`, локальный GPG-ключ `9D2983DACF763D415CED92DD836FA84C1A7C5E31`)
- **Upstream URL:** `https://mirror.yandex.ru/redos/8.0/x86_64/3rdparty/nexus`
- **Проверка:** Dry-Run + полная синхронизация (3 пакета `sonatype-nexus`: `3.69.0`, `3.70.5`, `3.90.4`, суммарно `903 474 095` байт, `0` ошибок) и проверка доступности метаданных с `172.31.6.9` (`dnf makecache` / `repoquery` / `curl`).

### 8.7. `apt-hosted` и `rpm-hosted` (Hosted-репозитории с пакетами Artifact Registry)

- **`apt-hosted`:** BlobStore `apt-hosted` (`/opt/artifact-registry/data/blobs/apt-hosted`), `format: apt`, `type: hosted`, `distribution: stable`, `component: main`, GPG-подпись `InRelease` (`5645F26FA12A3D59FF1F70E633511D41C3BF6A49`), загружен `artifact-registry_1.1.5_amd64.deb`.
- **`rpm-hosted`:** BlobStore `rpm-hosted` (`/opt/artifact-registry/data/blobs/rpm-hosted`), `format: rpm`, `type: hosted`, `repodata_depth: 0`, `gpg_sign: true` (`85F23E87EC546EDF8B50FD0A7C3616A27CC74608`), загружен `artifact-registry-1.1.5-1.x86_64.rpm`.
- **Проверка:** подпись `InRelease` проверена через `gpg --verify`; на `172.31.6.9` выполнена сквозная установка `sudo dnf install -y artifact-registry` с автоматическим разрешением зависимостей PostgreSQL 16.16, инициализацией БД и запуском `systemd` (`/readyz` → `ready`), после чего тестовая установка на клиенте очищена.

### 8.8. Форматы v2: `maven2`, `helm` (classic), `nuget` v3, `go` и `cargo`

Созданы 5 отдельных BlobStore (`maven2`, `helm`, `nuget`, `go`, `cargo`) и 10 репозиториев (`hosted` + `proxy` для каждого формата, включено анонимное чтение):
- **`maven2-hosted` / `maven2-proxy`** (`https://repo1.maven.org/maven2`): `com.cisec.lab:hello-lib:1.0.0` + `2.0.0-SNAPSHOT` (`maven-metadata.xml`, `archetype-catalog.xml`, checksum sidecars) и реальный `org.slf4j:slf4j-api:2.0.16` с Maven Central.
- **`helm-hosted` / `helm-proxy`** (`https://prometheus-community.github.io/helm-charts`): `cisec-demo-0.1.0.tgz` (`POST /api/charts`) и переписанный `index.yaml` + `prometheus-node-exporter-6.0.1.tgz`.
- **`nuget-hosted` / `nuget-proxy`** (`https://api.nuget.org/v3/index.json`): `Cisec.Lab.Demo 1.0.0` (`X-NuGet-ApiKey` PAT) и реальный `Newtonsoft.Json 13.0.3` с `api.nuget.org`.
- **`go-hosted` / `go-proxy`** (`https://proxy.golang.org`): `cisec.local/LabOrg/demo` (`v1.0.0`, `v1.1.0` с case-encoding `!lab!org`) и реальные `github.com/google/uuid@v1.6.0`, `golang.org/x/sync@v0.10.0`.
- **`cargo-hosted` / `cargo-proxy`** (`https://index.crates.io`): `cisec-lab-demo v0.1.0` (Sparse Index `ci/se/cisec-lab-demo`) и реальный `itoa v1.0.11` (`static.crates.io`).

---

## 9. История обновлений ПО на стенде

### Обновление до `v1.1.2` (2026-12-03)
- Установлен бинарник `artifact-registry 1.1.2` (добавлен футер Web UI с лицензией `Eclipse Public License - v 2.0` и контактами разработчика `Нехорошев М.В, e-mail: sysop200@cisec.ru`):
  ```bash
  sudo systemctl stop artifact-registry
  sudo install -m 0755 -o artifact-registry -g artifact-registry /tmp/artifact-registry-1.1.2 /opt/artifact-registry/bin/artifact-registry
  sudo sed -i 's|Artifact-Registry/1.1.1|Artifact-Registry/1.1.2|g' /opt/artifact-registry/config.yaml
  sudo -u artifact-registry /opt/artifact-registry/bin/artifact-registry migrate -c /opt/artifact-registry/config.yaml
  sudo systemctl start artifact-registry
  ```
- Проверено: `/readyz` → `{"status":"ready"}`, `/api/v1/auth/me` → `"version":"1.1.2"`.

### Обновление до `v1.1.3` (2026-12-04)
- Установлен бинарник `artifact-registry 1.1.3`:
  - Поддержка явных `subpaths` и автообнаружение реальных источников из кэша `InRelease`/`Release` (APT Proxy) и `repomd.xml` (RPM Proxy) с подсказками аутентификации при закрытом анонимном доступе, а также фикс `isAPTMetadataPath` для подпутей.
  - В левое меню под «Обзор» вынесены подпункты форматов (`RAW`, `APT`, `RPM`, `PyPI`, `npm`, `OCI`) для фильтрации списка репозиториев.
- Проверено: `/readyz` → `{"status":"ready"}`, `/api/v1/auth/me` → `"version":"1.1.3"`, автоопределённые сниппеты подключения на живых `astralinux-1.8-proxy` и `redos-8.0-proxy`.

### Обновление до `v1.1.4` (2026-12-04)
- Установлен бинарник `artifact-registry 1.1.4` (по итогам тестирования `pypi-proxy` на реальном `pip 25.1.1`):
  - **Staggered Happy Eyeballs в `internal/httpclient/client.go`:** перебор проверенных IP-адресов с шагом `250 мс` и приоритетом IPv4 (устраняет 15-секундные таймауты `pip`, когда часть IP из DNS-ротации CDN `pypi.org`/`files.pythonhosted.org` недоступна).
  - **Поддержка PEP 658 (`.whl.metadata`) в `internal/formats/pypi/pypi.go`:** `handleProxyPackage` теперь резолвит `<base>.metadata` на реальный URL пакета в `format_kv` (`files.pythonhosted.org`) вместо `404` на `pypi.org`.
- Проверено: `/readyz` → `{"status":"ready"}`, `/api/v1/auth/me` → `"version":"1.1.4"`, `go test -race` (все 16 пакетов PASS), полный сквозной тест `pypi-proxy` на `172.31.6.9`.

### Обновление до `v1.1.5` (2026-12-07)
- Установлен бинарник `artifact-registry 1.1.5`:
  - Исправлен баг кэша TanStack Query v5 при выходе из учётной записи (мгновенный сброс `['me']` и скрытие админ-панели).
  - Улучшена страница **Анонимный доступ** (предупреждение о выключенном глобальном флаге, «Выбрать все» / «Снять все», авто-включение при сохранении прав репозиториев), исправлен `guard` маршрутов и скрыты карточки статистики на `WelcomePage` для неавторизованных пользователей.
  - Выставлен `Cache-Control: no-cache` для `index.html` в `handleSPA`.
- Проверено: `/readyz` → `{"status":"ready"}`, `/api/v1/auth/me` → `"version":"1.1.5"`, проверка выхода и анонимного доступа в headless `chromium` и через `curl` без авторизации.

### Обновления `v1.1.6` – `v1.1.8-6` (2026-12-07 — 2026-12-14)
- Применена миграция `00006_ssl_cert_metadata.sql`, установлены исправления TrustStore CA, автономный `/api/docs`, редактирование квот `BlobStore`, security hardening и этапы 0–5 аудита (`1.1.8-1`…`1.1.8-6`, `go1.27.5`).

### Обновления `v1.1.8-7` – `v1.1.10-2` (2026-12-21 — 2026-12-22)
- **`v1.1.8-7` / `v1.1.8-8`:** восстановлен `Flush()` на `errorCaptureWriter` для SSE `/api/v1/events/stream` и закрыт анонимный доступ к SSE (`401`).
- **`v1.1.9`:** добавлены форматы `maven2`, `helm` classic и `nuget` v3 (+ `X-NuGet-ApiKey` и задачи `maven.rebuild-metadata`, `maven.remove-snapshots`, `helm.rebuild-index`).
- **`v1.1.10`:** добавлены форматы `go` (`GOPROXY`) и `cargo` (Sparse HTTP Registry RFC 2789, прямой `Authorization: ar_pat_...`, задачи `go.rebuild-index`, `cargo.rebuild-index`); созданы и наполнены 5 BlobStore и 10 репозиториев (см. раздел 8.8).
- **`v1.1.10-1`:** `POST /api/v1/security/tokens` возвращает `409 Conflict` на дубль имени PAT; `404` на `GET`/`HEAD /repository/*` логируются на уровне `DEBUG`.
- **`v1.1.10-2`:** исправлен `proxy.go` (`final_url` в логах и `502 Bad Gateway` вместо `500` на неожиданные ответы upstream вроде `302 → *.cdn.yandex.net → 403`), добавлена реальная проверка доступности контента upstream (`POST /api/v1/repositories/{name}/check-upstream` + кнопка/модалка в UI), `favicon.ico`/`favicon.svg` и заголовок «Портал корпоративного репозитория». Проверено вживую на всех `proxy`/`mirroring`-репозиториях стенда (`redos-8.0-proxy` 4/4, `redos-nexus-mirror` 2/2, `astralinux-1.8-proxy` 4/4, `pypi-proxy` 2/2, `npm-proxy` 2/2, `dockerhub-proxy` 3/3, `maven2-proxy` 1/1, `helm-proxy` 2/2, `nuget-proxy` 2/2, `go-proxy` 1/1, `cargo-proxy` 3/3, `apt-hosted` → `400`).


