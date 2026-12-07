BEGIN;

ALTER TABLE slack_relay_pairings ADD COLUMN sealed_delivery_token bytea
    CHECK (sealed_delivery_token IS NULL OR (dm_channel <> '' AND NOT revoked));

CREATE TABLE slack_relay_attention_receipts (
    app_id text NOT NULL,
    pairing_id text NOT NULL,
    notice_id text NOT NULL CHECK (notice_id ~ '^[0-9a-f]{64}$'),
    reserved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    delivered_at timestamptz,
    PRIMARY KEY (app_id, pairing_id, notice_id),
    FOREIGN KEY (app_id, pairing_id) REFERENCES slack_relay_pairings (app_id, id) ON DELETE CASCADE
);

CREATE INDEX slack_relay_attention_recent
    ON slack_relay_attention_receipts (app_id, pairing_id, reserved_at DESC);

COMMIT;
