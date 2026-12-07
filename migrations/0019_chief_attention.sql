BEGIN;

CREATE TABLE chief_attention (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id bigint NOT NULL REFERENCES chief_project_jobs(task_id),
    attempt_id bigint NOT NULL REFERENCES attempts(id),
    reason text NOT NULL CHECK (reason IN ('worker_blocked', 'retries_exhausted', 'run_failed', 'review_interrupted', 'review_findings', 'review_patch')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    resolved_at timestamptz,
    UNIQUE (attempt_id, reason)
);

CREATE INDEX chief_attention_open ON chief_attention (id) WHERE resolved_at IS NULL;

COMMIT;
