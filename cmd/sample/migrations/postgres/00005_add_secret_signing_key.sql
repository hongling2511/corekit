-- +goose Up
-- The key a secret signs requests with (auth strategy hmac), 64 hex
-- characters made at creation and shown once; empty for a secret made
-- before this migration, which cannot sign.
ALTER TABLE secrets ADD COLUMN signing_key VARCHAR(64) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE secrets DROP COLUMN signing_key;
