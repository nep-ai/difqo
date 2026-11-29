package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/nep-ai/difqo/internal/store"
)

func TestChiefConversationPersistsAndReusesContext(t *testing.T) {
	dsn := os.Getenv("DIFQO_CHIEF_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a fresh migrated PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	router := http.NewServeMux()
	type input struct {
		history []store.ChatTurn
		current store.ChatTurn
	}
	seen := make(chan input, 2)
	release := make(chan struct{}, 2)
	defer close(release)
	talk := func(ctx context.Context, history []store.ChatTurn, current store.ChatTurn) (store.ChiefAnswer, error) {
		seen <- input{history, current}
		select {
		case <-release:
			return store.ChiefAnswer{Reply: "Tell me what to check.", Goal: current.Text}, nil
		case <-ctx.Done():
			return store.ChiefAnswer{}, ctx.Err()
		}
	}
	tasks := store.Tasks{DB: db}
	projects := []store.SpecialistProject{{ID: "fixture", Name: "Fixture Project", Binding: "binding", ExecutionBinding: "bound-command"}}
	registerChief(router, tasks, func() []store.SpecialistProject { return projects }, nil, talk)
	call := func(method, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/chief/conversation", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	post := func(body string) (int, store.ChatTurn) {
		response := call(http.MethodPost, body)
		var turn store.ChatTurn
		if response.Code == http.StatusAccepted && json.Unmarshal(response.Body.Bytes(), &turn) != nil {
			t.Fatal("invalid turn response")
		}
		return response.Code, turn
	}
	waitFor := func(id int64) store.ChatTurn {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			response := call(http.MethodGet, "")
			var turns []store.ChatTurn
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &turns) != nil {
				t.Fatal(response.Body.String())
			}
			if len(turns) > 0 && turns[0].ID == id && turns[0].State == "completed" {
				return turns[0]
			}
		}
		t.Fatal("turn did not complete")
		return store.ChatTurn{}
	}
	receive := func() input {
		t.Helper()
		select {
		case received := <-seen:
			return received
		case <-time.After(5 * time.Second):
			t.Fatal("Codex conversation was not started")
			return input{}
		}
	}
	firstRequest := `{"request_id":"00000000-0000-4000-8000-000000000001","attachments":[{"name":"fixture.txt","data":"Zml4dHVyZQ=="}]}`
	secondRequest := `{"request_id":"00000000-0000-4000-8000-000000000002","text":"Check the error in that file.","attachments":[]}`
	status, first := post(firstRequest)
	if status != http.StatusAccepted || first.State != "running" || len(first.Attachments) != 1 || len(first.Attachments[0].Data) != 0 {
		t.Fatalf("invalid file-only turn: %d %+v", status, first)
	}
	if got := receive(); len(got.history) != 0 || string(got.current.Attachments[0].Data) != "fixture" {
		t.Fatalf("invalid initial Codex input: %+v", got)
	}
	if status, replay := post(firstRequest); status != http.StatusAccepted || replay.ID != first.ID {
		t.Fatalf("unexpected replay: %d %+v", status, replay)
	}
	if status, _ := post(secondRequest); status != http.StatusConflict {
		t.Fatalf("concurrent send returned %d", status)
	}
	release <- struct{}{}
	if reply := waitFor(first.ID); reply.Reply != "Tell me what to check." {
		t.Fatalf("reply not persisted: %+v", reply)
	}
	// A freshly registered handler sees the same conversation and reuses it.
	router = http.NewServeMux()
	registerChief(router, tasks, func() []store.SpecialistProject { return projects }, nil, talk)
	status, second := post(secondRequest)
	if status != http.StatusAccepted {
		t.Fatalf("follow-up returned %d", status)
	}
	got := receive()
	if len(got.history) != 1 || got.history[0].Reply == "" ||
		len(got.current.Attachments) != 1 || string(got.current.Attachments[0].Data) != "fixture" {
		t.Fatalf("follow-up lost context: %+v", got)
	}
	release <- struct{}{}
	confirmed := waitFor(second.ID)
	if confirmed.Proposal != "Check the error in that file." {
		t.Fatalf("coding proposal not persisted: %+v", confirmed)
	}
	callProject := func(project string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/chief/conversation/%d/project", second.ID),
			strings.NewReader(`{"project_id":"`+project+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if response := callProject("unregistered"); response.Code != http.StatusBadRequest {
		t.Fatalf("unregistered project returned %d", response.Code)
	}
	var job store.Task
	for range 2 {
		response := callProject("fixture")
		var saved store.Task
		if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &saved) != nil ||
			saved.ChiefProject == nil || saved.ChiefProject.ID != "fixture" || (job.ID != 0 && job.ID != saved.ID) {
			t.Fatalf("invalid or duplicate approval: %s", response.Body)
		}
		job = saved
	}
	if _, err := tasks.ClaimCodex(t.Context(), 0, job.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unbound claim returned %v", err)
	}
	stale := projects[0]
	stale.ExecutionBinding += "-changed"
	if _, err := tasks.ClaimChiefProject(t.Context(), stale); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("changed project config claimed existing work: %v", err)
	}
	claimed, err := tasks.ClaimChiefProject(t.Context(), projects[0])
	if err != nil || claimed.ID != job.ID || len(claimed.Attachments) != 1 ||
		string(claimed.Attachments[0].Data) != "fixture" {
		t.Fatalf("project claim did not preserve scope and files: %+v, %v", claimed, err)
	}
	candidate := strings.Repeat("a", 40)
	attempt := claimed.Attempt.ID
	result := store.Result{Snapshot: &store.Snapshot{Candidate: candidate}}
	if err := tasks.Complete(t.Context(), attempt, result); err != nil {
		t.Fatal(err)
	}
	if err := tasks.Complete(t.Context(), attempt, result); err != nil {
		t.Fatalf("coding result replay was not idempotent: %v", err)
	}
	if _, err := tasks.ClaimChiefReview(t.Context(), stale); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("changed project config claimed a review: %v", err)
	}
	review, err := tasks.ClaimChiefReview(t.Context(), projects[0])
	if err != nil || review.Task.ChiefReview == nil || review.Task.ChiefReview.Candidate != candidate ||
		review.Task.Attempt.ID != attempt || review.Task.ChiefReview.State != "running" {
		t.Fatalf("could not claim the exact candidate: %+v, %v", review, err)
	}
	if _, err := tasks.ClaimChiefReview(t.Context(), projects[0]); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an active or duplicate review was claimed: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE chief_local_reviews SET lease_until = now() - interval '1 second' WHERE attempt_id = $1", attempt); err != nil {
		t.Fatal(err)
	}
	recovered, err := tasks.ClaimChiefReview(t.Context(), projects[0])
	if err != nil || recovered.Claim != review.Claim+1 {
		t.Fatalf("interrupted review was not reclaimed: %+v, %v", recovered, err)
	}
	if err := tasks.FinishChiefReview(t.Context(), attempt, review.Claim, candidate, "clear", "Stale"); !errors.Is(err, store.ErrInactiveLease) {
		t.Fatalf("stale review was accepted: %v", err)
	}
	if err := tasks.FinishChiefReview(t.Context(), attempt, recovered.Claim, candidate, "findings", "Review fixture finding."); err != nil {
		t.Fatal(err)
	}
	updated, err := tasks.Get(t.Context(), job.ID)
	if err != nil || updated.ChiefReview == nil || updated.ChiefReview.State != "findings" ||
		updated.ChiefReview.Summary != "Review fixture finding." || updated.ChiefReview.Candidate != candidate {
		t.Fatalf("review did not reach the original goal: %+v, %v", updated, err)
	}

}
