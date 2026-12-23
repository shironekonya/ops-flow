ALTER TABLE workflow_runs
    DROP COLUMN IF EXISTS input,
    DROP COLUMN IF EXISTS steps;
