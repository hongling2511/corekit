package main

import (
	"context"
	"errors"

	"golang.org/x/crypto/bcrypt"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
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
	Name     string
	Password string // optional; a user without one cannot log in
}

// UpdateUser is the input to userService.Update.
type UpdateUser struct {
	Name string
}

type userService struct {
	tx          transactor
	store       userStore
	credentials credentialStore
	secrets     secretStore
}

func newUserService(tx transactor, store userStore, credentials credentialStore, secrets secretStore) *userService {
	return &userService{tx: tx, store: store, credentials: credentials, secrets: secrets}
}

// List returns every user in creation order.
func (s *userService) List(ctx context.Context) ([]User, error) { return s.store.List(ctx) }

// Get returns the user with id, or ErrUserNotFound.
func (s *userService) Get(ctx context.Context, id string) (User, error) { return s.store.Get(ctx, id) }

// Create adds a user with its password, kept only as a bcrypt hash, and
// its initial secret, and returns the user with its new ID. All are
// created in one transaction: when any fails, none is kept.
func (s *userService) Create(ctx context.Context, in CreateUser) (User, error) {
	var hash []byte
	if in.Password != "" {
		var err error
		if hash, err = bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost); err != nil {
			return User{}, errx.ErrBind.Wrap(err, "hash password")
		}
	}
	var created User
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		var err error
		if created, err = s.store.Create(ctx, in.Name); err != nil {
			return err
		}
		if hash != nil {
			if err = s.credentials.SetPasswordHash(ctx, created.ID, string(hash)); err != nil {
				return err
			}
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

// CheckPassword returns the identity of the user with id when password is
// theirs. An unknown user, one without a password and a wrong password are
// all errx.ErrUnauthenticated, so callers cannot tell which.
func (s *userService) CheckPassword(ctx context.Context, id, password string) (auth.Identity, error) {
	hash, err := s.credentials.PasswordHash(ctx, id)
	switch {
	case errors.Is(err, ErrUserNotFound):
		return auth.Identity{}, errx.ErrUnauthenticated.Wrap(err, "check password")
	case err != nil:
		return auth.Identity{}, err
	case hash == "":
		return auth.Identity{}, errx.ErrUnauthenticated.Wrap(nil, "user "+id+" has no password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return auth.Identity{}, errx.ErrUnauthenticated.Wrap(err, "check password of user "+id)
	}
	return auth.Identity{UserID: id}, nil
}

// Me returns the user the request comes from: the identity in ctx, put
// there by authentication.
func (s *userService) Me(ctx context.Context) (User, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return User{}, errx.ErrUnauthenticated.Wrap(nil, "no identity in the context")
	}
	return s.store.Get(ctx, id.UserID)
}
