#!/usr/bin/env bash
# ==============================================================================
# Artifact Registry v1.1.0 — Скрипт автоматической установки, обновления и
# полной очистки (для чистой переустановки) на Linux с systemd.
#
# Использование:
#   sudo ./install-artifact-registry.sh install [ОПЦИИ]
#   sudo ./install-artifact-registry.sh upgrade [ОПЦИИ]
#   sudo ./install-artifact-registry.sh clean   [--drop-db] [-y]
#   sudo ./install-artifact-registry.sh reinstall [--drop-db] [ОПЦИИ]
#   ./install-artifact-registry.sh status
#   ./install-artifact-registry.sh --help
# ==============================================================================

set -Eeuo pipefail

# --- Пути по умолчанию --------------------------------------------------------
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "${SCRIPT_DIR}/.." && pwd)"

SERVICE_NAME="artifact-registry"
SERVICE_USER="artifact-registry"
SERVICE_GROUP="artifact-registry"

INSTALL_BIN="/usr/local/bin/artifact-registry"
CONFIG_DIR="/etc/artifact-registry"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
DATA_DIR="/var/lib/artifact-registry"
BLOB_DIR="${DATA_DIR}/blobs/default"
LOG_DIR="/var/log/artifact-registry"
LOG_FILE="${LOG_DIR}/registry.log"
SYSTEMD_UNIT="/etc/systemd/system/${SERVICE_NAME}.service"

# --- Настраиваемые параметры (CLI / ENV) --------------------------------------
BINARY_PATH="${AR_BINARY_PATH:-}"
BUILD_FROM_SRC=false
SETUP_PG=false
DROP_DB=false
FORCE_CONFIG=false
ASSUME_YES=false

LISTEN_HOST="${AR_LISTEN_HOST:-0.0.0.0}"
LISTEN_PORT="${AR_LISTEN_PORT:-8081}"
BASE_URL="${AR_BASE_URL:-}"
COOKIE_SECURE="${AR_COOKIE_SECURE:-auto}"
FSYNC_WRITES="${AR_FSYNC_WRITES:-true}"
LOG_FORMAT="${AR_LOG_FORMAT:-json}"
LOG_LEVEL="${AR_LOG_LEVEL:-info}"

DB_HOST="${AR_DB_HOST:-127.0.0.1}"
DB_PORT="${AR_DB_PORT:-5432}"
DB_NAME="${AR_DB_NAME:-artifact_registry}"
DB_USER="${AR_DB_USER:-registry}"
DB_PASS="${AR_DB_PASS:-}"
DB_SSLMODE="${AR_DB_SSLMODE:-disable}"
DB_DSN="${AR_DB_DSN:-}"

# --- Цвета и логирование ------------------------------------------------------
if [[ -t 1 ]]; then
  C_RESET='\033[0m'
  C_BLUE='\033[1;34m'
  C_GREEN='\033[1;32m'
  C_YELLOW='\033[1;33m'
  C_RED='\033[1;31m'
else
  C_RESET=''; C_BLUE=''; C_GREEN=''; C_YELLOW=''; C_RED=''
fi

log_info()  { printf '%b[INFO]%b  %s\n' "${C_BLUE}"   "${C_RESET}" "$*"; }
log_ok()    { printf '%b[OK]%b    %s\n' "${C_GREEN}"  "${C_RESET}" "$*"; }
log_warn()  { printf '%b[WARN]%b  %s\n' "${C_YELLOW}" "${C_RESET}" "$*" >&2; }
log_error() { printf '%b[ERROR]%b %s\n' "${C_RED}"    "${C_RESET}" "$*" >&2; }
die()       { log_error "$*"; exit 1; }

on_error() {
  local line="$1"
  log_error "Скрипт прерван с ошибкой на строке ${line}."
}
trap 'on_error $LINENO' ERR

