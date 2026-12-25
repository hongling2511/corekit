-- +goose Up
-- No two users have one name, ignoring case. Changes nothing and fails
-- where names repeat already: see "Unique user names" in the README.
CREATE UNIQUE INDEX uq_users_name ON users (lower(name));

-- +goose Down
DROP INDEX uq_users_name;
