package main

import "context"

// secretStore persists secrets. Like userStore it belongs to the sample:
// secretDBStore implements it over MySQL, fakeSecretStore (in the tests)
// in memory. A user's secrets go with the user.
type secretStore interface {
	// List returns every secret in creation order.
	List(ctx context.Context) ([]Secret, error)
	// Get returns the secret with id, or ErrSecretNotFound.
	Get(ctx context.Context, id string) (Secret, error)
	// Create adds a secret named name to the user with userID and returns
	// it with its new ID, or returns ErrUserNotFound.
	Create(ctx context.Context, userID, name string) (Secret, error)
	// Rename renames the secret with id, or returns ErrSecretNotFound.
	Rename(ctx context.Context, id, name string) error
	// Delete removes the secret with id, or returns ErrSecretNotFound.
	Delete(ctx context.Context, id string) error
}