# --- Справка ------------------------------------------------------------------
usage() {
  cat <<'EOF'
Artifact Registry v1.1.0 — автоматизация установки, обновления и полной очистки.

СИНТАКСИС:
  install-artifact-registry.sh <КОМАНДА> [ОПЦИИ]

КОМАНДЫ:
  install      Полная установка системы (пользователь, каталоги, конфиг, БД, миграции, systemd)
  upgrade      Обновление бинарника с бэкапом, миграциями и рестартом сервиса
  clean        Полная очистка установки (сервис, бинарник, конфиги, данные, логи, пользователь)
  reinstall    Полная очистка (clean) с последующей чистой установкой (install)
  status       Проверка состояния systemd-сервиса, версии, /healthz и /readyz

ОПЦИИ УСТАНОВКИ / ОБНОВЛЕНИЯ:
  --binary <PATH>         Путь к бинарнику artifact-registry (автопоиск: ./bin/, ../bin/, ./)
  --build                 Собрать фронтенд и Go-бинарник (make build) перед установкой
  --setup-pg              Автоматически создать роль и БД в локальном PostgreSQL (sudo -u postgres)
  --db-dsn <DSN>          Готовая строка подключения PostgreSQL (имеет приоритет над --db-*)
  --db-host <HOST>        Хост PostgreSQL (по умолчанию: 127.0.0.1)
  --db-port <PORT>        Порт PostgreSQL (по умолчанию: 5432)
  --db-name <NAME>        Имя БД PostgreSQL (по умолчанию: artifact_registry)
  --db-user <USER>        Пользователь PostgreSQL (по умолчанию: registry)
  --db-pass <PASS>        Пароль PostgreSQL (при --setup-pg без пароля генерируется автоматически)
  --db-sslmode <MODE>     Режим SSL PostgreSQL (по умолчанию: disable)
  --host <ADDR>           Адрес прослушивания HTTP (по умолчанию: 0.0.0.0)
  --port <PORT>           Порт прослушивания HTTP (по умолчанию: 8081)
  --base-url <URL>        Внешний Base URL (например: https://registry.example.com)
  --cookie-secure <VAL>   auto | true | false (auto: true для https://, false для http://)
  --fsync <true|false>    Включить fsync при записи блобов (по умолчанию: true)
  --log-format <FMT>      Формат логов: json | text (по умолчанию: json)
  --log-level <LVL>       Уровень логов: debug | info | warn | error (по умолчанию: info)
  --force-config          Перезаписать существующий /etc/artifact-registry/config.yaml (с бэкапом)

ОПЦИИ ОЧИСТКИ:
  --drop-db               При clean / reinstall также удалить БД и роль из локального PostgreSQL
  -y, --yes               Не запрашивать интерактивное подтверждение (для CI/автоматизации)

  -h, --help              Показать эту справку

ПРИМЕРЫ:
  # 1. Чистая установка на сервере с локальным PostgreSQL 16+ и автосозданием БД:
  sudo ./docs/install-artifact-registry.sh install --setup-pg --base-url https://registry.example.com

  # 2. Установка с предварительной сборкой из исходников и внешней БД PostgreSQL:
  sudo ./docs/install-artifact-registry.sh install --build \
    --db-dsn "postgres://registry:secret@pg.internal:5432/artifact_registry?sslmode=require" \
    --base-url https://registry.example.com

  # 3. Полная очистка системы (включая удаление локальной БД и роли) для чистой переустановки:
  sudo ./docs/install-artifact-registry.sh clean --drop-db

  # 4. Полная переустановка «с нуля» одной командой:
  sudo ./docs/install-artifact-registry.sh reinstall --drop-db --setup-pg --yes

  # 5. Обновление существующей установки на новый бинарник:
  sudo ./docs/install-artifact-registry.sh upgrade --binary ./bin/artifact-registry
EOF
}

# --- Вспомогательные функции --------------------------------------------------
require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    die "Эту команду необходимо запускать от имени root (используйте sudo)."
  fi
}

confirm_action() {
  local prompt="$1"
  if [[ "${ASSUME_YES}" == "true" ]]; then
    return 0
  fi
  if [[ ! -t 0 ]]; then
    die "Требуется подтверждение для опасной операции. Передайте флаг --yes для неинтерактивного режима."
  fi
  printf '%b%s [введите yes для подтверждения]: %b' "${C_YELLOW}" "${prompt}" "${C_RESET}"
  local reply=""
  read -r reply
  if [[ "${reply}" != "yes" ]]; then
    log_warn "Операция отменена пользователем."
    exit 0
  fi
}

generate_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 20
  else
    tr -dc 'A-Za-z0-9' </dev/urandom | head -c 32
  fi
}

