package main_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

func assertNameTaken(t *testing.T, r testkit.Response) {
	t.Helper()
	testkit.AssertFail(t, r, http.StatusConflict, 110004, "user name already exists")
}

func TestUserNamesAreUniqueIgnoringCase(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, base := startHTTP(t, nil, d.args(dsn)...)
		ada, bob := createUser(t, base, "ada"), createUser(t, base, "bob")

		for _, name := range []string{"ada", "ADA"} {
			assertNameTaken(t, request(t, http.MethodPost, base+"/users", `{"name": "`+name+`", "password": "correct horse"}`))
			assertNameTaken(t, request(t, http.MethodPut, base+"/users/"+bob.ID, `{"name": "`+name+`"}`))
		}
		testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name": "ada"}`), nil)

		assert.Equal(t, "2", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
		assert.Equal(t, "2", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"), "no secret of a user not created")
		assert.Equal(t, "bob", d.query(t, dsn, "SELECT name FROM users WHERE id = "+bob.ID))
	})
}

func TestOfUsersCreatedAtOnceWithOneNameOneIs(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, base := startHTTP(t, nil, d.args(dsn)...)
		const n = 8
		answers := make(chan testkit.Response, n)
		for range n {
			go func() { answers <- request(t, http.MethodPost, base+"/users", `{"name": "ada"}`) }()
		}

		created := 0
		for range n {
			if r := <-answers; r.Status == http.StatusOK {
				created++
			} else {
				assertNameTaken(t, r)
			}
		}
		assert.Equal(t, 1, created)
		assert.Equal(t, "1", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
	})
}

func TestMigrationRefusesNamesThatRepeatUntilTheyAreResolved(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("../../README.md")
	require.NoError(t, err)
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		drop := map[string]string{"mysql": "DROP INDEX uq_users_name ON users", "postgres": "DROP INDEX uq_users_name"}[d.name]
		d.exec(t, dsn, drop, "DELETE FROM goose_db_version WHERE version_id = 7", // as before the migration
			"INSERT INTO users (name) VALUES ('ada'), ('Ada'), ('bob')")
		// The query the README gives to find them.
		_, repeated, _ := strings.Cut(string(readme), map[string]string{"mysql": "-- MySQL\n", "postgres": "-- PostgreSQL\n"}[d.name])
		repeated, _, _ = strings.Cut(repeated, ";")
		repeated = "SELECT COUNT(*) FROM (" + repeated + ") AS r"
		require.Equal(t, "1", d.query(t, dsn, repeated))
		migrate := append([]string{"migrate"}, d.args(dsn)...)

		r := run(t, nil, migrate...)

		assert.NotEqual(t, 0, r.code)
		assert.Contains(t, r.stderr, "uq_users_name")
		assert.Equal(t, "3", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
		assert.Equal(t, "6", d.query(t, dsn, "SELECT MAX(version_id) FROM goose_db_version"))

		d.exec(t, dsn, "UPDATE users SET name = 'ada 2' WHERE id = 2")
		require.Equal(t, "0", d.query(t, dsn, repeated))
		r = run(t, nil, migrate...)
		require.Equal(t, 0, r.code, r.stderr)
	})
}
