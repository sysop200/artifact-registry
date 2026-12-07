#!/bin/bash
# ==============================================================================
# Скрипт первичной настройки и миграции Artifact Registry (/opt/artifact-registry)
# Вызывается автоматически при установке/обновлении .deb и .rpm пакетов.
# Поддерживает переопределение параметров при установке через ENV:
#   AR_INSTALL_PORT=8081
#   AR_INSTALL_BASE_URL="http://repo.example.com:8081"
#   AR_INSTALL_DB_DSN="postgres://user:pass@db-host:5432/artifact_registry?sslmode=require"
#   AR_INSTALL_SKIP_DB=1
# ==============================================================================
set -euo pipefail

AR_HOME="/opt/artifact-registry"
AR_BIN="${AR_HOME}/bin/artifact-registry"
AR_CONF="${AR_HOME}/config.yaml"
AR_ENV="${AR_HOME}/env"
AR_USER="artifact-registry"
AR_GROUP="artifact-registry"

if [[ -f "${AR_ENV}" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "${AR_ENV}"
  set +a
fi

# 1. Системная учётная запись и каталоги
NOLOGIN_BIN="/usr/sbin/nologin"
[[ -x /sbin/nologin ]] && NOLOGIN_BIN="/sbin/nologin"

if ! getent group "${AR_GROUP}" >/dev/null 2>&1; then
  groupadd --system "${AR_GROUP}"
fi
if ! getent passwd "${AR_USER}" >/dev/null 2>&1; then
  useradd --system \
    --gid "${AR_GROUP}" \
    --home-dir "${AR_HOME}" \
    --no-create-home \
    --shell "${NOLOGIN_BIN}" \
    "${AR_USER}"
fi

mkdir -p "${AR_HOME}/data/blobs/default" "${AR_HOME}/logs"
chown -R "${AR_USER}:${AR_GROUP}" "${AR_HOME}/data" "${AR_HOME}/logs"
chmod 0750 "${AR_HOME}/data" "${AR_HOME}/data/blobs" "${AR_HOME}/data/blobs/default" "${AR_HOME}/logs"

if [[ -f "${AR_CONF}" ]]; then
  chown root:"${AR_GROUP}" "${AR_CONF}"
  chmod 0640 "${AR_CONF}"
fi

# 2. Опциональные переопределения параметров при установке (если заданы)
if [[ -n "${AR_INSTALL_PORT:-}" && -f "${AR_CONF}" ]]; then
  sed -i -E "s|^([[:space:]]*port:[[:space:]]*)[0-9]+|\1${AR_INSTALL_PORT}|" "${AR_CONF}"
fi
if [[ -n "${AR_INSTALL_BASE_URL:-}" && -f "${AR_CONF}" ]]; then
  esc_url="${AR_INSTALL_BASE_URL%/}"
  sed -i -E "s|^([[:space:]]*base_url:[[:space:]]*).*|\1\"${esc_url}\"|" "${AR_CONF}"
fi
if [[ -n "${AR_INSTALL_DB_DSN:-}" && -f "${AR_CONF}" ]]; then
  escaped_dsn="${AR_INSTALL_DB_DSN//&/\\&}"
  sed -i -E "s|^([[:space:]]*dsn:[[:space:]]*).*|\1\"${escaped_dsn}\"|" "${AR_CONF}"
fi

# 3. Автоинициализация локальной PostgreSQL (если пароль в config.yaml ещё не задан)
PG_BIN_DIR=""
PSQL_BIN=""
PG_ISREADY_BIN=""

resolve_pg_tools() {
  local hint_dir="${1:-}"
  local candidate_dirs=()
  if [[ -n "${hint_dir}" ]]; then
    candidate_dirs+=("${hint_dir}")
  fi
  candidate_dirs+=("/usr/bin" "/usr/local/bin")
  local ver
  for ver in 18 17 16 15; do
    candidate_dirs+=("/usr/pgsql-${ver}/bin")
  done

  PSQL_BIN=""
  PG_BIN_DIR=""
  if [[ -n "${hint_dir}" && -x "${hint_dir}/psql" ]]; then
    PSQL_BIN="${hint_dir}/psql"
    PG_BIN_DIR="${hint_dir}"
  elif command -v psql >/dev/null 2>&1; then
    PSQL_BIN="$(command -v psql)"
    PG_BIN_DIR="$(dirname "${PSQL_BIN}")"
  else
    local dir
    for dir in "${candidate_dirs[@]}"; do
      if [[ -x "${dir}/psql" ]]; then
        PSQL_BIN="${dir}/psql"
        PG_BIN_DIR="${dir}"
        break
      fi
    done
  fi

  PG_ISREADY_BIN=""
  if [[ -n "${hint_dir}" && -x "${hint_dir}/pg_isready" ]]; then
    PG_ISREADY_BIN="${hint_dir}/pg_isready"
  elif command -v pg_isready >/dev/null 2>&1; then
    PG_ISREADY_BIN="$(command -v pg_isready)"
  else
    local dir
    for dir in "${candidate_dirs[@]}"; do
      if [[ -x "${dir}/pg_isready" ]]; then
        PG_ISREADY_BIN="${dir}/pg_isready"
        break
      fi
    done
  fi

  if [[ -n "${PG_BIN_DIR}" && ":${PATH}:" != *":${PG_BIN_DIR}:"* ]]; then
    export PATH="${PG_BIN_DIR}:${PATH}"
  fi
}

ensure_local_postgres() {
  local pg_unit=""
  local pg_setup=""
  local pg_data=""
  local pg_hint_dir=""

  systemctl daemon-reload >/dev/null 2>&1 || true

  # Определяем активный или доступный systemd-юнит PostgreSQL
  for unit in postgresql postgresql-18 postgresql-17 postgresql-16 postgresql-15; do
    if [[ -f "/usr/lib/systemd/system/${unit}.service" || -f "/lib/systemd/system/${unit}.service" || -f "/etc/systemd/system/${unit}.service" ]] \
       || systemctl list-unit-files "${unit}.service" 2>/dev/null | grep -q "${unit}.service"; then
      pg_unit="${unit}"
      break
    fi
  done

  # Для RHEL / RED OS: если кластер ещё не инициализирован — запускаем initdb и включаем scram-sha-256
  if command -v postgresql-setup >/dev/null 2>&1; then
    pg_setup="postgresql-setup"
    pg_data="/var/lib/pgsql/data"
  else
    for ver in 18 17 16 15; do
      if [[ -x "/usr/pgsql-${ver}/bin/postgresql-${ver}-setup" ]]; then
        pg_setup="/usr/pgsql-${ver}/bin/postgresql-${ver}-setup"
        pg_data="/var/lib/pgsql/${ver}/data"
        pg_hint_dir="/usr/pgsql-${ver}/bin"
        [[ -z "${pg_unit}" ]] && pg_unit="postgresql-${ver}"
        break
      fi
    done
  fi

  resolve_pg_tools "${pg_hint_dir}"

  if [[ -n "${pg_setup}" && -n "${pg_data}" && ! -f "${pg_data}/PG_VERSION" ]]; then
    echo "[artifact-registry] Инициализация локального кластера PostgreSQL (${pg_setup})..."
    "${pg_setup}" --initdb >/dev/null 2>&1 || "${pg_setup}" initdb >/dev/null
  fi

  if [[ -n "${pg_data}" && -f "${pg_data}/pg_hba.conf" ]]; then
    sed -i -E "s|^(host[[:space:]]+all[[:space:]]+all[[:space:]]+127\.0\.0\.1/32[[:space:]]+)(ident|peer)|\1scram-sha-256|" "${pg_data}/pg_hba.conf"
    sed -i -E "s|^(host[[:space:]]+all[[:space:]]+all[[:space:]]+::1/128[[:space:]]+)(ident|peer)|\1scram-sha-256|" "${pg_data}/pg_hba.conf"
  fi

  # Для Debian / Astra: проверяем наличие кластера и запускаем службу
  if command -v pg_lsclusters >/dev/null 2>&1; then
    if [[ -z "$(pg_lsclusters -h 2>/dev/null)" ]] && command -v pg_createcluster >/dev/null 2>&1; then
      local pg_ver
      pg_ver="$(ls /usr/lib/postgresql 2>/dev/null | sort -V | tail -n1 || true)"
      if [[ -n "${pg_ver}" ]]; then
        pg_createcluster "${pg_ver}" main --start >/dev/null
      fi
    fi
  fi

  if [[ -n "${pg_unit}" ]]; then
    systemctl enable "${pg_unit}.service" >/dev/null 2>&1 || true
    systemctl restart "${pg_unit}.service" 2>/dev/null || systemctl start "${pg_unit}.service"
    for _ in $(seq 1 20); do
      if [[ -n "${PG_ISREADY_BIN}" ]]; then
        if su -s /bin/sh postgres -c "'${PG_ISREADY_BIN}' -q" >/dev/null 2>&1; then
          break
        fi
      elif [[ -n "${PSQL_BIN}" ]]; then
        if su -s /bin/sh postgres -c "'${PSQL_BIN}' -Atqc 'SELECT 1'" >/dev/null 2>&1; then
          break
        fi
      fi
      sleep 0.5
    done
  fi
}

if [[ "${AR_INSTALL_SKIP_DB:-0}" != "1" ]] && grep -q "REPLACE_WITH_AUTO_DB_PASSWORD" "${AR_CONF}" 2>/dev/null; then
  if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    ensure_local_postgres
  fi

  resolve_pg_tools
  if id -u postgres >/dev/null 2>&1 && [[ -n "${PSQL_BIN}" && -x "${PSQL_BIN}" ]]; then
    DB_PASS="$(openssl rand -hex 16)"
    echo "[artifact-registry] Настройка локальной БД PostgreSQL (роль registry, БД artifact_registry)..."
    (
      cd /tmp
      su -s /bin/sh postgres -c "'${PSQL_BIN}' -v ON_ERROR_STOP=1" <<SQL
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'registry') THEN
    CREATE ROLE registry WITH LOGIN PASSWORD '${DB_PASS}';
  ELSE
    ALTER ROLE registry WITH LOGIN PASSWORD '${DB_PASS}';
  END IF;
END
\$\$;
SELECT 'CREATE DATABASE artifact_registry WITH OWNER = registry ENCODING = ''UTF8'' TEMPLATE = template0'
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'artifact_registry')\gexec
GRANT ALL PRIVILEGES ON DATABASE artifact_registry TO registry;
\connect artifact_registry
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
GRANT ALL ON SCHEMA public TO registry;
ALTER DATABASE artifact_registry OWNER TO registry;
SQL
    ) >/dev/null
    sed -i "s|REPLACE_WITH_AUTO_DB_PASSWORD|${DB_PASS}|g" "${AR_CONF}"
  else
    echo "[artifact-registry] ВНИМАНИЕ: локальный PostgreSQL не готов — укажите DSN в ${AR_CONF} вручную." >&2
  fi
