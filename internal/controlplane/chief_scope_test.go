package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nep-ai/difqo/internal/store"
)

func TestChiefProjectScope(t *testing.T) {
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
	a := store.SpecialistProject{ID: "scope-a", Name: "First", Binding: "alpha", ExecutionBinding: "run-alpha"}
	b := store.SpecialistProject{ID: "scope-b", Name: "Second", Binding: "beta", ExecutionBinding: "run-beta"}
	profile := store.ChiefProfile{Responsibilities: "Own release readiness"}
	if err := tasks.SaveChiefProfile(t.Context(), a, profile); err != nil {
		t.Fatal(err)
	}
	type input struct {
		history []store.ChatTurn
		message store.ChatTurn
	}
	seen := make(chan input, 3)
	talk := func(_ context.Context, history []store.ChatTurn, message store.ChatTurn) (store.ChiefAnswer, error) {
		seen <- input{history, message}
		return store.ChiefAnswer{Reply: "Reply", Goal: "Run project check"}, nil
	}
	newRouter := func() *http.ServeMux {
		mux := http.NewServeMux()
		registerChief(mux, tasks, func() []store.SpecialistProject { return []store.SpecialistProject{a, b} }, nil, talk)
		return mux
	}
	router := newRouter()
	call := func(method, path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		return res.Body.Bytes()
	}
	const endpoint = "/chief/conversation"
	history := func(project store.SpecialistProject) []store.ChatTurn {
		t.Helper()
		var turns []store.ChatTurn
		raw := call(http.MethodGet, endpoint+"?project_id="+project.ID+"&project_binding="+project.Binding, "", http.StatusOK)
		if err := json.Unmarshal(raw, &turns); err != nil {
			t.Fatal(err)
		}
		return turns
	}
	post := func(project store.SpecialistProject, request string) (store.ChatTurn, input) {
		t.Helper()
		var saved store.ChatTurn
		if err := json.Unmarshal(call(http.MethodPost, endpoint, request, http.StatusAccepted), &saved); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			turns := history(project)
			if len(turns) > 0 && turns[0].ID == saved.ID && turns[0].State == "completed" {
				return saved, <-seen
			}
		}
		t.Fatal("turn did not complete in project conversation")
		return store.ChatTurn{}, input{}
	}
	first, firstInput := post(a, `{"request_id":"a0000000-0000-4000-8000-000000000001","project_id":"scope-a","project_binding":"alpha","attachments":[{"name":"fixture.txt","data":"Zml4dHVyZQ=="}]}`)
	if firstInput.message.Profile == nil || *firstInput.message.Profile != profile || len(firstInput.history) != 0 {
		t.Fatalf("unexpected first project context: %+v", firstInput)
	}
	router = newRouter()
	second, secondInput := post(b, `{"request_id":"a0000000-0000-4000-8000-000000000002","project_id":"scope-b","project_binding":"beta","text":"Run the check"}`)
	if len(secondInput.history) != 0 || len(secondInput.message.Attachments) != 0 ||
		secondInput.message.Profile == nil || *secondInput.message.Profile != (store.ChiefProfile{}) {
		t.Fatalf("another project leaked into the turn: %+v", secondInput)
	}
	_, returned := post(a, `{"request_id":"a0000000-0000-4000-8000-000000000003","project_id":"scope-a","project_binding":"alpha","text":"What is this file?"}`)
	if len(returned.history) != 1 || returned.history[0].ID != first.ID ||
		len(returned.message.Attachments) != 1 || string(returned.message.Attachments[0].Data) != "fixture" {
		t.Fatalf("project context did not resume: %+v", returned)
	}
	milestone := func(project store.SpecialistProject, requestID, status string) store.ChiefMilestone {
		t.Helper()
		var row store.ChiefMilestone
		path := "/chief/projects/" + project.ID + "/milestones?binding=" + project.Binding
		raw := call(http.MethodPost, path, fmt.Sprintf(`{"title":"Pilot","status":%q,"request_id":%q}`, status, requestID), http.StatusCreated)
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	other := milestone(a, "b0000000-0000-4000-8000-000000000001", "active")
	complete := milestone(b, "b0000000-0000-4000-8000-000000000002", "complete")
	target := milestone(b, "b0000000-0000-4000-8000-000000000003", "active")
	confirmation := fmt.Sprintf("%s/%d/project", endpoint, second.ID)
	call(http.MethodPost, confirmation, `{"project_id":"scope-a"}`, http.StatusConflict)
	for _, invalid := range []int64{other.ID, complete.ID, -1} {
		call(http.MethodPost, confirmation, fmt.Sprintf(`{"project_id":"scope-b","milestone_id":%d}`, invalid), http.StatusConflict)
	}
	body := fmt.Sprintf(`{"project_id":"scope-b","milestone_id":%d}`, target.ID)
	raw := call(http.MethodPost, confirmation, body, http.StatusAccepted)
	var task store.Task
	if err := json.Unmarshal(raw, &task); err != nil || task.ChiefProject == nil || task.ChiefProject.ID != b.ID ||
		len(task.Attachments) != 0 || task.Milestone == nil || task.Milestone.ID != target.ID {
		t.Fatalf("job has wrong scope, milestone or inherited files: %s (%v)", raw, err)
	}
	raw = call(http.MethodPost, confirmation, body, http.StatusAccepted)
	var replay store.Task
	if err := json.Unmarshal(raw, &replay); err != nil || replay.ID != task.ID {
		t.Fatalf("confirmation retry created another task: %s (%v)", raw, err)
	}
	call(http.MethodPost, confirmation, `{"project_id":"scope-b"}`, http.StatusConflict)
	call(http.MethodPost, endpoint, `{"request_id":"a0000000-0000-4000-8000-000000000002","project_id":"scope-a","project_binding":"alpha","text":"Replay"}`, http.StatusConflict)
	call(http.MethodGet, endpoint+"?project_id=scope-a&project_binding=old", "", http.StatusConflict)
}
