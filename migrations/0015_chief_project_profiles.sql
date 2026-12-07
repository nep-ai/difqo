BEGIN;

CREATE TABLE chief_project_profiles (
    project_id text NOT NULL,
    project_binding text NOT NULL,
    responsibilities text NOT NULL CHECK (char_length(responsibilities) <= 1000),
    delegation text NOT NULL CHECK (char_length(delegation) <= 1000),
    escalation text NOT NULL CHECK (char_length(escalation) <= 1000),
    PRIMARY KEY (project_id, project_binding)
);

COMMIT;
