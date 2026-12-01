package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/errx"
)

// The service's unit tests run on the in-memory fake stores: no database.

func TestSecretServiceManagesAUsersSecrets(t *testing.T) {
	users := newFakeUserStore()
	svc := newSecretService(noTx{}, users, newFakeSecretStore())
	ctx := context.Background()
	ada, err := users.Create(ctx, "ada")
	require.NoError(t, err)

	ci, err := svc.Create(ctx, CreateSecret{UserID: ada.ID, Name: "ci"})
	require.NoError(t, err)
	renamed, err := svc.Rename(ctx, ci.ID, RenameSecret{Name: "ci deploy"})
	require.NoError(t, err)

	assert.Equal(t, Secret{ID: ci.ID, UserID: ada.ID, Name: "ci deploy"}, renamed)
	listed, err := svc.List(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Secret{renamed}, listed)
	require.NoError(t, svc.Delete(ctx, ci.ID))
	_, err = svc.Get(ctx, ci.ID)
	assert.ErrorIs(t, err, ErrSecretNotFound)
}

func TestSecretServiceRefusesASecretForAMissingUser(t *testing.T) {
	secrets := newFakeSecretStore()
	ctx := context.Background()

	_, err := newSecretService(noTx{}, newFakeUserStore(), secrets).Create(ctx, CreateSecret{UserID: "42", Name: "ci"})

	assert.Equal(t, ErrUserNotFound, errx.Translate(err))
	got, err := secrets.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
}
