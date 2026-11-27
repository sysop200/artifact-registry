-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS routing_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) UNIQUE NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    mode VARCHAR(16) NOT NULL CHECK (mode IN ('ALLOW', 'BLOCK')),
    matchers JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS repositories (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) UNIQUE NOT NULL,
    format VARCHAR(50) NOT NULL,
    type VARCHAR(32) NOT NULL CHECK (type IN ('hosted', 'proxy')),
    online BOOLEAN NOT NULL DEFAULT TRUE,
    blob_store_id UUID NOT NULL REFERENCES blob_stores(id) ON DELETE RESTRICT,
    routing_rule_id UUID REFERENCES routing_rules(id) ON DELETE SET NULL,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    cache_token VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_repositories_format_type ON repositories (format, type);

CREATE TABLE IF NOT EXISTS components (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    format VARCHAR(50) NOT NULL,
    namespace VARCHAR(512) NOT NULL DEFAULT '',
    name VARCHAR(512) NOT NULL,
    version VARCHAR(256) NOT NULL DEFAULT '',
    normalized_version VARCHAR(512) NOT NULL DEFAULT '',
    base_version VARCHAR(256) NOT NULL DEFAULT '',
    kind VARCHAR(100) NOT NULL DEFAULT '',
    prerelease BOOLEAN NOT NULL DEFAULT FALSE,
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    entity_version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_component_coord UNIQUE (repository_id, namespace, name, version)
);

CREATE INDEX IF NOT EXISTS idx_components_repo_name ON components (repository_id, name);
CREATE INDEX IF NOT EXISTS idx_components_format_kind ON components (format, kind);

CREATE TABLE IF NOT EXISTS asset_blobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    blob_store_id UUID NOT NULL REFERENCES blob_stores(id) ON DELETE RESTRICT,
    blob_ref VARCHAR(512) UNIQUE NOT NULL,
    blob_size BIGINT NOT NULL,
    content_type VARCHAR(255) NOT NULL DEFAULT 'application/octet-stream',
    checksums JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by VARCHAR(200) NOT NULL DEFAULT '',
    created_by_ip INET,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    component_id UUID REFERENCES components(id) ON DELETE SET NULL,
    asset_blob_id UUID REFERENCES asset_blobs(id) ON DELETE SET NULL,
    path VARCHAR(2048) NOT NULL,
    kind VARCHAR(100) NOT NULL DEFAULT '',
    blob_size BIGINT NOT NULL DEFAULT 0,
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_downloaded TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_assets_repo_path UNIQUE (repository_id, path)
);

CREATE INDEX IF NOT EXISTS idx_assets_component ON assets (component_id);
CREATE INDEX IF NOT EXISTS idx_assets_blob ON assets (asset_blob_id);

CREATE TABLE IF NOT EXISTS browse_nodes (
    id BIGSERIAL PRIMARY KEY,
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    parent_id BIGINT NOT NULL DEFAULT 0,
    display_name VARCHAR(512) NOT NULL,
    request_path VARCHAR(2048) NOT NULL,
    component_id UUID REFERENCES components(id) ON DELETE SET NULL,
    asset_id UUID REFERENCES assets(id) ON DELETE SET NULL,
    package_url VARCHAR(1024) NOT NULL DEFAULT '',
    CONSTRAINT uq_browse_nodes_parent_name UNIQUE (repository_id, parent_id, display_name),
    CONSTRAINT uq_browse_nodes_path UNIQUE (repository_id, request_path)
);

CREATE INDEX IF NOT EXISTS idx_browse_nodes_parent ON browse_nodes (repository_id, parent_id);

CREATE TABLE IF NOT EXISTS search_index (
    component_id UUID PRIMARY KEY REFERENCES components(id) ON DELETE CASCADE,
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    repository_name VARCHAR(200) NOT NULL,
    format VARCHAR(50) NOT NULL,
    namespace VARCHAR(512) NOT NULL DEFAULT '',
    name VARCHAR(512) NOT NULL,
    version VARCHAR(256) NOT NULL DEFAULT '',
    normalized_version VARCHAR(512) NOT NULL DEFAULT '',
    prerelease BOOLEAN NOT NULL DEFAULT FALSE,
    checksums_text TEXT NOT NULL DEFAULT '',
    paths_text TEXT NOT NULL DEFAULT '',
    format_attrs JSONB NOT NULL DEFAULT '{}'::jsonb,
    search_vector TSVECTOR,
    entity_version BIGINT NOT NULL DEFAULT 1,
    last_modified TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_search_vector_gin ON search_index USING GIN (search_vector);
CREATE INDEX IF NOT EXISTS idx_search_name_trgm ON search_index USING GIN (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_search_namespace_trgm ON search_index USING GIN (namespace gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_search_paths_trgm ON search_index USING GIN (paths_text gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_search_repo_format ON search_index (repository_id, format);

CREATE TABLE IF NOT EXISTS format_kv (
    id BIGSERIAL PRIMARY KEY,
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    category VARCHAR(100) NOT NULL,
    key VARCHAR(512) NOT NULL,
    value TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_format_kv_key UNIQUE (repository_id, category, key)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS format_kv;
DROP TABLE IF EXISTS search_index;
DROP TABLE IF EXISTS browse_nodes;
DROP TABLE IF EXISTS assets;
DROP TABLE IF EXISTS asset_blobs;
DROP TABLE IF EXISTS components;
DROP TABLE IF EXISTS repositories;
DROP TABLE IF EXISTS routing_rules;
-- +goose StatementEnd
