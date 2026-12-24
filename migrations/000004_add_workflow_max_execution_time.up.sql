-- Workflow-level maximum execution time (nanoseconds), matching model.Duration.
ALTER TABLE workflows
    ADD COLUMN IF NOT EXISTS max_execution_time BIGINT NOT NULL DEFAULT 0;
