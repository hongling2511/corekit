-- +goose Up
-- The authorization rules the sample loads into memory at start-up: casbin
-- policy lines (auth.Rule) of the model authz.model names. Seeded with the
-- roles of the built-in RBAC model: admin may do everything, and manage
-- the rules (authz:rules, manage: a permission the rule routes require
-- besides that of their path, which no path rule grants); member may read
-- the users. No user holds a role yet: grant the first admin with
--   INSERT INTO authz_rules (type, v0, v1) VALUES ('g', '<user ID>', 'admin');
-- and restart; that admin manages the rest through /authz/rules.
-- Keys as in users: every unsigned 64-bit value, as MySQL's BIGINT UNSIGNED.
CREATE SEQUENCE authz_rules_id_seq;
CREATE TABLE authz_rules (
    id   NUMERIC(20)  NOT NULL DEFAULT nextval('authz_rules_id_seq') CHECK (id BETWEEN 0 AND 18446744073709551615),
    type VARCHAR(16)  NOT NULL,
    v0   VARCHAR(255) NOT NULL DEFAULT '',
    v1   VARCHAR(255) NOT NULL DEFAULT '',
    v2   VARCHAR(255) NOT NULL DEFAULT '',
    PRIMARY KEY (id)
);
ALTER SEQUENCE authz_rules_id_seq OWNED BY authz_rules.id;
INSERT INTO authz_rules (type, v0, v1, v2) VALUES
    ('p', 'admin', '/*', '*'),
    ('p', 'admin', 'authz:rules', 'manage'),
    ('p', 'member', '/me', 'GET'),
    ('p', 'member', '/users', 'GET'),
    ('p', 'member', '/users/:id', 'GET');

-- +goose Down
DROP TABLE authz_rules;
