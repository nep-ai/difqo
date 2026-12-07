BEGIN;

ALTER TABLE chief_conversation_turns
    ADD COLUMN project_id text NOT NULL DEFAULT '',
    ADD COLUMN project_binding text NOT NULL DEFAULT '',
    ADD CONSTRAINT chief_conversation_project_scope
        CHECK ((project_id = '') = (project_binding = ''));

CREATE INDEX chief_conversation_project_history
    ON chief_conversation_turns (project_id, project_binding, id DESC);

COMMIT;
