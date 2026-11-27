-- +goose Up
-- +goose StatementBegin
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE IF NOT EXISTS blob_stores (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) UNIQUE NOT NULL,
    type VARCHAR(50) NOT NULL, -- 'file' (v1), 's3' (v2)
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    soft_quota JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS blob_store_metrics (
    blob_store_id UUID PRIMARY KEY REFERENCES blob_stores(id) ON DELETE CASCADE,
    blob_count BIGINT NOT NULL DEFAULT 0,
    total_size_bytes BIGINT NOT NULL DEFAULT 0,
    upload_bytes BIGINT NOT NULL DEFAULT 0,
    download_bytes BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS soft_deleted_blobs (
    id BIGSERIAL PRIMARY KEY,
    blob_store_id UUID NOT NULL REFERENCES blob_stores(id) ON DELETE CASCADE,
    blob_id VARCHAR(255) NOT NULL,
    date_path_ref TIMESTAMPTZ NOT NULL,
    deleted_reason TEXT NOT NULL DEFAULT '',
    deleted_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_soft_deleted_blobs_store_date
    ON soft_deleted_blobs (blob_store_id, deleted_at);
CREATE UNIQUE INDEX IF NOT EXISTS uq_soft_deleted_blobs_store_blob
    ON soft_deleted_blobs (blob_store_id, blob_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS soft_deleted_blobs;
DROP TABLE IF EXISTS blob_store_metrics;
DROP TABLE IF EXISTS blob_stores;
-- +goose StatementEnd
