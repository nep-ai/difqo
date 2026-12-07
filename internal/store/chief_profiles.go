package store

import (
	"context"
	"database/sql"
	"errors"
)

type ChiefProfile struct {
	Responsibilities string `json:"responsibilities"`
	Delegation       string `json:"delegation"`
	Escalation       string `json:"escalation"`
}

func (s Tasks) ChiefProfile(ctx context.Context, project SpecialistProject) (ChiefProfile, error) {
	var profile ChiefProfile
	err := s.DB.QueryRowContext(ctx, `
		SELECT responsibilities, delegation, escalation FROM chief_project_profiles
		WHERE project_id = $1 AND project_binding = $2`, project.ID, project.Binding).
		Scan(&profile.Responsibilities, &profile.Delegation, &profile.Escalation)
	if errors.Is(err, sql.ErrNoRows) {
		return ChiefProfile{}, nil
	}
	return profile, err
}

func (s Tasks) SaveChiefProfile(ctx context.Context, project SpecialistProject, profile ChiefProfile) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO chief_project_profiles (project_id, project_binding, responsibilities, delegation, escalation)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (project_id, project_binding) DO UPDATE SET
			responsibilities = EXCLUDED.responsibilities,
			delegation = EXCLUDED.delegation,
			escalation = EXCLUDED.escalation`,
		project.ID, project.Binding, profile.Responsibilities, profile.Delegation, profile.Escalation)
	return err
}
