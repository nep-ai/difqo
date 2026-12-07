package controlplane

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nep-ai/difqo/internal/store"
)

func TestChiefMilestoneScopeAndRevision(t *testing.T) {
	dsn := os.Getenv("DIFQO_CHIEF_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a fresh migrated PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects := []store.SpecialistProject{
		{ID: "milestone-a", Binding: "alpha"},
		{ID: "milestone-b", Binding: "beta"},
	}
	router := http.NewServeMux()
	registerChiefMilestones(router, store.Tasks{DB: db}, func() []store.SpecialistProject { return projects })
	call := func(method, path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		return res.Body.Bytes()
	}
	read := func(raw []byte) store.ChiefMilestone {
		t.Helper()
		var milestone store.ChiefMilestone
		if err := json.Unmarshal(raw, &milestone); err != nil {
			t.Fatal(err)
		}
		return milestone
	}
	const a = "/chief/projects/milestone-a/milestones"
	const b = "/chief/projects/milestone-b/milestones"
	const draft = `{"title":"Test rollout","status":"planned","next_action":"Run one test","request_id":"a0000000-0000-4000-8000-000000000049"}`
	first := read(call(http.MethodPost, a+"?binding=alpha", draft, http.StatusCreated))
	replay := read(call(http.MethodPost, a+"?binding=alpha", draft, http.StatusCreated))
	if first.ID == 0 || first.ID != replay.ID || first.Revision != 1 {
		t.Fatalf("unexpected create or replay: %+v / %+v", first, replay)
	}
	item := fmt.Sprintf("%s/%d?binding=alpha", a, first.ID)
	const update = `{"title":"Test rollout","status":"blocked","next_action":"Restore the fixture","revision":1}`
	call(http.MethodPut, fmt.Sprintf("%s/%d?binding=beta", b, first.ID), update, http.StatusConflict)
	unchanged := read(call(http.MethodPut, item, `{"title":"Test rollout","status":"planned","next_action":"Run one test","revision":1}`, http.StatusOK))
	if unchanged.Revision != first.Revision || !unchanged.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("no-op edit changed revision or timestamp: %+v", unchanged)
	}
	last := read(call(http.MethodPut, item, update, http.StatusOK))
	if last.Revision != 2 || last.Status != "blocked" || last.NextAction != "Restore the fixture" {
		t.Fatalf("unexpected updated milestone: %+v", last)
	}
	call(http.MethodPut, item, update, http.StatusConflict)
	call(http.MethodGet, a+"?binding=old", "", http.StatusConflict)
	var list []store.ChiefMilestone
	if err := json.Unmarshal(call(http.MethodGet, a+"?binding=alpha", "", http.StatusOK), &list); err != nil ||
		len(list) != 1 || list[0].ID != first.ID || list[0].Revision != last.Revision {
		t.Fatalf("unexpected list: %+v (%v)", list, err)
	}
	if got := strings.TrimSpace(string(call(http.MethodGet, b+"?binding=beta", "", http.StatusOK))); got != "[]" {
		t.Fatalf("another project inherited the milestone: %s", got)
	}
}
