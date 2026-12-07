package controlplane

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nep-ai/difqo/internal/store"
)

func TestChiefProfilesStayWithProjectBinding(t *testing.T) {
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
	projects := []store.SpecialistProject{
		{ID: "profile-work", Binding: "first", Name: "Work"},
		{ID: "profile-side", Binding: "second", Name: "Side project"},
	}
	newRouter := func() *http.ServeMux {
		router := http.NewServeMux()
		registerChiefProjects(router, tasks, func() []store.SpecialistProject { return projects }, nil)
		return router
	}
	router := newRouter()
	call := func(method, project, body string, status int) store.ChiefProfile {
		t.Helper()
		req := httptest.NewRequest(method, "/chief/projects/"+project+"/profile", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, project, res.Code, status, res.Body)
		}
		var profile chiefProfileDocument
		if res.Code == http.StatusOK && method != http.MethodHead {
			if err := json.Unmarshal(res.Body.Bytes(), &profile); err != nil {
				t.Fatal(err)
			}
		}
		return profile.ChiefProfile
	}
	empty := store.ChiefProfile{}
	if got := call(http.MethodGet, "profile-work", "", http.StatusOK); got != empty {
		t.Fatalf("existing project should start with an empty profile: %+v", got)
	}
	want := store.ChiefProfile{
		Responsibilities: "Own deploy decisions", Delegation: "Run checks", Escalation: "Ask before deploy",
	}
	if got := call(http.MethodPut, "profile-work", `{"binding":"first","responsibilities":" Own deploy decisions ","delegation":"Run checks","escalation":"Ask before deploy"}`, http.StatusOK); got != want {
		t.Fatalf("saved %+v, want %+v", got, want)
	}

	router = newRouter()
	call(http.MethodHead, "profile-work", "", http.StatusOK)
	call(http.MethodHead, "profile-work", `{"binding":"first"}`, http.StatusOK)
	if got := call(http.MethodGet, "profile-work", "", http.StatusOK); got != want {
		t.Fatalf("reloaded %+v, want %+v", got, want)
	}
	if got := call(http.MethodGet, "profile-side", "", http.StatusOK); got != empty {
		t.Fatalf("another project inherited the profile: %+v", got)
	}
	call(http.MethodPut, "unknown", "{}", http.StatusNotFound)
	call(http.MethodPut, "profile-work", `{"binding":"first","escalation":"\u0000"}`, http.StatusBadRequest)
	if got := call(http.MethodGet, "profile-work", "", http.StatusOK); got != want {
		t.Fatalf("invalid update replaced the saved profile: %+v", got)
	}
	projects[0].Binding = "changed"
	if got := call(http.MethodGet, "profile-work", "", http.StatusOK); got != empty {
		t.Fatalf("a different binding inherited the profile: %+v", got)
	}
	rebound := call(http.MethodPut, "profile-work", `{"binding":"changed","delegation":"Read status"}`, http.StatusOK)
	call(http.MethodPut, "profile-work", `{"binding":"first","delegation":"stale draft"}`, http.StatusConflict)
	if got := call(http.MethodGet, "profile-work", "", http.StatusOK); got != rebound {
		t.Fatalf("stale draft replaced the updated binding profile: %+v", got)
	}
}
