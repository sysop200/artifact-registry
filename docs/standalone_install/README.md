# Подключение внешних PostgreSQL и Nginx после пакетной установки

В этом каталоге оставлены только конфигурационные файлы, необходимые при развёртывании **Artifact Registry из `.deb`/`.rpm` пакетов** с **внешней (удалённой) БД PostgreSQL** и **Nginx Reverse Proxy**.

## Состав файлов

| Файл | Назначение |
| --- | --- |
| [init-db.sql](init-db.sql) | Инициализация роли `registry`, БД `artifact_registry` и обязательных расширений `pgcrypto`, `pg_trgm` на удалённом сервере PostgreSQL 16+ |
| [nginx-artifact-registry.conf](nginx-artifact-registry.conf) | Шаблон Nginx Reverse Proxy (TLS 1.2/1.3, потоковая загрузка Docker/OCI без буферизации, SSE `/api/v1/events/stream`) |

---

## 1. Настройка удалённого сервера PostgreSQL (`<DB_IP>`)

1. Убедитесь, что установлен пакет `postgresql-contrib` (или `postgresql16-contrib` / `17` / `18`).
2. Замените `CHANGE_ME_STRONG_PASSWORD` в [init-db.sql](init-db.sql) и выполните скрипт:
   ```bash
   sudo -u postgres psql -v ON_ERROR_STOP=1 -f init-db.sql
   ```
3. В `postgresql.conf` задайте `listen_addresses` (например, IP интерфейса внутренней сети) и в `pg_hba.conf` разрешите `scram-sha-256` подключение с `<APP_IP>/32`:
   ```text
   host  artifact_registry  registry  <APP_IP>/32  scram-sha-256
   ```
4. Перезагрузите PostgreSQL и откройте порт `5432/tcp` только с `<APP_IP>`.

## 2. Подключение установленного пакета Artifact Registry к удалённой БД

После установки `.deb`/`.rpm` (см. [../INSTALLATION.md](../INSTALLATION.md)) укажите строку подключения в `/opt/artifact-registry/config.yaml`:

```yaml
database:
  dsn: "postgres://registry:<PASSWORD>@<DB_IP>:5432/artifact_registry?sslmode=disable"
  max_conns: 40
  min_conns: 2
```

*(Для продакшена рекомендуется `sslmode=require` или `verify-full`.)*

Перезапустите сервис — встроенные миграции `goose` применятся автоматически:

```bash
sudo systemctl restart artifact-registry
curl -fsS http://127.0.0.1:8081/readyz
```

## 3. Настройка Nginx Reverse Proxy

```bash
sudo cp nginx-artifact-registry.conf /etc/nginx/conf.d/artifact-registry.conf
# Замените server_name, ssl_certificate и ssl_certificate_key
# Для RHEL / RED OS с SELinux (Enforcing):
sudo setsebool -P httpd_can_network_connect 1
sudo nginx -t && sudo systemctl reload nginx
```

В `/opt/artifact-registry/config.yaml` укажите:

```yaml
server:
  base_url: "https://<FQDN>"
  trusted_proxies: ["127.0.0.1/32", "::1/128"]
security:
  cookie_secure: true
```

## 4. Консистентный бэкап

1. На сервере БД: `pg_dump -Fc -h <DB_IP> -U registry artifact_registry > ar-db.dump`
2. На сервере приложений: `/opt/artifact-registry/data/master.key`, `/opt/artifact-registry/config.yaml` и каталоги `BlobStore` (`/opt/artifact-registry/data/blobs/` + внешние точки монтирования).
