package main_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

type secret struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

func TestSecretsAreKeptInTheDatabase(t *testing.T) {
	t.Parallel()
	forEachDriver(t, testSecretsAreKeptInTheDatabase)
}

func testSecretsAreKeptInTheDatabase(t *testing.T, d *driver) {
	dsn := d.migratedDatabase(t)
	_, base := startHTTP(t, nil, d.args(dsn)...)
	var ada struct{ ID string }
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)
	listed := listSecrets(t, base)
	require.Len(t, listed, 1, "the user's initial secret")
	initial := listed[0]
	assert.Equal(t, secret{ID: initial.ID, UserID: ada.ID, Name: "default"}, initial)

	var ci, renamed, got secret
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/secrets", `{"user_id": "`+ada.ID+`", "name": "ci"}`), &ci)
	testkit.AssertOK(t, request(t, http.MethodPut, base+"/secrets/"+ci.ID, `{"name": "ci deploy"}`), &renamed)
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/secrets/"+ci.ID, ""), &got)

	assert.Equal(t, secret{ID: ci.ID, UserID: ada.ID, Name: "ci"}, ci)
	assert.NotEqual(t, initial.ID, ci.ID)
	assert.Equal(t, secret{ID: ci.ID, UserID: ada.ID, Name: "ci deploy"}, renamed)
	assert.Equal(t, renamed, got)
	assert.Equal(t, []secret{initial, renamed}, listSecrets(t, base), "creation order")
	assert.Equal(t, "ci deploy", d.query(t, dsn, "SELECT name FROM secrets WHERE id = "+ci.ID))

	testkit.AssertOK(t, request(t, http.MethodDelete, base+"/secrets/"+initial.ID, ""), nil)

	assert.Equal(t, []secret{renamed}, listSecrets(t, base))
	assert.Equal(t, "1", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"))

	t.Run("a user's secrets go with the user", func(t *testing.T) {
		testkit.AssertOK(t, request(t, http.MethodDelete, base+"/users/"+ada.ID, ""), nil)

		assert.Empty(t, listSecrets(t, base))
		assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"))
	})
}

// listSecrets lists the secrets, checking the list's fixed shape on the way.
func listSecrets(t *testing.T, base string) []secret {
	t.Helper()
	r := request(t, http.MethodGet, base+"/secrets", "")
	var shape map[string]json.RawMessage
	testkit.AssertOK(t, r, &shape)
	require.ElementsMatch(t, []string{"items", "total"}, keys(shape), r.Raw)
	var list struct {
		Items []secret `json:"items"`
		Total int      `json:"total"`
	}
	require.NoError(t, json.Unmarshal(r.Body.Data, &list))
	require.NotNil(t, list.Items, "an empty list is [], not null: %s", r.Raw)
	require.Equal(t, len(list.Items), list.Total)
	return list.Items
}

func keys(m map[string]json.RawMessage) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

func TestSecretsListIsEmptyAtFirst(t *testing.T) {
	t.Parallel()
	_, base := startHTTP(t, nil)

	assert.Empty(t, listSecrets(t, base))
}

func TestMissingSecretsAnswerNotFound(t *testing.T) {
	t.Parallel()
	_, base := startHTTP(t, nil)

	for _, r := range []testkit.Response{
		request(t, http.MethodGet, base+"/secrets/42", ""),
		request(t, http.MethodPut, base+"/secrets/42", `{"name": "x"}`),
		request(t, http.MethodDelete, base+"/secrets/42", ""),
		request(t, http.MethodGet, base+"/secrets/abc", ""),
	} {
		testkit.AssertFail(t, r, http.StatusNotFound, 110002, "secret not found")
	}
	testkit.AssertFail(t, request(t, http.MethodPost, base+"/secrets", `{"user_id": "42", "name": "x"}`), http.StatusNotFound, 110001, "user not found")
	testkit.AssertFail(t, request(t, http.MethodPost, base+"/secrets", `{"name": "x"}`), http.StatusBadRequest, 100002, "invalid request parameters")
}

