-- +goose Up
-- The key holds every unsigned 64-bit value, as MySQL's BIGINT UNSIGNED
-- does, so the same IDs name users on both databases.
CREATE SEQUENCE users_id_seq;
CREATE TABLE users (
    id   NUMERIC(20) NOT NULL DEFAULT nextval('users_id_seq') CHECK (id BETWEEN 0 AND 18446744073709551615),
    name VARCHAR(255) NOT NULL,
    PRIMARY KEY (id)
);
ALTER SEQUENCE users_id_seq OWNED BY users.id;

-- +goose Down
DROP TABLE users;