fi

# 4. Восстановление SELinux-контекстов (для RED OS / RHEL / Rocky)
if command -v restorecon >/dev/null 2>&1; then
  restorecon -RF "${AR_HOME}" /usr/bin/artifact-registry >/dev/null 2>&1 || true
fi

# 5. Миграции БД и запуск systemd
if ! grep -q "REPLACE_WITH_AUTO_DB_PASSWORD" "${AR_CONF}" 2>/dev/null; then
  echo "[artifact-registry] Применение миграций PostgreSQL..."
  su -s /bin/sh "${AR_USER}" -c "${AR_BIN} migrate -c ${AR_CONF}"
fi

if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
  systemctl daemon-reload
  systemctl enable artifact-registry.service >/dev/null 2>&1 || true
  if ! grep -q "REPLACE_WITH_AUTO_DB_PASSWORD" "${AR_CONF}" 2>/dev/null; then
    systemctl restart artifact-registry.service
  fi
fi

echo "=============================================================================="
echo " Artifact Registry установлен в ${AR_HOME}"
echo " Конфигурация:     ${AR_CONF}"
echo " Сервис systemd:   systemctl status artifact-registry"
echo " Логи:             ${AR_HOME}/logs/registry.log (и journalctl -u artifact-registry)"
if [[ -f "${AR_HOME}/data/admin.password" ]]; then
  echo " Пароль admin:     ${AR_HOME}/data/admin.password"
fi
echo "=============================================================================="
