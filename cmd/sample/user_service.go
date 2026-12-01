package main

import (
	"context"
)

// The service layer knows nothing of HTTP or of the database: it takes a
// context.Context and plain structs, and reaches users and secrets through
// userStore and secretStore. Where one call takes several store calls, it
// runs them in one transaction with its transactor; the stores take that
// transaction from the context, and the handlers know nothing of it.

// transactor runs fn in a transaction, which fn's context carries:
// committed when fn returns nil, rolled back when it returns an error or
// panics. db.TxManager is one.
type transactor interface {
	Transaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// initialSecretName names the secret every new user starts with.
const initialSecretName = "default"

// User is a sample resource.
type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CreateUser is the input to userService.Create.
type CreateUser struct {
	Name string
}

// UpdateUser is the input to userService.Update.
type UpdateUser struct {
	Name string
}

type userService struct {
	tx      transactor
	store   userStore
	secrets secretStore
}

func newUserService(tx transactor, store userStore, secrets secretStore) *userService {
	return &userService{tx: tx, store: store, secrets: secrets}
}

// List returns every user in creation order.
func (s *userService) List(ctx context.Context) ([]User, error) { return s.store.List(ctx) }

// Get returns the user with id, or ErrUserNotFound.
func (s *userService) Get(ctx context.Context, id string) (User, error) { return s.store.Get(ctx, id) }

// Create adds a user with its initial secret and returns the user with
// its new ID. Both are created in one transaction: when either fails,
// neither is kept.
func (s *userService) Create(ctx context.Context, in CreateUser) (User, error) {
	var created User
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		var err error
		if created, err = s.store.Create(ctx, in.Name); err != nil {
			return err
		}
		_, err = s.secrets.Create(ctx, created.ID, initialSecretName)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return created, nil
}

// Update renames the user with id and returns it, or ErrUserNotFound.
func (s *userService) Update(ctx context.Context, id string, in UpdateUser) (User, error) {
	u := User{ID: id, Name: in.Name}
	if err := s.store.Update(ctx, u); err != nil {
		return User{}, err
	}
	return u, nil
}

// Delete removes the user with id, and its secrets, or returns ErrUserNotFound.
func (s *userService) Delete(ctx context.Context, id string) error { return s.store.Delete(ctx, id) }
