package main

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// fakeUserStore is the userStore in memory, for the service's unit tests.
// It behaves like userDBStore: creation order, sequential IDs,
// ErrUserNotFound for an ID it does not hold, ErrUserNameTaken for a name it
// holds, ignoring case.
type fakeUserStore struct {
	mu     sync.Mutex
	users  []User
	hashes map[string]string // password hashes by user ID; it is also the credentialStore
	nextID int
}

func newFakeUserStore() *fakeUserStore { return &fakeUserStore{nextID: 1, hashes: map[string]string{}} }

func (s *fakeUserStore) List(ctx context.Context, limit, offset int) ([]User, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fakePage(s.users, limit, offset), len(s.users), nil
}

func (s *fakeUserStore) Get(ctx context.Context, id string) (User, error) {
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return User{}, ErrUserNotFound.Wrap(nil, "user "+id)
	}
	return s.users[i], nil
}

func (s *fakeUserStore) Create(ctx context.Context, name string) (User, error) {
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken(name, "") {
		return User{}, ErrUserNameTaken.Wrap(nil, "create user")
	}
	u := User{ID: strconv.Itoa(s.nextID), Name: name}
	s.nextID++
	s.users = append(s.users, u)
	return u, nil
}

func (s *fakeUserStore) Update(ctx context.Context, u User) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(u.ID)
	if i < 0 {
		return ErrUserNotFound.Wrap(nil, "user "+u.ID)
	}
	if s.taken(u.Name, u.ID) {
		return ErrUserNameTaken.Wrap(nil, "update user "+u.ID)
	}
	s.users[i] = u
	return nil
}

func (s *fakeUserStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrUserNotFound.Wrap(nil, "user "+id)
	}
	s.users = slices.Delete(s.users, i, i+1)
	return nil
}

// taken reports whether a user other than the one with id has name, ignoring case.
func (s *fakeUserStore) taken(name, id string) bool {
	return slices.ContainsFunc(s.users, func(u User) bool {
		return u.ID != id && strings.EqualFold(u.Name, name)
	})
}

func (s *fakeUserStore) index(id string) int {
	return slices.IndexFunc(s.users, func(u User) bool { return u.ID == id })
}

func (s *fakeUserStore) SetPasswordHash(ctx context.Context, userID, hash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index(userID) < 0 {
		return ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	s.hashes[userID] = hash
	return nil
}

func (s *fakeUserStore) PasswordHash(ctx context.Context, userID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index(userID) < 0 {
		return "", ErrUserNotFound.Wrap(nil, "user "+userID)
	}
	return s.hashes[userID], nil
}

// fakePage returns a copy of up to limit items, after the first offset.
func fakePage[T any](items []T, limit, offset int) []T {
	items = items[min(offset, len(items)):]
	return slices.Clone(items[:min(limit, len(items))])
}
