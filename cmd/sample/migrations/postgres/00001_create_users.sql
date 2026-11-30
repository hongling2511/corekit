-- +goose Up
CREATE TABLE users (
    id   BIGSERIAL    NOT NULL,
    name VARCHAR(255) NOT NULL,
    PRIMARY KEY (id)
);

-- +goose Down
DROP TABLE users;
