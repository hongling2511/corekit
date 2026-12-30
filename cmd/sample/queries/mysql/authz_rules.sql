-- name: ListAllAuthzRules :many
SELECT id, type, v0, v1, v2 FROM authz_rules ORDER BY id;

-- name: ListAuthzRules :many
SELECT id, type, v0, v1, v2 FROM authz_rules ORDER BY id LIMIT ? OFFSET ?;

-- name: CountAuthzRules :one
SELECT COUNT(*) FROM authz_rules;

-- name: CreateAuthzRule :execlastid
INSERT INTO authz_rules (type, v0, v1, v2) VALUES (?, ?, ?, ?);

-- name: DeleteAuthzRule :execrows
DELETE FROM authz_rules WHERE id = ?;
