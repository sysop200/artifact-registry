-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS cleanup_policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) UNIQUE NOT NULL,
    notes TEXT NOT NULL DEFAULT '',
    format VARCHAR(50) NOT NULL DEFAULT 'ALL',
    criteria JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS repository_cleanup_policies (
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    policy_id UUID NOT NULL REFERENCES cleanup_policies(id) ON DELETE CASCADE,
    PRIMARY KEY (repository_id, policy_id)
);

CREATE TABLE IF NOT EXISTS scheduled_tasks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) NOT NULL,
    type VARCHAR(100) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    schedule_type VARCHAR(32) NOT NULL CHECK (schedule_type IN ('manual', 'once', 'interval', 'cron')),
    schedule_expr VARCHAR(128) NOT NULL DEFAULT '',
    properties JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_run_at TIMESTAMPTZ,
    last_status VARCHAR(32) NOT NULL DEFAULT '',
    next_run_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS task_executions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE,
    status VARCHAR(32) NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'cancelled')),
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ,
    message TEXT NOT NULL DEFAULT '',
    log_path TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_task_executions_task ON task_executions (task_id, started_at DESC);

CREATE TABLE IF NOT EXISTS webhooks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(200) UNIQUE NOT NULL,
    url TEXT NOT NULL,
    secret_id UUID REFERENCES secrets(id) ON DELETE SET NULL,
    events JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS system_settings (
    key VARCHAR(128) PRIMARY KEY,
    value JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGSERIAL PRIMARY KEY,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    actor_username VARCHAR(128) NOT NULL DEFAULT '',
    actor_ip INET,
    domain VARCHAR(64) NOT NULL,
    action VARCHAR(64) NOT NULL,
    target VARCHAR(512) NOT NULL DEFAULT '',
    outcome VARCHAR(32) NOT NULL DEFAULT 'success',
    details JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_occurred ON audit_logs (occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor ON audit_logs (actor_username);
CREATE INDEX IF NOT EXISTS idx_audit_logs_domain ON audit_logs (domain, action);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS system_settings;
DROP TABLE IF EXISTS webhooks;
DROP TABLE IF EXISTS task_executions;
DROP TABLE IF EXISTS scheduled_tasks;
DROP TABLE IF EXISTS repository_cleanup_policies;
DROP TABLE IF EXISTS cleanup_policies;
-- +goose StatementEnd
