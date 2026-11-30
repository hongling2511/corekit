package main

import (
	"context"
)

// The service layer knows nothing of HTTP or of the database: it takes a
// context.Context and plain structs, and reaches users through userStore,
// which newUserService is given.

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
	store userStore
}

func newUserService(store userStore) *userService { return &userService{store: store} }

// List returns every user in creation order.
func (s *userService) List(ctx context.Context) ([]User, error) { return s.store.List(ctx) }

// Get returns the user with id, or ErrUserNotFound.
func (s *userService) Get(ctx context.Context, id string) (User, error) { return s.store.Get(ctx, id) }

// Create adds a user and returns it with its new ID.
func (s *userService) Create(ctx context.Context, in CreateUser) (User, error) {
	return s.store.Create(ctx, in.Name)
}

// Update renames the user with id and returns it, or ErrUserNotFound.
func (s *userService) Update(ctx context.Context, id string, in UpdateUser) (User, error) {
	u := User{ID: id, Name: in.Name}
	if err := s.store.Update(ctx, u); err != nil {
		return User{}, err
	}
	return u, nil
}

// Delete removes the user with id, or returns ErrUserNotFound.
func (s *userService) Delete(ctx context.Context, id string) error { return s.store.Delete(ctx, id) }