// exec runs statements on the database dsn names.
func (d *driver) exec(t *testing.T, dsn string, stmts ...string) {
	t.Helper()
	conn, err := sql.Open(d.sqlDriver, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	for _, stmt := range stmts {
		_, err = conn.ExecContext(context.Background(), stmt)
		require.NoError(t, err, stmt)
	}
}

// secretTriggers holds, for each driver, the statements that make every
// insert into secrets fail ("refuse") or take a second ("slow"), and those
// that undo it.
var secretTriggers = map[string]struct{ refuse, unrefuse, slow []string }{
	"mysql": {
		refuse: []string{"CREATE TRIGGER refuse_secrets BEFORE INSERT ON secrets FOR EACH ROW " +
			"SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'secrets refused'"},
		unrefuse: []string{"DROP TRIGGER refuse_secrets"},
		slow:     []string{"CREATE TRIGGER slow_secrets BEFORE INSERT ON secrets FOR EACH ROW SET @slept = SLEEP(1)"},
	},
	"postgres": {
		refuse: []string{
			"CREATE FUNCTION refuse_secrets() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'secrets refused'; END $$ LANGUAGE plpgsql",
			"CREATE TRIGGER refuse_secrets BEFORE INSERT ON secrets FOR EACH ROW EXECUTE FUNCTION refuse_secrets()",
		},
		unrefuse: []string{"DROP TRIGGER refuse_secrets ON secrets"},
		slow: []string{
			"CREATE FUNCTION slow_secrets() RETURNS trigger AS $$ BEGIN PERFORM pg_sleep(1); RETURN NEW; END $$ LANGUAGE plpgsql",
			"CREATE TRIGGER slow_secrets BEFORE INSERT ON secrets FOR EACH ROW EXECUTE FUNCTION slow_secrets()",
		},
	},
}

func TestAUserAndItsInitialSecretAreCreatedTogetherOrNotAtAll(t *testing.T) {
	t.Parallel()
	forEachDriver(t, testAUserAndItsInitialSecretAreCreatedTogetherOrNotAtAll)
}

func testAUserAndItsInitialSecretAreCreatedTogetherOrNotAtAll(t *testing.T, d *driver) {
	dsn := d.migratedDatabase(t)
	s, base := startHTTP(t, nil, d.args(dsn)...)
	// The second step, inserting the initial secret, fails in the database.
	d.exec(t, dsn, secretTriggers[d.name].refuse...)

	r := request(t, http.MethodPost, base+"/users", `{"name": "ada"}`)

	testkit.AssertFail(t, r, http.StatusInternalServerError, 100005, "database error")
	assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM users"), "the user's insert was rolled back")
	assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"))
	var logged string
	for _, l := range requestLogs(t, s, r.Body.TraceID, "request failed") {
		logged += l.raw
	}
	assert.Contains(t, logged, "secrets refused", "the cause goes to the log")

	d.exec(t, dsn, secretTriggers[d.name].unrefuse...)
	var bob struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "bob"}`), &bob)
	assert.Equal(t, "1", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
	assert.Equal(t, bob.ID, d.query(t, dsn, "SELECT user_id FROM secrets"))
}

func TestAUserCreationCutByTheRequestDeadlineAnswersTimeoutAndKeepsNothing(t *testing.T) {
	t.Parallel()
	forEachDriver(t, testAUserCreationCutByTheRequestDeadlineAnswersTimeoutAndKeepsNothing)
}

func testAUserCreationCutByTheRequestDeadlineAnswersTimeoutAndKeepsNothing(t *testing.T, d *driver) {
	dsn := d.migratedDatabase(t)
	_, base := startHTTP(t, nil, append(d.args(dsn), "--middleware.enabled=timeout", "--middleware.timeout.duration=200ms")...)
	// The user's insert goes through; the initial secret's outlasts the
	// request's deadline.
	d.exec(t, dsn, secretTriggers[d.name].slow...)

	r := request(t, http.MethodPost, base+"/users", `{"name": "ada"}`)

	testkit.AssertFail(t, r, http.StatusGatewayTimeout, 100008, "request timed out")
	assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
	assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM secrets"))
}
