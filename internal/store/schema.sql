-- tasks 表结构，服务启动时按分号拆分逐条执行（幂等）。
CREATE TABLE IF NOT EXISTS tasks (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    type        TEXT NOT NULL,
    command     TEXT NOT NULL,
    args        JSONB NOT NULL DEFAULT '[]'::jsonb,
    status      TEXT NOT NULL,
    exit_code   INTEGER NOT NULL DEFAULT 0,
    log         TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    started_at  TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS tasks_status_created_at_idx ON tasks (status, created_at DESC);
CREATE INDEX IF NOT EXISTS tasks_created_at_idx ON tasks (created_at DESC);
