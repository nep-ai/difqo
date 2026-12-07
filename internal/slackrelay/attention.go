package slackrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5"
)

var errAttentionRate = errors.New("attention delivery is temporarily rate limited")

var attentionReasons = map[string]string{
	"worker_blocked":     "Reconnect the worker",
	"retries_exhausted":  "Check the worker before retrying",
	"run_failed":         "Inspect the failed run",
	"review_interrupted": "Inspect the interrupted review",
	"review_findings":    "Decide how to address the review findings",
	"review_patch":       "Review the checked changes",
}

func (p pairing) allowsAttention() bool {
	return p.claimed && !p.terminal() && dmID.MatchString(p.channel) && len(p.deliveryToken) > 0
}

func (r *relay) attentionReady(w http.ResponseWriter, req *http.Request) {
	id, proof, ok := pairingAuth(req)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	err := r.pairings.owned(req.Context(), id, proof, false, func(_ pgx.Tx, p pairing) error {
		if !p.allowsAttention() {
			return errPairingState
		}
		return nil
	})
	if err != nil {
		pairingError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *relay) attention(w http.ResponseWriter, req *http.Request) {
	id, proof, ok := pairingAuth(req)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var input struct {
		NoticeID string `json:"notice_id"`
		TaskID   int64  `json:"task_id"`
		Reason   string `json:"reason"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
		!proofID.MatchString(input.NoticeID) || input.TaskID <= 0 || attentionReasons[input.Reason] == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	ctx := req.Context()
	reserved, delivered, err := r.pairings.reserveAttention(ctx, id, proof, input.NoticeID)
	if errors.Is(err, errAttentionRate) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if err != nil {
		pairingError(w, err)
		return
	}
	if reserved {
		message := fmt.Sprintf("Difqo needs you · Goal %d\n%s. Open Needs you in your local Difqo app for evidence.", input.TaskID, attentionReasons[input.Reason])
		delivered, err = r.sendAttention(ctx, id, proof, input.NoticeID, message)
		if err != nil {
			pairingError(w, err)
			return
		}
	}
	if delivered {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The original send may still be running or may have reached Slack
	// without a confirmed response. Never send the same notice again.
	w.WriteHeader(http.StatusAccepted)
}

func (s pairingStore) reserveAttention(ctx context.Context, id, proof, notice string) (reserved, delivered bool, err error) {
	err = s.owned(ctx, id, proof, false, func(tx pgx.Tx, p pairing) error {
		if !p.allowsAttention() {
			return errPairingState
		}
		err := tx.QueryRow(ctx, `
			SELECT delivered_at IS NOT NULL FROM slack_relay_attention_receipts
			WHERE app_id = $1 AND pairing_id = $2 AND notice_id = $3`, s.appID, id, notice).Scan(&delivered)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var recent bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM slack_relay_attention_receipts
			WHERE app_id = $1 AND pairing_id = $2 AND reserved_at > clock_timestamp() - interval '1 second')
		`, s.appID, id).Scan(&recent); err != nil {
			return err
		}
		if recent {
			return errAttentionRate
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO slack_relay_attention_receipts (app_id, pairing_id, notice_id)
			VALUES ($1, $2, $3)`, s.appID, id, notice)
		reserved = err == nil
		return err
	})
	return reserved, delivered, err
}

func (r *relay) sendAttention(ctx context.Context, id, proof, notice, message string) (delivered bool, err error) {
	s := r.pairings
	var revoked bool
	err = s.owned(ctx, id, proof, false, func(tx pgx.Tx, p pairing) error {
		if !p.allowsAttention() {
			return errPairingState
		}
		token, err := s.tokens.Open(nil, nil, p.deliveryToken, s.tokenScope(id, p.workspace))
		if err != nil {
			return err
		}
		defer clear(token)
		err = r.slack.sendAttention(ctx, string(token), p.channel, message)
		if errors.Is(err, errRevoked) {
			revoked = true
			return s.retire(ctx, tx, id)
		}
		if err != nil {
			return nil // Preserve the reservation and report unconfirmed delivery.
		}
		_, err = tx.Exec(ctx, `
			UPDATE slack_relay_attention_receipts SET delivered_at = clock_timestamp()
			WHERE app_id = $1 AND pairing_id = $2 AND notice_id = $3`, s.appID, id, notice)
		delivered = err == nil
		return err
	})
	if err == nil && revoked {
		err = errPairingState
	}
	return delivered, err
}

func (s slackClient) sendAttention(ctx context.Context, token, channel, message string) error {
	var response struct {
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		Channel string `json:"channel"`
	}
	if err := s.post(ctx, "chat.postMessage", token, url.Values{
		"channel": {channel}, "text": {message}, "mrkdwn": {"false"}, "unfurl_links": {"false"}, "unfurl_media": {"false"},
	}, &response); err != nil {
		return err
	}
	if !response.OK && (response.Error == "token_revoked" || response.Error == "invalid_auth" || response.Error == "missing_scope") {
		return errRevoked
	}
	if !response.OK || response.Channel != channel {
		return errSlack
	}
	return nil
}
