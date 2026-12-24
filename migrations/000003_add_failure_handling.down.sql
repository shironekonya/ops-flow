ALTER TABLE step_runs
    DROP COLUMN IF EXISTS attempts;

ALTER TABLE workflow_runs
    DROP COLUMN IF EXISTS max_execution_time;
