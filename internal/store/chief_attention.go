package store

import (
	"context"
	"time"
)

type ChiefAttention struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"task_id"`
	AttemptID int64     `json:"attempt_id"`
	Project   string    `json:"project"`
	Milestone string    `json:"milestone,omitempty"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// RefreshChiefAttention records all current Chief of Staff blockers, including
// attempt leases that expired without a worker result. No browser is required.
func (s Tasks) RefreshChiefAttention(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE chief_attention IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		WITH current AS MATERIALIZED (
			SELECT j.task_id, a.id AS attempt_id, CASE
				WHEN a.blocked THEN 'worker_blocked'
				WHEN a.completed_at IS NULL AND a.attempt_number >= $1 AND a.lease_expires_at <= statement_timestamp()
					THEN 'retries_exhausted'
				WHEN a.completed_at IS NULL OR p.attempt_id IS NOT NULL THEN NULL
				WHEN a.exit_code <> 0 THEN 'run_failed'
				WHEN r.state IN ('queued', 'running') THEN NULL
				WHEN r.state = 'attention' THEN 'review_interrupted'
				WHEN r.state = 'findings' THEN 'review_findings'
				WHEN a.snapshot IS NOT NULL THEN 'review_patch'
			END AS reason
			FROM chief_project_jobs j
			JOIN LATERAL (
				SELECT id, blocked, completed_at, attempt_number, lease_expires_at, exit_code, snapshot
				FROM attempts WHERE task_id = j.task_id ORDER BY attempt_number DESC LIMIT 1
			) a ON true
			LEFT JOIN chief_local_reviews r ON r.attempt_id = a.id
			LEFT JOIN patch_approvals p ON p.attempt_id = a.id
		), resolved AS (
			UPDATE chief_attention n SET resolved_at = clock_timestamp()
			WHERE n.resolved_at IS NULL
				AND NOT EXISTS (SELECT 1 FROM current c WHERE c.attempt_id = n.attempt_id AND c.reason = n.reason)
		)
		INSERT INTO chief_attention (task_id, attempt_id, reason)
		SELECT c.task_id, c.attempt_id, c.reason FROM current c WHERE c.reason IS NOT NULL
			AND NOT EXISTS (
				SELECT 1 FROM chief_attention n
				WHERE n.attempt_id = c.attempt_id AND n.reason = c.reason AND n.resolved_at IS NULL
			)
		ON CONFLICT (attempt_id, reason) DO UPDATE SET resolved_at = NULL
		WHERE chief_attention.resolved_at IS NOT NULL`, maxAttempts); err != nil {
		return err
	}
	return tx.Commit()
}

func (s Tasks) OpenChiefAttention(ctx context.Context) ([]ChiefAttention, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT n.id, n.task_id, n.attempt_id, j.project->>'name', COALESCE(m.title, ''), n.reason, n.created_at
		FROM chief_attention n JOIN chief_project_jobs j ON j.task_id = n.task_id
		LEFT JOIN chief_milestones m ON m.id = j.milestone_id
		WHERE n.resolved_at IS NULL ORDER BY n.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ChiefAttention{}
	for rows.Next() {
		var n ChiefAttention
		if err := rows.Scan(&n.ID, &n.TaskID, &n.AttemptID, &n.Project, &n.Milestone, &n.Reason, &n.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, n)
	}
	return items, rows.Err()
}

// LatestChiefAttention returns the baseline for new delivery subscriptions.
func (s Tasks) LatestChiefAttention(ctx context.Context) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(max(id), 0) FROM chief_attention`).Scan(&id)
	return id, err
}

func (s Tasks) NextChiefAttention(ctx context.Context, after int64) (ChiefAttention, error) {
	var item ChiefAttention
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, task_id, reason, created_at FROM chief_attention
		WHERE resolved_at IS NULL AND id > $1 ORDER BY id LIMIT 1`, after).
		Scan(&item.ID, &item.TaskID, &item.Reason, &item.CreatedAt)
	return item, err
}
