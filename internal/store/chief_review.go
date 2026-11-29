package store

import (
	"context"
	"database/sql"
	"errors"
)

type ChiefReview struct {
	Candidate string `json:"candidate"`
	State     string `json:"state"`
	Summary   string `json:"summary,omitempty"`
}

type ChiefReviewClaim struct {
	Task  Task
	Claim int
}

func (s Tasks) ClaimChiefReview(ctx context.Context, project SpecialistProject) (ChiefReviewClaim, error) {
	if project.ExecutionBinding == "" {
		return ChiefReviewClaim{}, sql.ErrNoRows
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ChiefReviewClaim{}, err
	}
	defer tx.Rollback()
	var claim ChiefReviewClaim
	var taskID, attemptID int64
	// The last expired lease becomes visible as attention instead of looping.
	_, err = tx.ExecContext(ctx, `
		UPDATE chief_local_reviews r SET state = 'attention', summary = 'The local reviewer was interrupted. Review the patch manually.'
		FROM attempts a JOIN chief_project_jobs j ON j.task_id = a.task_id
		WHERE a.id = r.attempt_id AND j.project->>'execution_binding' = $1
			AND r.state = 'running' AND r.claims = 3 AND r.lease_until <= clock_timestamp()`, project.ExecutionBinding)
	if err != nil {
		return claim, err
	}
	err = tx.QueryRowContext(ctx, `
		WITH next AS (
			SELECT r.attempt_id, a.task_id
			FROM chief_local_reviews r JOIN attempts a ON a.id = r.attempt_id
			JOIN chief_project_jobs j ON j.task_id = a.task_id
			WHERE j.project->>'execution_binding' = $1 AND r.claims < 3
			  AND (r.state = 'queued' OR (r.state = 'running' AND r.lease_until <= clock_timestamp()))
			ORDER BY r.attempt_id LIMIT 1 FOR UPDATE OF r SKIP LOCKED
		)
		UPDATE chief_local_reviews r SET state = 'running', claims = r.claims + 1,
			lease_until = clock_timestamp() + interval '3 minutes'
		FROM next WHERE r.attempt_id = next.attempt_id
		RETURNING next.task_id, r.attempt_id, r.claims`, project.ExecutionBinding).
		Scan(&taskID, &attemptID, &claim.Claim)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.Commit(); err != nil {
			return claim, err
		}
		return claim, sql.ErrNoRows
	}
	if err != nil {
		return claim, err
	}
	claim.Task, err = scanTask(tx.QueryRowContext(ctx, taskQuery+" WHERE t.id = $2", maxAttempts, taskID))
	if err != nil {
		return claim, err
	}
	if claim.Task.Attempt == nil || claim.Task.Attempt.ID != attemptID || claim.Task.ChiefReview == nil {
		return claim, errors.New("independent review no longer matches the latest coding attempt")
	}
	return claim, tx.Commit()
}

func (s Tasks) FinishChiefReview(ctx context.Context, attemptID int64, claim int, candidate, state, summary string) error {
	if state != "clear" && state != "findings" && state != "attention" {
		return errors.New("invalid independent review result")
	}
	result, err := s.DB.ExecContext(ctx, `
		UPDATE chief_local_reviews SET state = $4, summary = $5, lease_until = NULL
		WHERE attempt_id = $1 AND claims = $2 AND candidate = $3
			AND state = 'running' AND lease_until > clock_timestamp()`,
		attemptID, claim, candidate, state, summary)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrInactiveLease
	}
	return nil
}
