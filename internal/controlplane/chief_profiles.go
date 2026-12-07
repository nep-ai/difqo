package controlplane

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/nep-ai/difqo/internal/store"
)

func registerChiefProfiles(router *http.ServeMux, tasks store.Tasks, projects func() []store.SpecialistProject) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		for _, project := range projects() {
			if project.ID != r.PathValue("project") || project.Binding == "" {
				continue
			}
			w.Header().Set("Cache-Control", "no-store")
			if r.Method == http.MethodGet {
				profile, err := tasks.ChiefProfile(r.Context(), project)
				if err != nil {
					storeError(w, err)
					return
				}
				writeJSON(w, http.StatusOK, profile)
				return
			}
			var profile store.ChiefProfile
			if !decode(w, r, &profile) {
				return
			}
			for _, field := range []*string{&profile.Responsibilities, &profile.Delegation, &profile.Escalation} {
				*field = strings.TrimSpace(*field)
				if strings.ContainsRune(*field, 0) || utf8.RuneCountInString(*field) > 1000 {
					http.Error(w, "Each profile field must contain at most 1,000 characters.", http.StatusBadRequest)
					return
				}
			}
			if err := tasks.SaveChiefProfile(r.Context(), project, profile); err != nil {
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
