package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/cmd/sample/sdk"
	"github.com/hongling2511/corekit/testkit"
)

// assertSDKError checks that err is the failure code the service answered.
func assertSDKError(t *testing.T, err error, status, code int, message string) {
	t.Helper()
	var e *sdk.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, status, e.HTTPStatus)
	assert.Equal(t, code, e.Code)
	assert.Equal(t, message, e.Message)
	assert.NotEmpty(t, e.TraceID)
}

func TestSDKManagesUsersAndSecrets(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	root := createUserWithPassword(t, open, "root", "correct horse")
	ctx := t.Context()
	anonymous, err := sdk.New(base)
	require.NoError(t, err)

	_, err = anonymous.ListUsersWithResponse(ctx, nil)
	assertSDKError(t, err, http.StatusUnauthorized, 100003, "unauthenticated")
	_, err = anonymous.LoginWithResponse(ctx, sdk.LoginRequest{UserId: root.ID, Password: "wrong"})
	assertSDKError(t, err, http.StatusUnauthorized, 100003, "unauthenticated")
	tok, err := anonymous.LoginWithResponse(ctx, sdk.LoginRequest{UserId: root.ID, Password: "correct horse"})
	require.NoError(t, err)
	c, err := sdk.New(base, sdk.WithToken(tok.JSON200.Data.Token))
	require.NoError(t, err)
	me, err := c.GetMeWithResponse(ctx)
	require.NoError(t, err)
	assert.Equal(t, sdk.User{Id: root.ID, Name: "root"}, me.JSON200.Data)

	ada, err := c.CreateUserWithResponse(ctx, sdk.CreateUserRequest{Name: "ada"})
	require.NoError(t, err)
	id := ada.JSON200.Data.Id
	renamed, err := c.UpdateUserWithResponse(ctx, id, sdk.UpdateUserRequest{Name: "ada l"})
	require.NoError(t, err)
	assert.Equal(t, sdk.User{Id: id, Name: "ada l"}, renamed.JSON200.Data)
	got, err := c.GetUserWithResponse(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, renamed.JSON200.Data, got.JSON200.Data)
	users, err := c.ListUsersWithResponse(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []sdk.User{me.JSON200.Data, got.JSON200.Data}, users.JSON200.Data.Items)
	assert.Equal(t, 2, users.JSON200.Data.Total)
	page, size := 2, 1
	users, err = c.ListUsersWithResponse(ctx, &sdk.ListUsersParams{Page: &page, PageSize: &size})
	require.NoError(t, err)
	assert.Equal(t, []sdk.User{got.JSON200.Data}, users.JSON200.Data.Items)
	assert.Equal(t, 2, users.JSON200.Data.Total)

	_, err = c.CreateSecretWithResponse(ctx, sdk.CreateSecretRequest{UserId: id, Name: "ci"})
	assertSDKError(t, err, http.StatusForbidden, 100004, "permission denied") // only for oneself
	ci, err := c.CreateSecretWithResponse(ctx, sdk.CreateSecretRequest{UserId: root.ID, Name: "ci"})
	require.NoError(t, err)
	secretID := ci.JSON200.Data.Id
	require.NotNil(t, ci.JSON200.Data.Key)
	_, err = c.RenameSecretWithResponse(ctx, secretID, sdk.RenameSecretRequest{Name: "deploy"})
	require.NoError(t, err)
	secret, err := c.GetSecretWithResponse(ctx, secretID)
	require.NoError(t, err)
	assert.Equal(t, sdk.Secret{Id: secretID, UserId: root.ID, Name: "deploy"}, secret.JSON200.Data)
	secrets, err := c.ListSecretsWithResponse(ctx, nil)
	require.NoError(t, err)
	assert.Contains(t, secrets.JSON200.Data.Items, secret.JSON200.Data)

	_, err = c.DeleteSecretWithResponse(ctx, secretID)
	require.NoError(t, err)
	_, err = c.GetSecretWithResponse(ctx, secretID)
	assertSDKError(t, err, http.StatusNotFound, 110002, "secret not found")
	_, err = c.DeleteUserWithResponse(ctx, id)
	require.NoError(t, err)
	_, err = c.GetUserWithResponse(ctx, id)
	assertSDKError(t, err, http.StatusNotFound, 110001, "user not found")
	_, err = c.CreateUserWithResponse(ctx, sdk.CreateUserRequest{})
	assertSDKError(t, err, http.StatusBadRequest, 100002, "invalid request parameters")
}

// ctl runs the client CLI with env.
func ctl(t *testing.T, env []string, args ...string) testkit.Result {
	t.Helper()
	return testkit.Run(t.Context(), t, binaries.Build(t.Context(), t, "../samplectl"), env, args...)
}

// ctlJSON runs the client CLI, which must succeed, and decodes its output.
func ctlJSON[T any](t *testing.T, env []string, args ...string) T {
	t.Helper()
	r := ctl(t, env, append(args, "--output=json")...)
	require.Equal(t, 0, r.Code, "%v: %s", args, r.Stderr)
	var v T
	require.NoError(t, json.Unmarshal([]byte(r.Stdout), &v), r.Stdout)
	return v
}

