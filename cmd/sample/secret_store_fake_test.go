package main

import (
	"context"
	"slices"
	"strconv"
	"sync"
)

// fakeSecretStore is the secretStore in memory, for the services' unit
// tests. It behaves like secretDBStore: creation order, sequential IDs,
// ErrSecretNotFound for an ID it does not hold.
type fakeSecretStore struct {
	mu      sync.Mutex
	secrets []Secret
	nextID  int
}

func newFakeSecretStore() *fakeSecretStore { return &fakeSecretStore{nextID: 1} }

func (s *fakeSecretStore) List(ctx context.Context, limit, offset int) ([]Secret, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fakePage(s.secrets, limit, offset), len(s.secrets), nil
}

func (s *fakeSecretStore) Get(ctx context.Context, id string) (Secret, error) {
	if err := ctx.Err(); err != nil {
		return Secret{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Secret{}, ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	return s.secrets[i], nil
}

func (s *fakeSecretStore) Create(ctx context.Context, userID, name string) (Secret, error) {
	if err := ctx.Err(); err != nil {
		return Secret{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := Secret{ID: strconv.Itoa(s.nextID), UserID: userID, Name: name}
	s.nextID++
	s.secrets = append(s.secrets, sec)
	return sec, nil
}

func (s *fakeSecretStore) Rename(ctx context.Context, id, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	s.secrets[i].Name = name
	return nil
}

func (s *fakeSecretStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrSecretNotFound.Wrap(nil, "secret "+id)
	}
	s.secrets = slices.Delete(s.secrets, i, i+1)
	return nil
}

func (s *fakeSecretStore) index(id string) int {
	return slices.IndexFunc(s.secrets, func(sec Secret) bool { return sec.ID == id })
}

// noTx is the transactor of the unit tests: it runs fn on the context it
// is given. The fakes have no transactions; rolling back is tested against
// MySQL.
type noTx struct{}

func (noTx) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
