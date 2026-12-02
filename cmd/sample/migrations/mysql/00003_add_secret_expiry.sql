-- +goose Up
-- A secret expires at expires_at, or never when it is NULL; the
-- cleanup_expired_secrets cron job deletes the expired ones.
ALTER TABLE secrets ADD COLUMN expires_at DATETIME(6) NULL;
CREATE INDEX idx_secrets_expires_at ON secrets (expires_at);

-- +goose Down
DROP INDEX idx_secrets_expires_at ON secrets;
ALTER TABLE secrets DROP COLUMN expires_at;
