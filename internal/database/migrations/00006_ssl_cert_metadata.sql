-- +goose Up
-- +goose StatementBegin
ALTER TABLE ssl_certificates
    ADD COLUMN IF NOT EXISTS source_type VARCHAR(32) NOT NULL DEFAULT 'manual_pem',
    ADD COLUMN IF NOT EXISTS source_target TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by VARCHAR(200) NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE ssl_certificates
    DROP COLUMN IF EXISTS created_by,
    DROP COLUMN IF EXISTS note,
    DROP COLUMN IF EXISTS source_target,
    DROP COLUMN IF EXISTS source_type;
-- +goose StatementEnd
