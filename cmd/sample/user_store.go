package main

import (
	"context"
	"embed"
)

// migrationFiles holds the database migrations, embedded in the binary;
// `sample migrate` applies them.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// userStore persists users. It belongs to the sample, not to the library:
// the service depends on this interface, userDBStore implements it over
// MySQL and fakeUserStore (in the tests) in memory.
//
//go:generate go tool mockgen -source=user_store.go -destination=user_store_mock_test.go -package=main
type userStore interface {
	// List returns every user in creation order.
	List(ctx context.Context) ([]User, error)
	// Get returns the user with id, or ErrUserNotFound.
	Get(ctx context.Context, id string) (User, error)
	// Create adds a user named name and returns it with its new ID.
	Create(ctx context.Context, name string) (User, error)
	// Update renames the user with u.ID, or returns ErrUserNotFound.
	Update(ctx context.Context, u User) error
	// Delete removes the user with id, or returns ErrUserNotFound.
	Delete(ctx context.Context, id string) error
}