validate_pg_ident() {
  local val="$1" label="$2"
  if [[ ! "${val}" =~ ^[a-zA-Z_][a-zA-Z0-9_-]*$ ]]; then
    die "Недопустимое имя ${label}: '${val}' (разрешены латиница, цифры, '_' и '-')."
  fi
}

resolve_binary() {
  if [[ "${BUILD_FROM_SRC}" == "true" ]]; then
    log_info "Сборка Frontend SPA и статического Go-бинарника из ${PROJECT_ROOT}..."
    [[ -f "${PROJECT_ROOT}/Makefile" ]] || die "Makefile не найден в ${PROJECT_ROOT}."
    if [[ -n "${SUDO_USER:-}" ]]; then
      su - "${SUDO_USER}" -c "cd '${PROJECT_ROOT}' && make web-install && make build"
    else
      (cd "${PROJECT_ROOT}" && make web-install && make build)
    fi
    BINARY_PATH="${PROJECT_ROOT}/bin/artifact-registry"
  fi

  if [[ -n "${BINARY_PATH}" ]]; then
    [[ -f "${BINARY_PATH}" ]] || die "Указанный бинарник не найден: ${BINARY_PATH}"
    return 0
  fi

  local candidates=(
    "${PROJECT_ROOT}/bin/artifact-registry"
    "${SCRIPT_DIR}/artifact-registry"
    "./bin/artifact-registry"
    "./artifact-registry"
  )
  for c in "${candidates[@]}"; do
    if [[ -f "${c}" ]]; then
      BINARY_PATH="$(cd -- "$(dirname -- "${c}")" && pwd)/$(basename -- "${c}")"
      return 0
    fi
  done

  die "Бинарник artifact-registry не найден. Укажите --binary <путь> или используйте --build."
}

setup_local_postgres() {
  validate_pg_ident "${DB_USER}" "пользователя БД"
  validate_pg_ident "${DB_NAME}" "базы данных"

  if ! command -v psql >/dev/null 2>&1; then
    log_info "PostgreSQL не обнаружен. Пытаемся установить пакет postgresql..."
    if command -v apt-get >/dev/null 2>&1; then
      apt-get update -y
      DEBIAN_FRONTEND=noninteractive apt-get install -y postgresql postgresql-client
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y postgresql-server postgresql
      if [[ ! -d /var/lib/pgsql/data/base ]]; then
        postgresql-setup --initdb
      fi
    else
      die "Не удалось автоматически установить PostgreSQL. Установите PostgreSQL 16+ вручную."
    fi
  fi

  if command -v systemctl >/dev/null 2>&1; then
    systemctl enable --now postgresql >/dev/null 2>&1 || true
  fi

  # Проверяем, что локальный PostgreSQL отвечает и имеет версию >= 16
  local pg_ver_num
  pg_ver_num="$(su - postgres -c "psql -tAc 'SHOW server_version_num;'" 2>/dev/null | tr -d '[:space:]')" || \
    die "Не удалось подключиться к локальному PostgreSQL от имени пользователя postgres."
  if [[ -n "${pg_ver_num}" && "${pg_ver_num}" -lt 160000 ]]; then
    die "Требуется PostgreSQL 16+, обнаружена версия server_version_num=${pg_ver_num}."
  fi
  log_ok "Локальный PostgreSQL доступен (server_version_num=${pg_ver_num})."

  if [[ -z "${DB_PASS}" ]]; then
    DB_PASS="$(generate_secret)"
    log_info "Сгенерирован случайный пароль для роли PostgreSQL '${DB_USER}'."
  fi

  # Экранируем одиночные кавычки в пароле для SQL
  local sql_pass="${DB_PASS//\'/\'\'}"

  log_info "Настройка роли '${DB_USER}' и базы данных '${DB_NAME}'..."
  su - postgres -c "psql -v ON_ERROR_STOP=1" <<SQL
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_USER}') THEN
    EXECUTE format('CREATE ROLE %I WITH LOGIN PASSWORD %L', '${DB_USER}', '${sql_pass}');
  ELSE
    EXECUTE format('ALTER ROLE %I WITH LOGIN PASSWORD %L', '${DB_USER}', '${sql_pass}');
  END IF;
