package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/hongling2511/corekit/auth"
	"github.com/hongling2511/corekit/errx"
)

// The service's unit tests run on the in-memory fake store: no database.

// newFakeUserService returns the service over a fake user store, which is
// also its credential store, and secrets.
func newFakeUserService(secrets secretStore) *userService {
	users := newFakeUserStore()
	return newUserService(noTx{}, users, users, secrets)
}

func TestServiceCreatesListsAndGetsUsers(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())
	ctx := context.Background()

	ada, err := svc.Create(ctx, CreateUser{Name: "ada"})
	require.NoError(t, err)
	bob, err := svc.Create(ctx, CreateUser{Name: "bob"})
	require.NoError(t, err)

	assert.NotEqual(t, ada.ID, bob.ID)
	got, err := svc.Get(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, ada, got)
	users, _, err := svc.List(ctx, 20, 0)
	require.NoError(t, err)
	assert.Equal(t, []User{ada, bob}, users, "creation order")
}

func TestServiceUpdatesAUser(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())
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
	svc := newFakeUserService(newFakeSecretStore())
	ctx := context.Background()
	ada, err := svc.Create(ctx, CreateUser{Name: "ada"})
	require.NoError(t, err)

	require.NoError(t, svc.Delete(ctx, ada.ID))

	_, err = svc.Get(ctx, ada.ID)
	assert.ErrorIs(t, err, ErrUserNotFound)
	users, _, err := svc.List(ctx, 20, 0)
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestServiceReportsAMissingUserAsNotFound(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())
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
	store.EXPECT().List(gomock.Any(), 20, 0).Return(nil, 0, cause)

	_, _, err := newUserService(noTx{}, store, nil, newFakeSecretStore()).List(context.Background(), 20, 0)

	assert.Equal(t, errx.ErrDatabase, errx.Translate(err))
}

func TestServiceCreatesAUserWithItsInitialSecret(t *testing.T) {
	secrets := newFakeSecretStore()
	ctx := context.Background()

	ada, err := newFakeUserService(secrets).Create(ctx, CreateUser{Name: "ada"})

	require.NoError(t, err)
	got, _, err := secrets.List(ctx, 20, 0)
	require.NoError(t, err)
	assert.Equal(t, []Secret{{ID: "1", UserID: ada.ID, Name: "default"}}, got)
}

func TestServiceChecksPasswordsAndKnowsTheCurrentUser(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())
	ctx := context.Background()
	ada, err := svc.Create(ctx, CreateUser{Name: "ada", Password: "correct horse"})
	require.NoError(t, err)
	bob, err := svc.Create(ctx, CreateUser{Name: "bob"})
	require.NoError(t, err)

	id, err := svc.CheckPassword(ctx, ada.ID, "correct horse")
	require.NoError(t, err)
	assert.Equal(t, auth.Identity{UserID: ada.ID}, id)
	for _, tt := range [][2]string{{ada.ID, "wrong"}, {bob.ID, ""}, {"42", "correct horse"}} {
		_, err := svc.CheckPassword(ctx, tt[0], tt[1])
		assert.ErrorIs(t, err, errx.ErrUnauthenticated, tt)
	}

	me, err := svc.Me(auth.WithIdentity(ctx, id))
	require.NoError(t, err)
	assert.Equal(t, ada, me)
	_, err = svc.Me(ctx)
	assert.ErrorIs(t, err, errx.ErrUnauthenticated, "no identity")
}

func TestServiceRejectsPasswordsBcryptCannotTake(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())

	_, err := svc.Create(context.Background(), CreateUser{Name: "ada", Password: strings.Repeat("é", 37)}) // 74 bytes

	assert.Equal(t, errx.ErrBind, errx.Translate(err))
}

func TestServiceCredentialStampFollowsThePassword(t *testing.T) {
	svc := newFakeUserService(newFakeSecretStore())
	ctx := context.Background()
	ada, err := svc.Create(ctx, CreateUser{Name: "ada", Password: "correct horse"})
	require.NoError(t, err)
	bob, err := svc.Create(ctx, CreateUser{Name: "bob"})
	require.NoError(t, err)

	_, atLogin, err := svc.Login(ctx, ada.ID, "correct horse")
	require.NoError(t, err)
	now, err := svc.CredentialStamp(ctx, ada.ID)
	require.NoError(t, err)
	assert.Equal(t, atLogin, now, "unchanged while the password is")

	require.NoError(t, svc.credentials.SetPasswordHash(ctx, ada.ID, dummyPasswordHash))
	now, err = svc.CredentialStamp(ctx, ada.ID)
	require.NoError(t, err)
	assert.NotEqual(t, atLogin, now, "changed with the password")

	for _, id := range []string{bob.ID, "42"} {
		_, err := svc.CredentialStamp(ctx, id)
		assert.ErrorIs(t, err, errx.ErrUnauthenticated, "no password, or no such user")
	}
}
