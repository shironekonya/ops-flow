CREATE TABLE IF NOT EXISTS release_events (
    dedup_key TEXT PRIMARY KEY,
    job_name TEXT NOT NULL,
    build_number INTEGER NOT NULL,
    application TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    build_url TEXT NOT NULL DEFAULT '',
    workflow_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_release_events_workflow_id ON release_events(workflow_id);
CREATE INDEX IF NOT EXISTS idx_release_events_run_id ON release_events(run_id);
