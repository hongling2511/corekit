-- name: ListUsers :many
SELECT id, name FROM users ORDER BY id LIMIT $1 OFFSET $2;

-- name: CountUsers :one
SELECT COUNT(*) FROM users;

-- name: GetUser :one
SELECT id, name FROM users WHERE id = $1;

-- name: CreateUser :one
INSERT INTO users (name) VALUES ($1) RETURNING id;

-- name: UpdateUserName :execrows
UPDATE users SET name = $1 WHERE id = $2;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = $1;

-- name: GetUserPasswordHash :one
SELECT password_hash FROM users WHERE id = $1;

-- name: SetUserPasswordHash :execrows
UPDATE users SET password_hash = $1 WHERE id = $2;
