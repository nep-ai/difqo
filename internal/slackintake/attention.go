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

var ErrAttentionUnavailable = errors.New("Slack alerts are unavailable for this DM. Reconnect through an attention-enabled relay, then try again.")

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
		p.AttentionUnconfirmed = false
		p.AttentionUnavailable = false
		return nil
	})
	return connectionView(state), err
}

func (c *Connections) deliverAttention(ctx context.Context, expected store.SlackConnection) error {
	if expected.Pairing == nil || !expected.Pairing.AttentionEnabled {
		return nil
	}
	// Skip the transaction when there is no work. Recheck under the same
	// local lock used for opt-out and disconnect before attempting a send.
	if _, err := c.tasks.NextChiefAttention(ctx, expected.Pairing.AttentionCursor); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	_, err := c.tasks.UpdateSlackConnection(ctx, func(s *store.SlackConnection) error {
		p := s.Pairing
		if s.Mode != "official" || s.Generation != expected.Generation || p == nil ||
			p.ID != expected.Pairing.ID || p.Relay != c.origin || !p.RelayClaimed ||
			p.State != "connected" || !p.AttentionEnabled {
			return nil
		}
		item, err := c.tasks.NextChiefAttention(ctx, p.AttentionCursor)
		if errors.Is(err, sql.ErrNoRows) {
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
		response, err := c.relayRequest(ctx, http.MethodPost, p, "/attention", bytes.NewReader(payload))
		if err != nil {
			return err
		}
		defer response.Body.Close()
		switch response.StatusCode {
		case http.StatusAccepted:
			p.AttentionUnconfirmed = true
			p.AttentionCursor = item.ID
		case http.StatusNoContent:
			p.AttentionCursor = item.ID
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusConflict:
			p.AttentionEnabled = false
			p.AttentionUnavailable = true
		case http.StatusTooManyRequests:
			// The relay rejected the request before reserving a delivery.
			return ErrRelayUnavailable
		default:
			// Retry the same notice ID so an ambiguous transport failure
			// cannot be posted twice.
			return ErrRelayUnavailable
		}
		return nil
	})
	return err
}
