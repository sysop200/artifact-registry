-- Таблица репозиториев (Hosted, Proxy, Group)
CREATE TABLE IF NOT EXISTS repositories (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    key VARCHAR(64) UNIQUE NOT NULL,
    format VARCHAR(32) NOT NULL,
    type VARCHAR(16) NOT NULL,
    is_immutable BOOLEAN NOT NULL DEFAULT FALSE,
    upstream_url TEXT NOT NULL DEFAULT '',
    group_member_keys TEXT[] DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Таблица физических блобов (CAS - дедупликация по SHA-256)
CREATE TABLE IF NOT EXISTS artifacts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    sha256_hash VARCHAR(64) UNIQUE NOT NULL,
    md5_hash VARCHAR(32) NOT NULL,
    size_bytes BIGINT NOT NULL,
    storage_path TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Таблица логических путей к артефактам внутри конкретного репозитория
CREATE TABLE IF NOT EXISTS repository_artifacts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    artifact_id UUID NOT NULL REFERENCES artifacts(id) ON DELETE RESTRICT,
    path TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_repo_artifact_path UNIQUE (repository_id, path)
);

CREATE INDEX IF NOT EXISTS idx_repo_artifacts_repo_id ON repository_artifacts(repository_id);
CREATE INDEX IF NOT EXISTS idx_repo_artifacts_path ON repository_artifacts(path);