-- +goose Up
-- No two users have one name, ignoring case. The column's own collation
-- ignores accents too, which would refuse José beside Jose, so the index is
-- on the lower-case name compared byte by byte, as PostgreSQL's is.
-- Changes nothing and fails where names repeat already: see "Unique user
-- names" in the README.
CREATE UNIQUE INDEX uq_users_name ON users ((LOWER(name) COLLATE utf8mb4_0900_bin));

-- +goose Down
DROP INDEX uq_users_name ON users;
