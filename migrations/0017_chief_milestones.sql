BEGIN;

CREATE TABLE chief_milestones (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id text NOT NULL,
    project_binding text NOT NULL,
    request_id text NOT NULL,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 160),
    status text NOT NULL CHECK (status IN ('planned', 'active', 'blocked', 'complete')),
    next_action text NOT NULL CHECK (char_length(next_action) <= 1000),
    revision bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, project_binding, request_id)
);

CREATE INDEX chief_milestones_project ON chief_milestones (project_id, project_binding, updated_at DESC, id DESC);

COMMIT;
