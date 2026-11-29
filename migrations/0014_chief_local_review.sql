BEGIN;

CREATE TABLE chief_local_reviews (
    attempt_id bigint PRIMARY KEY REFERENCES attempts(id),
    candidate text NOT NULL CHECK (candidate ~ '^([0-9a-f]{40}|[0-9a-f]{64})$'),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'clear', 'findings', 'attention')),
    claims integer NOT NULL DEFAULT 0 CHECK (claims BETWEEN 0 AND 3),
    lease_until timestamptz,
    summary text NOT NULL DEFAULT ''
);

INSERT INTO chief_local_reviews (attempt_id, candidate)
SELECT a.id, a.snapshot->>'candidate'
FROM attempts a JOIN chief_project_jobs j ON j.task_id = a.task_id
WHERE a.completed_at IS NOT NULL AND a.exit_code = 0 AND NOT a.blocked
    AND a.snapshot->>'candidate' ~ '^([0-9a-f]{40}|[0-9a-f]{64})$';

COMMIT;
