-- +goose Up
-- A bcrypt hash of the user's password; empty for a user without one, who
-- cannot log in. The password itself is never stored.
ALTER TABLE users ADD COLUMN password_hash VARCHAR(255) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE users DROP COLUMN password_hash;