END
\$\$;
SQL

  local db_exists
  db_exists="$(su - postgres -c "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='${DB_NAME}';\"" | tr -d '[:space:]')"
  if [[ "${db_exists}" != "1" ]]; then
    su - postgres -c "psql -v ON_ERROR_STOP=1 -c \"CREATE DATABASE \\\"${DB_NAME}\\\" WITH OWNER = \\\"${DB_USER}\\\" ENCODING = 'UTF8' TEMPLATE = template0;\""
    log_ok "База данных '${DB_NAME}' создана."
  else
    su - postgres -c "psql -v ON_ERROR_STOP=1 -c \"ALTER DATABASE \\\"${DB_NAME}\\\" OWNER TO \\\"${DB_USER}\\\";\""
    log_info "База данных '${DB_NAME}' уже существует — владелец подтверждён."
  fi

  su - postgres -c "psql -v ON_ERROR_STOP=1 -c \"GRANT ALL PRIVILEGES ON DATABASE \\\"${DB_NAME}\\\" TO \\\"${DB_USER}\\\";\"" >/dev/null
}

build_dsn() {
  if [[ -n "${DB_DSN}" ]]; then
    return 0
  fi
  if [[ -z "${DB_PASS}" ]]; then
    die "Не указан пароль БД (--db-pass) или готовый --db-dsn (либо используйте --setup-pg)."
  fi
  DB_DSN="postgres://${DB_USER}:${DB_PASS}@${DB_HOST}:${DB_PORT}/${DB_NAME}?sslmode=${DB_SSLMODE}"
}

