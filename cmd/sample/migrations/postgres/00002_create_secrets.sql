-- +goose Up
-- Keys as in users: every unsigned 64-bit value, as MySQL's BIGINT UNSIGNED.
CREATE SEQUENCE secrets_id_seq;
CREATE TABLE secrets (
    id      NUMERIC(20)  NOT NULL DEFAULT nextval('secrets_id_seq') CHECK (id BETWEEN 0 AND 18446744073709551615),
    user_id NUMERIC(20)  NOT NULL,
    name    VARCHAR(255) NOT NULL,
    PRIMARY KEY (id),
    CONSTRAINT fk_secrets_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
);
ALTER SEQUENCE secrets_id_seq OWNED BY secrets.id;

-- +goose Down
DROP TABLE secrets;
