package controlplane

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/nep-ai/difqo/internal/store"
)

func registerChiefMilestones(router *http.ServeMux, tasks store.Tasks, projects func() []store.SpecialistProject) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		var project store.SpecialistProject
		for _, candidate := range projects() {
			if candidate.ID == r.PathValue("project") && candidate.Binding != "" && candidate.Binding == r.URL.Query().Get("binding") {
				project = candidate
				break
			}
		}
		if project.ID == "" {
			http.Error(w, "Select the current project again.", http.StatusConflict)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet {
			milestones, err := tasks.ChiefMilestones(r.Context(), project)
			if err != nil {
				storeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, milestones)
			return
		}

		var input struct {
			store.MilestoneDraft
			Revision  int64  `json:"revision,omitempty"`
			RequestID string `json:"request_id,omitempty"`
		}
		if !decode(w, r, &input) {
			return
		}
		input.Title = strings.TrimSpace(input.Title)
		input.NextAction = strings.TrimSpace(input.NextAction)
		if input.Title == "" || utf8.RuneCountInString(input.Title) > 160 || utf8.RuneCountInString(input.NextAction) > 1000 ||
			strings.ContainsRune(input.Title, 0) || strings.ContainsRune(input.NextAction, 0) {
			http.Error(w, "Enter a title of up to 160 characters and a next action of up to 1,000 characters.", http.StatusBadRequest)
			return
		}
		switch input.Status {
		case "planned", "active", "blocked", "complete":
		default:
			http.Error(w, "Select a milestone status.", http.StatusBadRequest)
			return
		}

		if r.Method == http.MethodPost {
			if !chatRequestID.MatchString(input.RequestID) {
				http.Error(w, "A milestone request ID is required.", http.StatusBadRequest)
				return
			}
			milestone, err := tasks.CreateChiefMilestone(r.Context(), project, input.RequestID, input.MilestoneDraft)
			if err != nil {
				storeError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, milestone)
			return
		}
		id, ok := readID(w, r)
		if !ok {
			return
		}
		milestone, err := tasks.UpdateChiefMilestone(r.Context(), project, id, input.Revision, input.MilestoneDraft)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "This milestone changed or is outside this project. Copy your draft before reloading.", http.StatusConflict)
			return
		}
		if err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, milestone)
	}
	router.HandleFunc("GET /chief/projects/{project}/milestones", handle)
	router.HandleFunc("POST /chief/projects/{project}/milestones", handle)
	router.HandleFunc("PUT /chief/projects/{project}/milestones/{id}", handle)
}
