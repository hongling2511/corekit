package main

import (
	"context"
	"errors"
	"time"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
)

// Secret is a sample resource that belongs to a user: an API key, whose
// ID and Key sign requests made as the user (the auth strategy hmac). Key
// is set only on the secret Create returns: it is shown once.
type Secret struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Key    string `json:"key,omitempty"` // only in the answer to the secret's creation
} //	@name	Secret

// CreateSecret is the input to secretService.Create.
type CreateSecret struct {
	UserID string
	Name   string
}

// RenameSecret is the input to secretService.Rename.
type RenameSecret struct {
	Name string
}

// secretService manages secrets. Where one call takes several store calls,
// it runs them in one transaction. Its userStore reads the database, not a
// cache, so the check that a secret's user exists is made in that
// transaction.
type secretService struct {
	tx      transactor
	users   userStore
	secrets secretStore
}

func newSecretService(tx transactor, users userStore, secrets secretStore) *secretService {
	return &secretService{tx: tx, users: users, secrets: secrets}
}

// List returns up to limit secrets in creation order, after the first
// offset, and how many there are in all.
func (s *secretService) List(ctx context.Context, limit, offset int) ([]Secret, int, error) {
	return s.secrets.List(ctx, limit, offset)
}

// Get returns the secret with id, or ErrSecretNotFound.
func (s *secretService) Get(ctx context.Context, id string) (Secret, error) {
	return s.secrets.Get(ctx, id)
}

// Create adds a secret to a user and returns it with its new ID and key,
// or returns ErrUserNotFound. A secret signs requests as its user, so an
// authenticated caller may create one only for themselves:
// errx.ErrPermissionDenied for anyone else, before anything is stored.
// Without authentication (no identity in ctx) the whole API is open, and
// so is this.
func (s *secretService) Create(ctx context.Context, in CreateSecret) (Secret, error) {
	if id, ok := auth.IdentityFrom(ctx); ok && id.UserID != in.UserID {
		return Secret{}, errx.ErrPermissionDenied.Wrap(nil, "a secret for another user")
	}
	var created Secret
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		if _, err := s.users.Get(ctx, in.UserID); err != nil {
			return err
		}
		var err error
		created, err = s.secrets.Create(ctx, in.UserID, in.Name)
		return err
	})
	if err != nil {
		return Secret{}, err
	}
	return created, nil
}

// Rename renames the secret with id and returns it, or ErrSecretNotFound.
func (s *secretService) Rename(ctx context.Context, id string, in RenameSecret) (Secret, error) {
	var renamed Secret
	err := s.tx.Transaction(ctx, func(ctx context.Context) error {
		if err := s.secrets.Rename(ctx, id, in.Name); err != nil {
			return err
		}
		var err error
		renamed, err = s.secrets.Get(ctx, id)
		return err
	})
	if err != nil {
		return Secret{}, err
	}
	return renamed, nil
}

// Delete removes the secret with id, or returns ErrSecretNotFound.
func (s *secretService) Delete(ctx context.Context, id string) error {
	return s.secrets.Delete(ctx, id)
}

// signingKeys finds the keys secrets sign requests with.
type signingKeys interface {
	// SigningKey returns the user and signing key of the secret with id,
	// or ErrSecretNotFound when there is none, it has expired by now or it
	// has no key.
	SigningKey(ctx context.Context, id string, now time.Time) (userID, key string, err error)
}

// apiKeys returns the auth.APIKeyLookup over keys: a secret that cannot
// sign is errx.ErrUnauthenticated, without saying why.
func apiKeys(keys signingKeys) auth.APIKeyLookup {
	return func(ctx context.Context, keyID string) (auth.APIKey, error) {
		userID, key, err := keys.SigningKey(ctx, keyID, time.Now())
		if errors.Is(err, ErrSecretNotFound) {
			return auth.APIKey{}, errx.ErrUnauthenticated.Wrap(nil, "unknown API key")
		}
		if err != nil {
			return auth.APIKey{}, err
		}
		return auth.APIKey{UserID: userID, Secret: []byte(key)}, nil
	}
}
