BEGIN;

ALTER TABLE chief_project_jobs ADD COLUMN milestone_id bigint REFERENCES chief_milestones(id);

COMMIT;
