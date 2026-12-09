package slackintake

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nep-ai/difqo/internal/store"
)

func TestAttentionOptInAndDelivery(t *testing.T) {
	db := isolatedSlackDatabase(t)
	ctx := t.Context()
	tasks := store.Tasks{DB: db}
	project := store.SpecialistProject{ID: "slack-alert-test", Binding: "bound", ExecutionBinding: "exec", Name: "Reports"}
	seed := func(requestID string) int64 {
		t.Helper()
		turn, started, err := tasks.StartChiefTurn(ctx, requestID, store.ChatTurn{
			Text: "Test the report", ChiefScope: store.ChiefScope{ProjectID: project.ID, Binding: project.Binding},
		})
		if err != nil || !started {
			t.Fatalf("create turn: %t %v", started, err)
		}
		if err := tasks.FinishChiefTurn(ctx, turn.ID, "Ready to check.", "", "Check reports"); err != nil {
			t.Fatal(err)
		}
		task, err := tasks.ConfirmChiefProject(ctx, turn.ID, project, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, `INSERT INTO attempts (task_id, attempt_number, lease_expires_at)
			VALUES ($1, 3, clock_timestamp() - interval '1 minute')`, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	seed("c0000000-0000-4000-8000-000000000001")
	binding := store.SlackBinding{AppID: "AALERT", WorkspaceID: "TALERT", OperatorID: "UALERT", ChannelID: "DALERT"}
	id, proof := strings.Repeat("a", 32), strings.Repeat("f", 64)
	type notice struct {
		NoticeID string `json:"notice_id"`
		TaskID   int64  `json:"task_id"`
		Reason   string `json:"reason"`
	}
	var mu sync.Mutex
	var attempted []notice
	var oldRelay atomic.Bool
	oldRelay.Store(true)
	var inboundPolls atomic.Int64
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+proof {
			t.Error("relay request did not use the active pairing proof")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "HEAD /pairings/" + id + "/attention":
			if oldRelay.Load() {
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "GET /pairings/" + id + "/events":
			inboundPolls.Add(1)
			json.NewEncoder(w).Encode(DeliveryBatch{Binding: binding, Events: []Delivery{}})
		case "POST /pairings/" + id + "/attention":
			var payload notice
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode notice: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			attempted = append(attempted, payload)
			switch len(attempted) {
			case 1:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 2:
				w.WriteHeader(http.StatusAccepted)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer relay.Close()
	_, err := tasks.UpdateSlackConnection(ctx, func(s *store.SlackConnection) error {
		s.Mode, s.Generation = "official", 100
		s.Pairing = &store.SlackPairing{ID: id, Proof: proof, Relay: relay.URL, RelayClaimed: true, State: "connected", Binding: binding}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	newConnection := func() *Connections {
		t.Helper()
		c, err := NewPilotConnections(tasks, relay.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		trustTestRelay(c, relay)
		return c
	}
	c := newConnection()
	if _, err := c.SetAttention(ctx, 99, id, true); !errors.Is(err, store.ErrSlackTransition) {
		t.Fatalf("stale opt-in: %v", err)
	}
	if view, err := c.SetAttention(ctx, 100, id, true); !errors.Is(err, ErrAttentionRelayUpgrade) || view.AttentionEnabled {
		t.Fatalf("old relay must give upgrade guidance without enabling alerts: %+v %v", view, err)
	}
	oldRelay.Store(false)
	if view, err := c.SetAttention(ctx, 100, id, true); err != nil || !view.AttentionEnabled {
		t.Fatalf("opt-in: %+v %v", view, err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	next := seed("c0000000-0000-4000-8000-000000000002")
	if err := tasks.RefreshChiefAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.syncAttention(ctx); !errors.Is(err, ErrRelayUnavailable) {
		t.Fatalf("failed alert send: %v", err)
	}
	c = newConnection()
	if view, err := c.Status(ctx); err != nil || view.State != "connected" || !view.AttentionRetrying || !view.AttentionEnabled || view.AttentionUnconfirmed {
		t.Fatalf("outbound retry must be visible without marking Slack disconnected: %+v %v", view, err)
	}
	if err := c.sync(ctx); err != nil || inboundPolls.Load() != 1 {
		t.Fatalf("inbound polling must still succeed: polls=%d err=%v", inboundPolls.Load(), err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if view, err := c.Status(ctx); err != nil || !view.AttentionUnconfirmed || view.AttentionRetrying {
		t.Fatalf("ambiguous result must be visible: %+v %v", view, err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	delivered := seed("c0000000-0000-4000-8000-000000000003")
	if err := tasks.RefreshChiefAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetAttention(ctx, 100, id, false); err != nil {
		t.Fatal(err)
	}
	seed("c0000000-0000-4000-8000-000000000004")
	if err := tasks.RefreshChiefAttention(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.syncAttention(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(attempted) != 3 || attempted[0] != attempted[1] || attempted[0].TaskID != next || attempted[2].TaskID != delivered ||
		attempted[0].Reason != "retries_exhausted" || len(attempted[0].NoticeID) != 64 {
		t.Fatalf("expected one new notice, retried with the same identity: %+v", attempted)
	}
}
