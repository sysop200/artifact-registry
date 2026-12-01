-- Скрипт первичной инициализации удалённой БД PostgreSQL 16+ для Artifact Registry v1.1.0
-- Выполнять на СЕРВЕРЕ БД от имени суперпользователя postgres:
--   sudo -u postgres psql -v ON_ERROR_STOP=1 -f init-db.sql
--
-- ПЕРЕД ЗАПУСКОМ ЗАМЕНИТЕ ПАРОЛЬ 'CHANGE_ME_STRONG_PASSWORD' НА НАДЁЖНЫЙ!
-- Убедитесь, что на сервере БД установлен пакет postgresql16-contrib (или postgresql-contrib).

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'registry') THEN
        CREATE ROLE registry WITH LOGIN PASSWORD 'CHANGE_ME_STRONG_PASSWORD';
    END IF;
END
$$;

SELECT 'CREATE DATABASE artifact_registry WITH OWNER = registry ENCODING = ''UTF8'' TEMPLATE = template0'
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'artifact_registry')\gexec

\connect artifact_registry

-- Расширения, необходимые для миграции 00001_core_storage.sql и полнотекстового поиска:
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

GRANT ALL PRIVILEGES ON DATABASE artifact_registry TO registry;
GRANT ALL ON SCHEMA public TO registry;
ALTER DATABASE artifact_registry OWNER TO registry;

-- Проверка установленных расширений:
SELECT extname, extversion FROM pg_extension WHERE extname IN ('pgcrypto', 'pg_trgm');
