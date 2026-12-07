package controlplane

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/nep-ai/difqo/internal/store"
)

type chiefProfileDocument struct {
	store.ChiefProfile
	Binding string `json:"binding"`
}

func registerChiefProfiles(router *http.ServeMux, tasks store.Tasks, projects func() []store.SpecialistProject) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		for _, project := range projects() {
			if project.ID != r.PathValue("project") || project.Binding == "" {
				continue
			}
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodPut {
				profile, err := tasks.ChiefProfile(r.Context(), project)
				if err != nil {
					storeError(w, err)
					return
				}
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					return
				}
				writeJSON(w, http.StatusOK, chiefProfileDocument{ChiefProfile: profile, Binding: project.Binding})
				return
			}
			var profile chiefProfileDocument
			if !decode(w, r, &profile) {
				return
			}
			if profile.Binding != project.Binding {
				http.Error(w, "The project binding changed. Copy your draft before reloading this profile.", http.StatusConflict)
				return
			}
			for _, field := range []*string{&profile.Responsibilities, &profile.Delegation, &profile.Escalation} {
				*field = strings.TrimSpace(*field)
				if strings.ContainsRune(*field, 0) || utf8.RuneCountInString(*field) > 1000 {
					http.Error(w, "Each profile field must contain at most 1,000 characters.", http.StatusBadRequest)
					return
				}
			}
			if err := tasks.SaveChiefProfile(r.Context(), project, profile.ChiefProfile); err != nil {
				storeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, profile)
			return
		}
		http.Error(w, "Select a registered project.", http.StatusNotFound)
	}
	router.HandleFunc("GET /chief/projects/{project}/profile", handle)
	router.HandleFunc("PUT /chief/projects/{project}/profile", handle)
}
