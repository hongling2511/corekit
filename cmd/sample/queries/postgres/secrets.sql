-- name: ListSecrets :many
SELECT id, user_id, name FROM secrets ORDER BY id LIMIT $1 OFFSET $2;

-- name: CountSecrets :one
SELECT COUNT(*) FROM secrets;

-- name: GetSecret :one
SELECT id, user_id, name FROM secrets WHERE id = $1;

-- name: GetSigningKey :one
SELECT user_id, signing_key FROM secrets
WHERE id = $1 AND signing_key <> '' AND (expires_at IS NULL OR expires_at > $2);

-- name: CreateSecret :one
INSERT INTO secrets (user_id, name, signing_key) VALUES ($1, $2, $3) RETURNING id;

-- name: RenameSecret :execrows
UPDATE secrets SET name = $1 WHERE id = $2;

-- name: DeleteSecret :execrows
DELETE FROM secrets WHERE id = $1;

-- name: DeleteExpiredSecrets :execrows
DELETE FROM secrets WHERE expires_at <= $1;
