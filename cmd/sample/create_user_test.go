package main_test

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

// createUserArgs are the arguments that create the user named name.
func createUserArgs(d *driver, dsn, name string) []string {
	return append([]string{"create-user", "--name=" + name, "--log.level=debug"}, d.args(dsn)...)
}

// createdID returns the ID the create-user run logged.
func createdID(t *testing.T, stdout string) string {
	t.Helper()
	for line := range strings.Lines(stdout) {
		var l struct{ Msg, ID string }
		require.NoError(t, json.Unmarshal([]byte(line), &l), line)
		if l.Msg == "user created" {
			require.NotEmpty(t, l.ID)
			return l.ID
		}
	}
	t.Fatalf("no user created: %s", stdout)
	return ""
}

func TestCreateUserMakesAFirstUserWhoCanLogIn(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, base := startHTTPOn(t, dsn, nil, append(d.args(dsn), authArgs...)...)

		r := run(t, []string{"SAMPLE_USER_PASSWORD=correct horse"}, createUserArgs(d, dsn, "ada")...)

		require.Equal(t, 0, r.code, r.stderr)
		assert.NotContains(t, r.stdout+r.stderr, "correct horse")
		tok := login(t, base, createdID(t, r.stdout), "correct horse")
		var me user
		require.True(t, testkit.AssertOK(t, request(t, http.MethodGet, base+"/me", "", bearer(tok)...), &me))
		assert.Equal(t, "ada", me.Name)
	})
}

func TestCreateUserReadsThePasswordFromStandardInput(t *testing.T) {
	t.Parallel()
	dsn := migratedDatabase(t)
	_, base := startHTTPOn(t, dsn, nil, authArgs...)
	for name, stdin := range map[string]string{"bare": "battery staple", "lf": "battery staple\n", "crlf": "battery staple\r\n"} {
		cmd := exec.CommandContext(t.Context(), sampleBinary(t), createUserArgs(mysqlDriver, dsn, name)...)
		cmd.Env = []string{} // no password there
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		require.NoError(t, err, name)

		assert.NotContains(t, string(out), "battery staple")
		login(t, base, createdID(t, string(out)), "battery staple")
	}
}

func TestCreateUserFailsWithAReasonAndCreatesNothing(t *testing.T) {
	t.Parallel()
	dsn := migratedDatabase(t)
	_, base := startHTTPOn(t, dsn, nil)
	createUserWithPassword(t, base, "taken", "old password")
	const good = "correct horse"

	for name, tt := range map[string]struct{ user, password, want string }{
		"name taken":             {"taken", good, "user name already exists"},
		"name taken in capitals": {"Taken", good, "user name already exists"},
		"no name":                {"", good, "the user name is empty"},
		"name too long":          {strings.Repeat("é", 256), good, "user name longer than 255 characters"},
		"no password":            {"ada", "", "no password: set SAMPLE_USER_PASSWORD or pipe it to standard input"},
		"password too long":      {"ada", strings.Repeat("x", 73), "password longer than 72 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			r := run(t, []string{"SAMPLE_USER_PASSWORD=" + tt.password}, createUserArgs(mysqlDriver, dsn, tt.user)...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			if tt.password != "" {
				assert.NotContains(t, r.stdout+r.stderr, tt.password)
			}
		})
	}
	var users struct {
		Items []user `json:"items"`
	}
	require.True(t, testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", ""), &users))
	assert.Len(t, users.Items, 1, "only the user there before")
}

func TestCreateUserFailsWithoutAMigratedDatabase(t *testing.T) {
	t.Parallel()
	r := run(t, []string{"SAMPLE_USER_PASSWORD=correct horse"}, createUserArgs(mysqlDriver, mysqlDriver.newDatabase(t), "ada")...)

	assert.NotEqual(t, 0, r.code)
	assert.NotEmpty(t, r.stderr)
	assert.NotContains(t, r.stdout, "user created")
}

func TestHTTPRefusesAnInvalidNameOrPassword(t *testing.T) {
	t.Parallel()
	_, base := startHTTP(t, nil)
	for name, body := range map[string]string{
		"empty name":        `{"name": ""}`,
		"name too long":     `{"name": "` + strings.Repeat("é", 256) + `"}`,
		"password too long": `{"name": "ada", "password": "` + strings.Repeat("x", 73) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			testkit.AssertFail(t, request(t, http.MethodPost, base+"/users", body), http.StatusBadRequest, 100002, "invalid request parameters")
		})
	}
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "`+strings.Repeat("é", 255)+`"}`), nil)
}
