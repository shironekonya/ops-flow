-- tasks 与 releases 表结构，服务启动时按分号拆分逐条执行（全部幂等）。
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
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS params JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS result JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS release_id TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS release_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS release_position INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS tasks_release_idx ON tasks (release_id, release_kind, release_position);
CREATE TABLE IF NOT EXISTS releases (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    status      TEXT NOT NULL,
    steps       JSONB NOT NULL,
    rollback    JSONB NOT NULL DEFAULT '[]'::jsonb,
    error       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    started_at  TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS releases_created_at_idx ON releases (created_at DESC);
