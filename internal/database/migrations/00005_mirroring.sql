-- +goose Up
-- +goose StatementBegin
ALTER TABLE repositories DROP CONSTRAINT IF EXISTS repositories_type_check;
ALTER TABLE repositories ADD CONSTRAINT repositories_type_check CHECK (type IN ('hosted', 'proxy', 'mirroring'));

CREATE TABLE IF NOT EXISTS mirror_sync_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    repository_name VARCHAR(200) NOT NULL,
    format VARCHAR(50) NOT NULL,
    mode VARCHAR(32) NOT NULL DEFAULT 'sync',
    trigger VARCHAR(32) NOT NULL DEFAULT 'manual',
    triggered_by VARCHAR(200) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'running',
    phase VARCHAR(64) NOT NULL DEFAULT 'init',
    total_packages INT NOT NULL DEFAULT 0,
    to_download INT NOT NULL DEFAULT 0,
    downloaded INT NOT NULL DEFAULT 0,
    skipped INT NOT NULL DEFAULT 0,
    pruned INT NOT NULL DEFAULT 0,
    failed_count INT NOT NULL DEFAULT 0,
    total_bytes BIGINT NOT NULL DEFAULT 0,
    downloaded_bytes BIGINT NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_mirror_sync_runs_repo ON mirror_sync_runs (repository_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_mirror_sync_runs_status ON mirror_sync_runs (status);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS mirror_sync_runs;
DELETE FROM repositories WHERE type = 'mirroring';
ALTER TABLE repositories DROP CONSTRAINT IF EXISTS repositories_type_check;
ALTER TABLE repositories ADD CONSTRAINT repositories_type_check CHECK (type IN ('hosted', 'proxy'));
-- +goose StatementEnd
