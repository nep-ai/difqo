package controlplane

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/nep-ai/difqo/internal/store"
)

func TestChiefAttentionPersistsAndResolves(t *testing.T) {
	dsn := os.Getenv("DIFQO_CHIEF_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a fresh migrated PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tasks := store.Tasks{DB: db}
	ctx := t.Context()
	project := store.SpecialistProject{ID: "attention-fixture", Name: "Reports", Binding: "bound", ExecutionBinding: "execution"}
	milestone, err := tasks.CreateChiefMilestone(ctx, project, "notice-fixture", store.MilestoneDraft{Title: "Internal pilot", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	turn, started, err := tasks.StartChiefTurn(ctx, "f0000000-0000-4000-8000-000000000001", store.ChatTurn{ChiefScope: store.ChiefScope{ProjectID: project.ID, Binding: project.Binding}, Text: "Test the report"})
	if err != nil || !started {
		t.Fatalf("start: %v %t", err, started)
	}
	if err := tasks.FinishChiefTurn(ctx, turn.ID, "I can check this.", "", "Test the report"); err != nil {
		t.Fatal(err)
	}
	task, err := tasks.ConfirmChiefProject(ctx, turn.ID, project, milestone.ID)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// An expired last attempt must become visible without a worker completion.
	exec(`INSERT INTO attempts (task_id, attempt_number, lease_expires_at)
		VALUES ($1, 3, clock_timestamp() - interval '1 minute')`, task.ID)
	router := http.NewServeMux()
	registerChief(router, tasks, func() []store.SpecialistProject { return []store.SpecialistProject{project} }, nil, nil)
	notice := func(reason string) store.ChiefAttention {
		t.Helper()
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/chief/attention", nil))
		var items []store.ChiefAttention
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &items) != nil {
			t.Fatalf("attention list: %d %s", resp.Code, resp.Body)
		}
		var item store.ChiefAttention
		for _, row := range items {
			if row.TaskID != task.ID {
				continue
			}
			if item.ID != 0 || row.Reason != reason {
				t.Fatalf("unexpected open notices: %+v", items)
			}
			item = row
		}
		if reason != "" && item.ID == 0 {
			t.Fatalf("missing notice %q", reason)
		}
		return item
	}
	refresh := func() {
		t.Helper()
		if err := tasks.RefreshChiefAttention(ctx); err != nil {
			t.Fatal(err)
		}
	}
	notice("")
	refresh()
	expired := notice("retries_exhausted")
	if expired.Project != "Reports" || expired.Milestone != "Internal pilot" {
		t.Fatalf("missing project or milestone context: %+v", expired)
	}
	refresh()
	if again := notice("retries_exhausted"); again.ID != expired.ID || !again.CreatedAt.Equal(expired.CreatedAt) {
		t.Fatalf("duplicate attention event created: %+v", again)
	}

	exec(`UPDATE attempts SET completed_at = clock_timestamp(), exit_code = 0, output = '', snapshot = '{}' WHERE id = $1`, expired.AttemptID)
	exec(`INSERT INTO chief_local_reviews (attempt_id, candidate) VALUES ($1, repeat('a', 40))`, expired.AttemptID)
	refresh()
	notice("")
	exec(`UPDATE chief_local_reviews SET state = 'findings' WHERE attempt_id = $1`, expired.AttemptID)
	refresh()
	notice("review_findings")
	exec(`UPDATE chief_local_reviews SET state = 'clear' WHERE attempt_id = $1`, expired.AttemptID)
	refresh()
	notice("review_patch")
	exec(`INSERT INTO review_checks (attempt_id, completed_at, exit_code) VALUES ($1, clock_timestamp(), 0)`, expired.AttemptID)
	exec(`INSERT INTO patch_approvals (attempt_id, check_id)
		VALUES ($1, (SELECT id FROM review_checks WHERE attempt_id = $1))`, expired.AttemptID)
	refresh()
	notice("")
}
