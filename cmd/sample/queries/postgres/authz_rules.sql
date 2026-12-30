-- name: ListAllAuthzRules :many
SELECT id, type, v0, v1, v2 FROM authz_rules ORDER BY id;

-- name: ListAuthzRules :many
SELECT id, type, v0, v1, v2 FROM authz_rules ORDER BY id LIMIT $1 OFFSET $2;

-- name: CountAuthzRules :one
SELECT COUNT(*) FROM authz_rules;

-- name: CreateAuthzRule :one
INSERT INTO authz_rules (type, v0, v1, v2) VALUES ($1, $2, $3, $4) RETURNING id;

-- name: DeleteAuthzRule :execrows
DELETE FROM authz_rules WHERE id = $1;
