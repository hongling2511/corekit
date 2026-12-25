package main

import (
	"context"
	"embed"
	"io/fs"
	"path"
)

// migrationFiles holds the database migrations, embedded in the binary,
// one directory per driver (migrations/mysql, migrations/postgres), each
// with the same versions; `sample migrate` applies those of db.driver.
//
//go:embed migrations/*/*.sql
var migrationFiles embed.FS

// migrations returns the embedded migrations written for driver: the name
// of the database opened, "mysql" or "postgres".
func migrations(driver string) (fs.FS, error) {
	return fs.Sub(migrationFiles, path.Join("migrations", driver))
}

// userStore persists users. It belongs to the sample, not to the library:
// the service depends on this interface, userDBStore implements it over
// the database (MySQL or PostgreSQL) and fakeUserStore (in the tests) in memory.
//
//go:generate go tool mockgen -source=user_store.go -destination=user_store_mock_test.go -package=main
type userStore interface {
	// List returns up to limit users in creation order, after the first
	// offset, and how many there are in all.
	List(ctx context.Context, limit, offset int) (users []User, total int, err error)
	// Get returns the user with id, or ErrUserNotFound.
	Get(ctx context.Context, id string) (User, error)
	// NameTaken reports whether a user is named name, as the database
	// compares names: MySQL by default ignores case.
	NameTaken(ctx context.Context, name string) (bool, error)
	// Create adds a user named name and returns it with its new ID.
	Create(ctx context.Context, name string) (User, error)
	// Update renames the user with u.ID, or returns ErrUserNotFound.
	Update(ctx context.Context, u User) error
	// Delete removes the user with id, or returns ErrUserNotFound.
	Delete(ctx context.Context, id string) error
}

// credentialStore keeps users' password hashes, apart from userStore so
// that no read of a user carries one. userDBStore implements it.
type credentialStore interface {
	// SetPasswordHash stores hash as the password hash of the user with
	// userID, or returns ErrUserNotFound.
	SetPasswordHash(ctx context.Context, userID, hash string) error
	// PasswordHash returns the password hash of the user with userID, ""
	// when it has none, or ErrUserNotFound.
	PasswordHash(ctx context.Context, userID string) (string, error)
}
