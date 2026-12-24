# Установка и эксплуатация Artifact Registry (`.deb` / `.rpm`)

**Artifact Registry** поставляется в виде системных пакетов **`.deb`** (Astra Linux 1.8 / Debian 12+ / Ubuntu 22.04+) и **`.rpm`** (RED OS 8 / RHEL / Rocky / AlmaLinux) с автоматической настройкой локальной PostgreSQL 16+ и `systemd`-сервиса.

> Подключение **внешней (удалённой) PostgreSQL** и готовый шаблон **Nginx Reverse Proxy** приведены в [docs/standalone_install/README.md](standalone_install/README.md).

---

## 1. Системные требования

| Параметр | Минимум (dev / lab) | Рекомендуется (prod) |
| --- | --- | --- |
| **ОС** | Linux `x86_64` (`systemd`) | Astra Linux 1.8 SE / Debian 12+ / RED OS 8 / RHEL 9 |
| **CPU / RAM** | 2 vCPU / 4 ГБ RAM | 4+ vCPU / 8+ ГБ RAM |
| **БД** | PostgreSQL 16+ (`pgcrypto`, `pg_trgm`) | PostgreSQL 16–18 (`contrib` обязательно) |
| **Диск** | 20+ ГБ (`ext4` / `xfs`) | Отдельный том под `/opt/artifact-registry/data` (или внешние BlobStore) |

---

## 2. Установка из пакета

```bash
# Astra Linux / Debian / Ubuntu
sudo apt install ./artifact-registry_1.1.10-7_amd64.deb

# RED OS / RHEL / Rocky / AlmaLinux
sudo dnf install ./artifact-registry-1.1.10-7.x86_64.rpm
```

Пакет устанавливает:
- `/opt/artifact-registry/bin/artifact-registry` (симлинк `/usr/bin/artifact-registry`);
- `/opt/artifact-registry/config.yaml` (конфигурация, не перезаписывается при обновлении);
- `/opt/artifact-registry/data/blobs/default`, `/opt/artifact-registry/data/tmp` (`TMPDIR`) и `/opt/artifact-registry/logs/`;
- `systemd`-юнит `artifact-registry.service` (`/lib/systemd/system/` или `/usr/lib/systemd/system/`);
- ротацию логов `/etc/logrotate.d/artifact-registry` (`daily`, `rotate 14`, `maxsize 100M`, `copytruncate`).

После установки скрипт `setup-instance.sh` автоматически создаёт пользователя `artifact-registry`, инициализирует локальную PostgreSQL (если установлена) и запускает сервис.

### Вынесение BlobStore на отдельный диск

Юнит использует `ProtectSystem=strict`. Если каталог `BlobStore` размещён вне `/opt/artifact-registry` (например, `/mnt/mirror`), добавьте его через `systemd` drop-in:

```bash
sudo systemctl edit artifact-registry
```

```ini
[Unit]
RequiresMountsFor=/mnt/mirror

[Service]
ReadWritePaths=/opt/artifact-registry /mnt/mirror
```

```bash
sudo chown -R artifact-registry:artifact-registry /mnt/mirror
sudo systemctl daemon-reload && sudo systemctl restart artifact-registry
```

---

## 3. Первый вход и настройка безопасности

1. Получите одноразовый пароль администратора `admin`:
   ```bash
   sudo cat /opt/artifact-registry/data/admin.password
   ```
2. Откройте Web UI (или через Nginx HTTPS) и войдите под `admin`.
3. Пройдите мастер первого входа (смена пароля, политика анонимного доступа). После смены пароля `admin.password` удалится автоматически.
4. Для работы по HTTPS задайте в `/opt/artifact-registry/config.yaml`:
   ```yaml
   server:
     base_url: "https://registry.example.com"
     trusted_proxies: ["127.0.0.1/32", "::1/128"]
   security:
     cookie_secure: true
   ```
5. Перезапустите сервис: `sudo systemctl restart artifact-registry`.

---

## 4. Настройка Reverse Proxy (Nginx + TLS + Docker/OCI + SSE)

Готовый шаблон конфигурации находится в [docs/standalone_install/nginx-artifact-registry.conf](standalone_install/nginx-artifact-registry.conf).

```bash
sudo cp docs/standalone_install/nginx-artifact-registry.conf /etc/nginx/conf.d/artifact-registry.conf
# Отредактируйте server_name и пути ssl_certificate / ssl_certificate_key
# Для RHEL/RED OS с SELinux Enforcing:
sudo setsebool -P httpd_can_network_connect 1
sudo nginx -t && sudo systemctl reload nginx
```

Ключевые параметры шаблона: `client_max_body_size 0`, `proxy_request_buffering off`, `proxy_buffering off`, `proxy_set_header Connection ""`, увеличенные таймауты (`900s`, для SSE `/api/v1/events/stream` — `3600s`).

---

## 5. Внешняя (удалённая) PostgreSQL

Если используется выделенный сервер СУБД вместо локального:
1. Выполните [docs/standalone_install/init-db.sql](standalone_install/init-db.sql) на сервере БД (подробности в [docs/standalone_install/README.md](standalone_install/README.md)).
2. Укажите `database.dsn` в `/opt/artifact-registry/config.yaml` (или `AR_DATABASE__DSN`) и перезапустите `artifact-registry` — миграции применятся автоматически при старте.

---

## 6. Эксплуатация, резервное копирование и обновление

### Мониторинг и диагностика
- `GET /healthz` — проверка живости процесса;
- `GET /readyz` — готовность приложения и доступность PostgreSQL;
- `GET /metrics` — метрики Prometheus (HTTP, `artifact_registry_db_pool_*`, `artifact_registry_proxy_meta_cache_*`); по умолчанию доступен с loopback/trusted proxies;
- `GET /api/docs` — автономная документация OpenAPI 3.1;
- Логи: `/opt/artifact-registry/logs/registry.log` (JSON, ротация через `/etc/logrotate.d/artifact-registry`).

### Резервное копирование
Сохраняйте **вместе** (данные `master.key` обязательны для расшифровки секретов в БД):
1. Дамп БД: `pg_dump -Fc -U registry artifact_registry > ar-db.dump`
2. Мастер-ключ и конфиг: `/opt/artifact-registry/data/master.key`, `/opt/artifact-registry/config.yaml`
3. Каталоги `BlobStore`: `/opt/artifact-registry/data/blobs/` (и внешние точки монтирования)

### Обновление версии
```bash
# Astra Linux / Debian / Ubuntu
sudo apt install ./artifact-registry_<NEW_VERSION>_amd64.deb

# RED OS / RHEL / Rocky / AlmaLinux
sudo dnf upgrade ./artifact-registry-<NEW_VERSION>.x86_64.rpm
```

Файл `/opt/artifact-registry/config.yaml` и `/etc/logrotate.d/artifact-registry` сохраняются (`conffiles` / `%config(noreplace)`). Миграции БД применяются автоматически при перезапуске сервиса.
