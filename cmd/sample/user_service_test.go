package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/hongling2511/corekit/errx"
)

// The service's unit tests run on the in-memory fake store: no database.

func TestServiceCreatesListsAndGetsUsers(t *testing.T) {
	svc := newUserService(noTx{}, newFakeUserStore(), nil, newFakeSecretStore())
	ctx := context.Background()

	ada, err := svc.Create(ctx, CreateUser{Name: "ada"})
	require.NoError(t, err)
	bob, err := svc.Create(ctx, CreateUser{Name: "bob"})
	require.NoError(t, err)

	assert.NotEqual(t, ada.ID, bob.ID)
	got, err := svc.Get(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, ada, got)
	users, err := svc.List(ctx)
	require.NoError(t, err)
	assert.Equal(t, []User{ada, bob}, users, "creation order")
}

func TestServiceUpdatesAUser(t *testing.T) {
	svc := newUserService(noTx{}, newFakeUserStore(), nil, newFakeSecretStore())
	ctx := context.Background()
	ada, err := svc.Create(ctx, CreateUser{Name: "ada"})
	require.NoError(t, err)

	updated, err := svc.Update(ctx, ada.ID, UpdateUser{Name: "ada lovelace"})

	require.NoError(t, err)
	assert.Equal(t, User{ID: ada.ID, Name: "ada lovelace"}, updated)
	got, err := svc.Get(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, updated, got)
}

func TestServiceDeletesAUser(t *testing.T) {
	svc := newUserService(noTx{}, newFakeUserStore(), nil, newFakeSecretStore())
	ctx := context.Background()
	ada, err := svc.Create(ctx, CreateUser{Name: "ada"})
	require.NoError(t, err)

	require.NoError(t, svc.Delete(ctx, ada.ID))

	_, err = svc.Get(ctx, ada.ID)
	assert.ErrorIs(t, err, ErrUserNotFound)
	users, err := svc.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestServiceReportsAMissingUserAsNotFound(t *testing.T) {
	svc := newUserService(noTx{}, newFakeUserStore(), nil, newFakeSecretStore())
	ctx := context.Background()

	_, getErr := svc.Get(ctx, "42")
	_, updateErr := svc.Update(ctx, "42", UpdateUser{Name: "x"})
	deleteErr := svc.Delete(ctx, "42")

	for _, err := range []error{getErr, updateErr, deleteErr} {
		assert.Equal(t, ErrUserNotFound, errx.Translate(err))
	}
}

func TestServicePassesAStoreFailureOn(t *testing.T) {
	// A failing database is the one case the fake cannot play: the mock
	// generated from userStore (go generate) stands in.
	store := NewMockuserStore(gomock.NewController(t))
	cause := errx.ErrDatabase.Wrap(errors.New("dial tcp 10.0.0.7:3306: connection refused"), "list users")
	store.EXPECT().List(gomock.Any()).Return(nil, cause)

	_, err := newUserService(noTx{}, store, nil, newFakeSecretStore()).List(context.Background())

	assert.Equal(t, errx.ErrDatabase, errx.Translate(err))
}

func TestServiceCreatesAUserWithItsInitialSecret(t *testing.T) {
	secrets := newFakeSecretStore()
	ctx := context.Background()

	ada, err := newUserService(noTx{}, newFakeUserStore(), nil, secrets).Create(ctx, CreateUser{Name: "ada"})

	require.NoError(t, err)
	got, err := secrets.List(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Secret{{ID: "1", UserID: ada.ID, Name: "default"}}, got)
}
