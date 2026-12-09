package slackintake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/nep-ai/difqo/internal/store"
)

var (
	ErrAttentionUnavailable  = errors.New("Slack alerts are unavailable for this DM. Reconnect through an attention-enabled relay, then try again.")
	ErrAttentionRelayUpgrade = errors.New("Slack alerts are unavailable until the Slack relay is upgraded. Ask the relay administrator to update it, then try again.")
)

func (c *Connections) SetAttention(ctx context.Context, generation int64, id string, enabled bool) (ConnectionView, error) {
	state, err := c.tasks.UpdateSlackConnection(ctx, func(s *store.SlackConnection) error {
		p := s.Pairing
		if s.Mode != "official" || s.Generation != generation || p == nil || p.ID != id ||
			p.Relay != c.origin || !p.RelayClaimed || p.State == "disconnecting" {
			return store.ErrSlackTransition
		}
		if p.AttentionEnabled == enabled && !p.AttentionUnavailable {
			return nil
		}
		if enabled {
			response, err := c.relayRequest(ctx, http.MethodHead, p, "/attention", nil)
			if err != nil {
				return err
			}
			defer response.Body.Close()
			switch response.StatusCode {
			case http.StatusNoContent:
			case http.StatusNotFound, http.StatusUnauthorized, http.StatusConflict:
				return ErrAttentionUnavailable
			case http.StatusMethodNotAllowed:
				return ErrAttentionRelayUpgrade
			default:
				return ErrRelayUnavailable
			}
			if err := c.tasks.RefreshChiefAttention(ctx); err != nil {
				return err
			}
			baseline, err := c.tasks.LatestChiefAttention(ctx)
			if err != nil {
				return err
			}
			p.AttentionCursor = baseline
		}
		p.AttentionEnabled = enabled
		p.AttentionRetrying = false
		p.AttentionUnconfirmed = false
		p.AttentionUnavailable = false
		return nil
	})
	return connectionView(state), err
}

func (c *Connections) syncAttention(ctx context.Context) error {
	expected, err := c.tasks.SlackConnection(ctx)
	p := expected.Pairing
	if err != nil || expected.Mode != "official" || p == nil || p.Relay != c.origin ||
		!p.RelayClaimed || p.State != "connected" || !p.AttentionEnabled {
		return err
	}
	// Skip the transaction when there is nothing to send or clear. Recheck
	// under the lock shared with opt-out and disconnect before sending.
	if _, err := c.tasks.NextChiefAttention(ctx, p.AttentionCursor); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !p.AttentionRetrying {
			return nil
		}
	}
	var retryErr error
	_, err = c.tasks.UpdateSlackConnection(ctx, func(s *store.SlackConnection) error {
		p := s.Pairing
		if s.Mode != "official" || s.Generation != expected.Generation || p == nil ||
			p.ID != expected.Pairing.ID || p.Relay != c.origin || !p.RelayClaimed ||
			p.State != "connected" || !p.AttentionEnabled {
			return nil
		}
		item, err := c.tasks.NextChiefAttention(ctx, p.AttentionCursor)
		if errors.Is(err, sql.ErrNoRows) {
			p.AttentionRetrying = false
			return nil
		}
		if err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s", p.ID, item.ID, item.CreatedAt.UTC().Format(time.RFC3339Nano))))
		payload, err := json.Marshal(struct {
			NoticeID string `json:"notice_id"`
			TaskID   int64  `json:"task_id"`
			Reason   string `json:"reason"`
		}{hex.EncodeToString(digest[:]), item.TaskID, item.Reason})
		if err != nil {
			return err
		}
		// Commit retry status without advancing the cursor. The next attempt
		// must use the same notice ID even if the original reached the relay.
		retry := func(err error) {
			p.AttentionRetrying = true
			retryErr = err
		}
		response, err := c.relayRequest(ctx, http.MethodPost, p, "/attention", bytes.NewReader(payload))
		if err != nil {
			retry(err)
			return nil
		}
		defer response.Body.Close()
		p.AttentionRetrying = false
		switch response.StatusCode {
		case http.StatusAccepted:
			p.AttentionUnconfirmed = true
			p.AttentionCursor = item.ID
		case http.StatusNoContent:
			p.AttentionCursor = item.ID
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusConflict:
			p.AttentionEnabled = false
			p.AttentionUnavailable = true
		default:
			retry(ErrRelayUnavailable)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return retryErr
}
