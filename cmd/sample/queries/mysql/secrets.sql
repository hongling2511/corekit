-- name: ListSecrets :many
SELECT id, user_id, name FROM secrets ORDER BY id LIMIT ? OFFSET ?;

-- name: CountSecrets :one
SELECT COUNT(*) FROM secrets;

-- name: GetSecret :one
SELECT id, user_id, name FROM secrets WHERE id = ?;

-- name: GetSigningKey :one
SELECT user_id, signing_key FROM secrets
WHERE id = ? AND signing_key <> '' AND (expires_at IS NULL OR expires_at > ?);

-- name: CreateSecret :execlastid
INSERT INTO secrets (user_id, name, signing_key) VALUES (?, ?, ?);

-- name: RenameSecret :execrows
UPDATE secrets SET name = ? WHERE id = ?;

-- name: DeleteSecret :execrows
DELETE FROM secrets WHERE id = ?;

-- name: DeleteExpiredSecrets :execrows
DELETE FROM secrets WHERE expires_at <= ?;
