-- name: ListUsers :many
SELECT id, name FROM users ORDER BY id LIMIT ? OFFSET ?;

-- name: CountUsers :one
SELECT COUNT(*) FROM users;

-- name: GetUser :one
SELECT id, name FROM users WHERE id = ?;

-- name: CreateUser :execlastid
INSERT INTO users (name) VALUES (?);

-- name: UpdateUserName :execrows
UPDATE users SET name = ? WHERE id = ?;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = ?;

-- name: GetUserPasswordHash :one
SELECT password_hash FROM users WHERE id = ?;

-- name: SetUserPasswordHash :execrows
UPDATE users SET password_hash = ? WHERE id = ?;
