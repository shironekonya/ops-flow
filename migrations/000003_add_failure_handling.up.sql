-- Failure handling: workflow-level execution deadline and step attempt count.
-- Durations are stored as nanoseconds (BIGINT), matching model.Duration.
ALTER TABLE workflow_runs
    ADD COLUMN IF NOT EXISTS max_execution_time BIGINT NOT NULL DEFAULT 0;

ALTER TABLE step_runs
    ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0;