write_config_file() {
  if [[ -f "${CONFIG_FILE}" && "${FORCE_CONFIG}" != "true" ]]; then
    log_warn "Файл конфигурации ${CONFIG_FILE} уже существует — оставляем без изменений (используйте --force-config для перезаписи)."
    return 0
  fi

  if [[ -f "${CONFIG_FILE}" ]]; then
    local bak="${CONFIG_FILE}.bak.$(date +%Y%m%d-%H%M%S)"
    cp -a "${CONFIG_FILE}" "${bak}"
    log_info "Существующая конфигурация сохранена в ${bak}."
  fi

  if [[ -z "${BASE_URL}" ]]; then
    local host_guess
    host_guess="$(hostname -f 2>/dev/null || hostname || echo "localhost")"
    BASE_URL="http://${host_guess}:${LISTEN_PORT}"
  fi

  local cookie_sec_bool="false"
  if [[ "${COOKIE_SECURE}" == "auto" ]]; then
    if [[ "${BASE_URL}" == https://* ]]; then
      cookie_sec_bool="true"
    else
      cookie_sec_bool="false"
    fi
  else
    cookie_sec_bool="${COOKIE_SECURE}"
  fi

  log_info "Запись конфигурации в ${CONFIG_FILE}..."
  cat > "${CONFIG_FILE}" <<YAML
# Конфигурация Artifact Registry v1.1.0 (сгенерирована install-artifact-registry.sh)
# Любой параметр можно переопределить через переменные окружения AR_* (например AR_DATABASE__DSN)
server:
  host: "${LISTEN_HOST}"
  port: ${LISTEN_PORT}
  base_url: "${BASE_URL}"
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
      - "${BASE_URL}"
      - "http://localhost:${LISTEN_PORT}"
    allowed_methods: ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"]
    allowed_headers: ["Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-NuGet-ApiKey"]
    allow_credentials: true

database:
  dsn: "${DB_DSN}"
  max_conns: 25
  min_conns: 2
  max_conn_lifetime: "30m"
  max_conn_idle_time: "5m"

storage:
  data_dir: "${DATA_DIR}"
  default_blobstore_name: "default"
  default_blobstore_path: "${BLOB_DIR}"
  fsync_writes: ${FSYNC_WRITES}

security:
  # Если пусто — 32-байтный AES-256 ключ генерируется в ${DATA_DIR}/master.key (0600)
  master_key: ""
  jwt_secret: ""
  session_ttl: "30m"
  cookie_name: "AR_SESSION"
  cookie_secure: ${cookie_sec_bool}
  csrf_enabled: true
  allow_anonymous_by_default: false
  password_min_length: 8

outbound:
  timeout: "60s"
  dial_timeout: "15s"
  user_agent: "Artifact-Registry/1.1.0"
  # Anti-SSRF: 169.254.169.254 заблокирован всегда; внутренние CIDR указываются явно
  allow_private_cidrs: []
  allow_loopback: false

logging:
  level: "${LOG_LEVEL}"
  format: "${LOG_FORMAT}"
  file: "${LOG_FILE}"
YAML

  chown root:"${SERVICE_GROUP}" "${CONFIG_FILE}"
  chmod 0640 "${CONFIG_FILE}"
  log_ok "Конфигурация создана: ${CONFIG_FILE} (права 0640)."
}

write_systemd_unit() {
  local repo_unit="${PROJECT_ROOT}/deploy/systemd/artifact-registry.service"
  if [[ -f "${repo_unit}" ]]; then
    cp "${repo_unit}" "${SYSTEMD_UNIT}"
  else
    cat > "${SYSTEMD_UNIT}" <<UNIT
[Unit]
Description=Artifact Registry — Universal Package & Artifact Manager
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_GROUP}
WorkingDirectory=${DATA_DIR}
ExecStart=${INSTALL_BIN} serve -c ${CONFIG_FILE}
Restart=on-failure
RestartSec=5s
TimeoutStopSec=60s
LimitNOFILE=65536
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=${DATA_DIR} ${LOG_DIR}

[Install]
WantedBy=multi-user.target
UNIT
  fi
  chmod 0644 "${SYSTEMD_UNIT}"
  systemctl daemon-reload
  log_ok "Установлен systemd unit: ${SYSTEMD_UNIT}"
}

wait_for_ready() {
  local probe_host="${LISTEN_HOST}"
  if [[ "${probe_host}" == "0.0.0.0" || "${probe_host}" == "::" || -z "${probe_host}" ]]; then
    probe_host="127.0.0.1"
  fi
  local ready_url="http://${probe_host}:${LISTEN_PORT}/readyz"

  log_info "Ожидание готовности сервиса (${ready_url})..."
  local i
  for i in $(seq 1 30); do
    if curl -fsS --max-time 2 "${ready_url}" >/dev/null 2>&1; then
      log_ok "Сервис успешно запущен и прошёл /readyz!"
      return 0
    fi
    sleep 1
  done

  log_error "Сервис не ответил на ${ready_url} за 30 секунд. Последние строки журнала:"
  journalctl -u "${SERVICE_NAME}" -n 40 --no-pager >&2 || true
  return 1
}

# --- Команда INSTALL ----------------------------------------------------------
cmd_install() {
  require_root
  resolve_binary

  log_info "Начало установки Artifact Registry (бинарник: ${BINARY_PATH})..."

  # 1. Настройка PostgreSQL (если запрошено --setup-pg)
  if [[ "${SETUP_PG}" == "true" ]]; then
    setup_local_postgres
  fi

  # Если конфиг ещё не существует (или запрошен --force-config), нужен DSN
  if [[ ! -f "${CONFIG_FILE}" || "${FORCE_CONFIG}" == "true" ]]; then
    build_dsn
  fi

  # 2. Создание системного пользователя и группы
  if ! id -u "${SERVICE_USER}" >/dev/null 2>&1; then
    useradd --system --home-dir "${DATA_DIR}" --shell /usr/sbin/nologin --comment "Artifact Registry Service" "${SERVICE_USER}"
    log_ok "Создан системный пользователь '${SERVICE_USER}'."
  else
    log_info "Пользователь '${SERVICE_USER}' уже существует."
  fi

  # 3. Создание каталогов
  mkdir -p "${CONFIG_DIR}" "${BLOB_DIR}" "${LOG_DIR}"
  chown -R "${SERVICE_USER}:${SERVICE_GROUP}" "${DATA_DIR}" "${LOG_DIR}"
  chmod 0750 "${DATA_DIR}" "${LOG_DIR}"
  chmod 0755 "${CONFIG_DIR}"

  # 4. Установка бинарника
  install -m 0755 "${BINARY_PATH}" "${INSTALL_BIN}"
  local ver
  ver="$("${INSTALL_BIN}" version 2>/dev/null || echo "unknown")"
  log_ok "Установлен бинарник ${INSTALL_BIN} (${ver})."

  # 5. Запись конфигурации
  write_config_file

  # 6. Применение миграций PostgreSQL
  log_info "Применение миграций PostgreSQL..."
  su -s /bin/sh "${SERVICE_USER}" -c "${INSTALL_BIN} migrate -c ${CONFIG_FILE}"
  log_ok "Миграции PostgreSQL применены."

  # 7. Установка и запуск systemd-сервиса
  write_systemd_unit
  systemctl enable --now "${SERVICE_NAME}"
  wait_for_ready

  # 8. Итоговый вывод и одноразовый пароль admin
  printf '\n========================================================================\n'
  log_ok "Установка Artifact Registry завершена успешно!"
  printf '  Версия:        %s\n' "${ver}"
  printf '  Конфигурация:  %s\n' "${CONFIG_FILE}"
  printf '  Данные/Blobs:  %s\n' "${DATA_DIR}"
  printf '  Логи:          %s\n' "${LOG_FILE}"
  printf '  Web UI / API:  %s\n' "${BASE_URL:-http://127.0.0.1:${LISTEN_PORT}}"
  printf '  OpenAPI Docs:  %s/api/docs\n' "${BASE_URL:-http://127.0.0.1:${LISTEN_PORT}}"
  if [[ -f "${DATA_DIR}/admin.password" ]]; then
    local admin_pass
    admin_pass="$(cat "${DATA_DIR}/admin.password")"
    printf '  Логин admin:   admin\n'
    printf '  Пароль admin:  %s  (из %s/admin.password)\n' "${admin_pass}" "${DATA_DIR}"
    log_warn "Смените пароль admin при первом входе и сохраните резервную копию ${DATA_DIR}/master.key!"
  else
    printf '  Учётная запись admin уже инициализирована ранее.\n'
  fi
  printf '========================================================================\n'
}

# --- Команда UPGRADE ----------------------------------------------------------
cmd_upgrade() {
  require_root
  resolve_binary

  [[ -f "${CONFIG_FILE}" ]] || die "Конфигурация ${CONFIG_FILE} не найдена. Выполните 'install' вместо 'upgrade'."

  log_info "Остановка сервиса ${SERVICE_NAME}..."
  systemctl stop "${SERVICE_NAME}" || true

  if [[ -f "${INSTALL_BIN}" ]]; then
    local bak="${INSTALL_BIN}.bak.$(date +%Y%m%d-%H%M%S)"
    cp -a "${INSTALL_BIN}" "${bak}"
    log_info "Предыдущий бинарник сохранён в ${bak}."
  fi

  install -m 0755 "${BINARY_PATH}" "${INSTALL_BIN}"
  local ver
  ver="$("${INSTALL_BIN}" version 2>/dev/null || echo "unknown")"
  log_ok "Обновлён бинарник: ${ver}."

  log_info "Применение миграций PostgreSQL..."
  su -s /bin/sh "${SERVICE_USER}" -c "${INSTALL_BIN} migrate -c ${CONFIG_FILE}"

  write_systemd_unit
  systemctl start "${SERVICE_NAME}"
  wait_for_ready
  log_ok "Обновление до ${ver} завершено успешно!"
}

# --- Команда CLEAN (полная очистка для чистой установки) ----------------------
cmd_clean() {
  require_root

  printf '\n%bВНИМАНИЕ! Будут БЕЗВОЗВРАТНО удалены следующие компоненты Artifact Registry:%b\n' "${C_RED}" "${C_RESET}"
  printf '  - systemd-сервис:     %s\n' "${SYSTEMD_UNIT}"
  printf '  - бинарник:           %s (и резервные копии %s.bak.*)\n' "${INSTALL_BIN}" "${INSTALL_BIN}"
  printf '  - конфигурация:       %s\n' "${CONFIG_DIR}"
  printf '  - данные, blobs, key: %s\n' "${DATA_DIR}"
  printf '  - логи:               %s\n' "${LOG_DIR}"
  printf '  - пользователь/группа:%s\n' "${SERVICE_USER}"
  if [[ "${DROP_DB}" == "true" ]]; then
    printf '  - PostgreSQL БД/роль: БД "%s" и роль "%s" (локальный PostgreSQL)\n' "${DB_NAME}" "${DB_USER}"
  else
    printf '  - PostgreSQL БД/роль: НЕ будут удалены (передайте --drop-db для полной очистки БД)\n'
  fi
  printf '\n'

  confirm_action "Подтвердите ПОЛНУЮ очистку установки Artifact Registry"

  # 1. Остановка и удаление systemd-сервиса
  if systemctl list-unit-files "${SERVICE_NAME}.service" >/dev/null 2>&1; then
    log_info "Остановка и отключение systemd-сервиса ${SERVICE_NAME}..."
    systemctl stop "${SERVICE_NAME}" 2>/dev/null || true
    systemctl disable "${SERVICE_NAME}" 2>/dev/null || true
  fi
  if [[ -f "${SYSTEMD_UNIT}" ]]; then
    rm -f "${SYSTEMD_UNIT}"
    systemctl daemon-reload
    systemctl reset-failed "${SERVICE_NAME}" 2>/dev/null || true
    log_ok "Удалён systemd unit ${SYSTEMD_UNIT}."
  fi

  # 2. Удаление бинарника и его бэкапов
  rm -f "${INSTALL_BIN}" "${INSTALL_BIN}".bak.*
  log_ok "Удалён бинарник ${INSTALL_BIN}."

  # 3. Удаление конфигов, данных (blobs, master.key, admin.password) и логов
  rm -rf "${CONFIG_DIR}" "${DATA_DIR}" "${LOG_DIR}"
  log_ok "Удалены каталоги ${CONFIG_DIR}, ${DATA_DIR}, ${LOG_DIR}."

  # 4. Удаление системного пользователя и группы
  if id -u "${SERVICE_USER}" >/dev/null 2>&1; then
    userdel "${SERVICE_USER}" 2>/dev/null || true
    log_ok "Удалён пользователь '${SERVICE_USER}'."
  fi
  if getent group "${SERVICE_GROUP}" >/dev/null 2>&1; then
    groupdel "${SERVICE_GROUP}" 2>/dev/null || true
    log_ok "Удалена группа '${SERVICE_GROUP}'."
  fi

  # 5. Опциональное удаление БД и роли в локальном PostgreSQL
  if [[ "${DROP_DB}" == "true" ]]; then
    validate_pg_ident "${DB_USER}" "пользователя БД"
    validate_pg_ident "${DB_NAME}" "базы данных"
    if command -v psql >/dev/null 2>&1 && id -u postgres >/dev/null 2>&1; then
      log_info "Завершение активных подключений и удаление БД '${DB_NAME}' и роли '${DB_USER}'..."
      su - postgres -c "psql -v ON_ERROR_STOP=1" <<SQL
SELECT pg_terminate_backend(pid)
FROM pg_stat_activity
WHERE datname = '${DB_NAME}' AND pid <> pg_backend_pid();
DROP DATABASE IF EXISTS "${DB_NAME}";
DROP ROLE IF EXISTS "${DB_USER}";
SQL
      log_ok "База данных '${DB_NAME}' и роль '${DB_USER}' удалены из PostgreSQL."
    else
      log_warn "Локальный PostgreSQL (psql/postgres) не найден — очистка БД пропущена."
    fi
  fi

  log_ok "Полная очистка Artifact Registry завершена. Система готова к чистой установке."
}

# --- Команда STATUS -----------------------------------------------------------
cmd_status() {
  printf '=== Состояние Artifact Registry ===\n'
  if [[ -x "${INSTALL_BIN}" ]]; then
    printf 'Бинарник:     %s (%s)\n' "${INSTALL_BIN}" "$("${INSTALL_BIN}" version 2>/dev/null || echo 'n/a')"
  else
    printf 'Бинарник:     НЕ установлен (%s)\n' "${INSTALL_BIN}"
  fi

  printf 'Конфигурация: %s\n' "$([[ -f "${CONFIG_FILE}" ]] && echo "${CONFIG_FILE}" || echo "отсутствует")"
  printf 'Каталог БД/ф: %s\n' "$([[ -d "${DATA_DIR}" ]] && du -sh "${DATA_DIR}" 2>/dev/null | awk '{print $1 " (" $2 ")"}' || echo "отсутствует")"

  if command -v systemctl >/dev/null 2>&1; then
    local st
    st="$(systemctl is-active "${SERVICE_NAME}" 2>/dev/null || true)"
    printf 'systemd:      %s\n' "${st:-unknown}"
  fi

  local health ready
  health="$(curl -fsS --max-time 2 "http://127.0.0.1:${LISTEN_PORT}/healthz" 2>/dev/null || echo "недоступен")"
  ready="$(curl -fsS --max-time 2 "http://127.0.0.1:${LISTEN_PORT}/readyz" 2>/dev/null || echo "недоступен")"
  printf '/healthz:     %s\n' "${health}"
  printf '/readyz:      %s\n' "${ready}"
}

# --- Разбор аргументов --------------------------------------------------------
main() {
  if [[ $# -eq 0 ]]; then
    usage
    exit 1
  fi

  local cmd=""
  case "$1" in
    -h|--help|help)
      usage
      exit 0
      ;;
    install|upgrade|clean|uninstall|purge|reinstall|status)
      cmd="$1"
      shift
      ;;
    *)
      die "Неизвестная команда: '$1'. Используйте --help."
      ;;
  esac

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --binary)        BINARY_PATH="$2"; shift 2 ;;
      --build)         BUILD_FROM_SRC=true; shift ;;
      --setup-pg)      SETUP_PG=true; shift ;;
      --db-dsn)        DB_DSN="$2"; shift 2 ;;
      --db-host)       DB_HOST="$2"; shift 2 ;;
      --db-port)       DB_PORT="$2"; shift 2 ;;
      --db-name)       DB_NAME="$2"; shift 2 ;;
      --db-user)       DB_USER="$2"; shift 2 ;;
      --db-pass)       DB_PASS="$2"; shift 2 ;;
      --db-sslmode)    DB_SSLMODE="$2"; shift 2 ;;
      --host)          LISTEN_HOST="$2"; shift 2 ;;
      --port)          LISTEN_PORT="$2"; shift 2 ;;
      --base-url)      BASE_URL="$2"; shift 2 ;;
      --cookie-secure) COOKIE_SECURE="$2"; shift 2 ;;
      --fsync)         FSYNC_WRITES="$2"; shift 2 ;;
      --log-format)    LOG_FORMAT="$2"; shift 2 ;;
      --log-level)     LOG_LEVEL="$2"; shift 2 ;;
      --force-config)  FORCE_CONFIG=true; shift ;;
      --drop-db)       DROP_DB=true; shift ;;
      -y|--yes)        ASSUME_YES=true; shift ;;
      -h|--help)       usage; exit 0 ;;
      *)               die "Неизвестный параметр: '$1'. Используйте --help." ;;
    esac
  done

  case "${cmd}" in
    install)
      cmd_install
      ;;
    upgrade)
      cmd_upgrade
      ;;
    clean|uninstall|purge)
      cmd_clean
      ;;
    reinstall)
      cmd_clean
      FORCE_CONFIG=true
      cmd_install
      ;;
    status)
      cmd_status
      ;;
  esac
}

main "$@"
