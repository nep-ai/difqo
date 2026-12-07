package store

import (
	"context"
	"time"
)

type MilestoneDraft struct {
	Title      string `json:"title"`
	Status     string `json:"status"`
	NextAction string `json:"next_action"`
}

type ChiefMilestone struct {
	ID int64 `json:"id"`
	MilestoneDraft
	Revision  int64     `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

const milestoneColumns = "id, title, status, next_action, revision, updated_at"

func scanMilestone(row interface{ Scan(...any) error }) (ChiefMilestone, error) {
	var m ChiefMilestone
	err := row.Scan(&m.ID, &m.Title, &m.Status, &m.NextAction, &m.Revision, &m.UpdatedAt)
	return m, err
}

func (s Tasks) ChiefMilestones(ctx context.Context, project SpecialistProject) ([]ChiefMilestone, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+milestoneColumns+`
		FROM chief_milestones WHERE project_id = $1 AND project_binding = $2
		ORDER BY updated_at DESC, id DESC`, project.ID, project.Binding)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	milestones := []ChiefMilestone{}
	for rows.Next() {
		m, err := scanMilestone(rows)
		if err != nil {
			return nil, err
		}
		milestones = append(milestones, m)
	}
	return milestones, rows.Err()
}

func (s Tasks) CreateChiefMilestone(ctx context.Context, project SpecialistProject, requestID string, draft MilestoneDraft) (ChiefMilestone, error) {
	return scanMilestone(s.DB.QueryRowContext(ctx, `
		INSERT INTO chief_milestones (project_id, project_binding, request_id, title, status, next_action)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (project_id, project_binding, request_id) DO UPDATE SET request_id = EXCLUDED.request_id
		RETURNING `+milestoneColumns,
		project.ID, project.Binding, requestID, draft.Title, draft.Status, draft.NextAction))
}

func (s Tasks) UpdateChiefMilestone(ctx context.Context, project SpecialistProject, id, revision int64, draft MilestoneDraft) (ChiefMilestone, error) {
	return scanMilestone(s.DB.QueryRowContext(ctx, `
		UPDATE chief_milestones
		SET title = $5, status = $6, next_action = $7,
			revision = revision + CASE WHEN (title, status, next_action) IS DISTINCT FROM ($5, $6, $7) THEN 1 ELSE 0 END,
			updated_at = CASE WHEN (title, status, next_action) IS DISTINCT FROM ($5, $6, $7) THEN clock_timestamp() ELSE updated_at END
		WHERE project_id = $1 AND project_binding = $2 AND id = $3 AND revision = $4
		RETURNING `+milestoneColumns, project.ID, project.Binding, id, revision, draft.Title, draft.Status, draft.NextAction))
}