func TestClientCLIManagesUsersAndSecrets(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	root := createUserWithPassword(t, open, "root", "correct horse")
	file := filepath.Join(t.TempDir(), "samplectl", "config.json")
	env := []string{"SAMPLECTL_CONFIG=" + file}

	r := ctl(t, append(env, "SAMPLECTL_PASSWORD=correct horse"), "login", root.ID, "--server="+base)
	require.Equal(t, 0, r.Code, r.Stderr)
	info, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the file holds a token")

	// From here on the file alone says where to call and as whom.
	assert.Equal(t, sdk.User{Id: root.ID, Name: "root"}, ctlJSON[sdk.User](t, env, "me"))
	ada := ctlJSON[sdk.User](t, env, "users", "create", "ada")
	assert.Equal(t, sdk.User{Id: ada.Id, Name: "ada l"}, ctlJSON[sdk.User](t, env, "users", "update", ada.Id, "ada l"))
	assert.Equal(t, "ada l", ctlJSON[sdk.User](t, env, "users", "get", ada.Id).Name)
	assert.Len(t, ctlJSON[[]sdk.User](t, env, "users", "list"), 2)
	r = ctl(t, env, "users", "list", "--page=2", "--page-size=1")
	assert.Equal(t, "ID  NAME\n"+ada.Id+"   ada l\n", r.Stdout)
	assert.Equal(t, "page 2: 1 of 2\n", r.Stderr)
	assert.Contains(t, ctl(t, env, "users", "list", "--page-size=101").Stderr, "code 100002")

	ci := ctlJSON[sdk.Secret](t, env, "secrets", "create", root.ID, "ci")
	assert.NotNil(t, ci.Key)
	deploy := sdk.Secret{Id: ci.Id, UserId: root.ID, Name: "deploy"}
	assert.Equal(t, deploy, ctlJSON[sdk.Secret](t, env, "secrets", "update", ci.Id, "deploy"))
	assert.Equal(t, deploy, ctlJSON[sdk.Secret](t, env, "secrets", "get", ci.Id))
	assert.Contains(t, ctlJSON[[]sdk.Secret](t, env, "secrets", "list"), deploy)
	assert.Equal(t, []sdk.Secret{deploy}, ctlJSON[[]sdk.Secret](t, env, "secrets", "list", "--page=3", "--page-size=1"), "after the two default ones")
	r = ctl(t, env, "secrets", "get", ci.Id)
	assert.Equal(t, "ID  USER_ID  NAME\n"+ci.Id+"   "+root.ID+"        deploy\n", r.Stdout)

	require.Equal(t, 0, ctl(t, env, "secrets", "delete", ci.Id).Code)
	r = ctl(t, env, "secrets", "get", ci.Id)
	assert.Equal(t, 1, r.Code)
	assert.Contains(t, r.Stderr, "samplectl: secret not found (code 110002, trace ")
	require.Equal(t, 0, ctl(t, env, "users", "delete", ada.Id).Code)
	assert.Contains(t, ctl(t, env, "users", "get", ada.Id).Stderr, "code 110001")

	grace := ctlJSON[sdk.User](t, append(env, "SAMPLECTL_PASSWORD=battery staple"), "users", "create", "grace", "--with-password")
	login(t, base, grace.Id, "battery staple")
}

func TestClientCLITakesServerAndTokenFromFlagEnvironmentOrFile(t *testing.T) {
	t.Parallel()
	_, open, base := startAuth(t)
	root := createUserWithPassword(t, open, "root", "correct horse")
	tok := login(t, base, root.ID, "correct horse").Token
	file := filepath.Join(t.TempDir(), "config.json")
	write := func(server, token string) {
		b, err := json.Marshal(map[string]string{"server": server, "token": token})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, b, 0o600))
	}
	const nowhere = "http://127.0.0.1:1"

	write(base, tok)
	assert.Equal(t, 0, ctl(t, nil, "me", "--config="+file).Code, "file")
	write(nowhere, "bad")
	env := []string{"SAMPLECTL_SERVER=" + base, "SAMPLECTL_TOKEN=" + tok}
	assert.Equal(t, 0, ctl(t, env, "me", "--config="+file).Code, "the environment wins over the file")
	env = []string{"SAMPLECTL_SERVER=" + nowhere, "SAMPLECTL_TOKEN=bad"}
	assert.Equal(t, 0, ctl(t, env, "me", "--config="+file, "--server="+base, "--token="+tok).Code, "flags win over both")

	write(nowhere, tok)
	r := ctl(t, nil, "me", "--config="+file, "--server="+base)
	assert.Equal(t, 1, r.Code)
	assert.Contains(t, r.Stderr, "code 100003", "the file's token is for the file's server only")
	assert.Contains(t, ctl(t, nil, "me", "--config="+file, "--server=localhost").Stderr, "server: must be a URL")
}
