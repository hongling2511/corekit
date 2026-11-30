package main_test

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	_ "github.com/go-sql-driver/mysql" // the driver of query
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/testkit"
)

var (
	mysqlOnce   sync.Once
	sharedMySQL *testkit.MySQL // terminated by TestMain
	mysqlErr    error
)

// newDatabase returns the DSN of a fresh, empty database on a MySQL server
// the tests share, started on first use.
func newDatabase(t *testing.T) string {
	t.Helper()
	mysqlOnce.Do(func() { sharedMySQL, mysqlErr = testkit.StartMySQL(context.Background()) })
	require.NoError(t, mysqlErr, "start MySQL (needs Docker)")
	return sharedMySQL.NewDatabase(t.Context(), t)
}

// migratedDatabase returns the DSN of a fresh database that `sample
// migrate` has brought to the latest version.
func migratedDatabase(t *testing.T) string {
	t.Helper()
	dsn := newDatabase(t)
	r := run(t, nil, "migrate", "--db.dsn="+dsn)
	require.Equal(t, 0, r.code, r.stderr)
	return dsn
}

// latestMigration returns the version of the newest migration file the
// sample embeds: the number its name starts with.
func latestMigration(t *testing.T) int {
	t.Helper()
	files, err := filepath.Glob("migrations/*.sql")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	latest := 0
	for _, f := range files {
		n, err := strconv.Atoi(strings.SplitN(filepath.Base(f), "_", 2)[0])
		require.NoError(t, err, f)
		latest = max(latest, n)
	}
	return latest
}

// query runs a query on the database dsn names and returns its single value.
func query(t *testing.T, dsn, q string) string {
	t.Helper()
	conn, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	var v sql.NullString
	require.NoError(t, conn.QueryRowContext(context.Background(), q).Scan(&v))
	return v.String
}

func TestMigrateBringsTheDatabaseToTheLatestVersion(t *testing.T) {
	dsn := newDatabase(t)
	latest := strconv.Itoa(latestMigration(t))

	r := run(t, nil, "migrate", "--db.dsn="+dsn)

	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, latest, query(t, dsn, "SELECT MAX(version_id) FROM goose_db_version"))
	assert.Equal(t, "0", query(t, dsn, "SELECT COUNT(*) FROM users"), "the users table exists")
	assert.Contains(t, r.stdout, `"msg":"migration applied"`)
	assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest)
	assert.Contains(t, r.stdout, `"msg":"starting"`, "migrate runs the same start-up pipeline")
	assert.NotContains(t, r.stdout+r.stderr, dsn, "the DSN, with its password, is redacted")

	t.Run("again, it applies nothing", func(t *testing.T) {
		r := run(t, nil, "migrate", "--db.dsn="+dsn)

		require.Equal(t, 0, r.code, r.stderr)
		assert.NotContains(t, r.stdout, `"msg":"migration applied"`)
		assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest+`,"applied":0`)
	})
}

func TestMigrateFailsWithoutAReachableDatabase(t *testing.T) {
	for _, tt := range []struct{ desc, dsn, want string }{
		{desc: "no DSN", want: "db.dsn: must not be empty"},
		{desc: "nothing listening", dsn: "root:pw@tcp(127.0.0.1:1)/app", want: "migrate"},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			r := run(t, nil, "migrate", "--db.dsn="+tt.dsn)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.NotContains(t, r.stderr, "pw@", "the DSN, with its password, is not printed")
		})
	}
}

func TestInvalidDatabaseOptionsAreRejected(t *testing.T) {
	for _, tt := range []struct{ arg, want string }{
		{"--db.dsn=not a dsn", "db.dsn: invalid MySQL data source name"},
		{"--db.max_open_conns=-1", "db.max_open_conns"},
		{"--db.max_idle_conns=-1", "db.max_idle_conns"},
		{"--db.conn_max_lifetime=-1s", "db.conn_max_lifetime"},
		{"--db.conn_max_idle_time=-1s", "db.conn_max_idle_time"},
		{"--db.slow_threshold=0s", "db.slow_threshold"},
	} {
		t.Run(tt.arg, func(t *testing.T) {
			r := run(t, nil, "version", tt.arg)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
}

func TestTheDSNIsASecret(t *testing.T) {
	const dsn = "app:s3cr3t-pw@tcp(db:3306)/app"

	got := printedConfig(t, nil, "--db.dsn="+dsn)

	assert.Equal(t, "******", got["db.dsn"])
	r := run(t, nil, "version", "--db.dsn="+dsn)
	assert.NotContains(t, r.stdout+r.stderr, "s3cr3t-pw")
}

func TestUsersAreKeptInTheDatabase(t *testing.T) {
	dsn := migratedDatabase(t)
	s, base := startHTTP(t, nil, "--db.dsn="+dsn)

	var ada, bob, renamed struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "bob"}`), &bob)
	testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name": "ada lovelace"}`), &renamed)
	testkit.AssertOK(t, request(t, http.MethodDelete, base+"/users/"+bob.ID, ""), nil)

	assert.Equal(t, "ada lovelace", renamed.Name)
	assert.Equal(t, ada.ID, renamed.ID)
	assert.Equal(t, "1", query(t, dsn, "SELECT COUNT(*) FROM users"))
	assert.Equal(t, "ada lovelace", query(t, dsn, "SELECT name FROM users WHERE id = "+ada.ID))

	// A new process on the same database finds the users where the last left them.
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)
	require.Equal(t, 0, code, s.Stderr())
	_, base = startHTTP(t, nil, "--db.dsn="+dsn)
	var list struct {
		Items []struct{ ID, Name string }
		Total int
	}
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", ""), &list)
	assert.Equal(t, 1, list.Total)
	assert.Equal(t, []struct{ ID, Name string }{{ada.ID, "ada lovelace"}}, list.Items)
	var got struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users/"+ada.ID, ""), &got)
	assert.Equal(t, "ada lovelace", got.Name)
}

func TestMissingUsersAnswerNotFound(t *testing.T) {
	_, base := startHTTP(t, nil)

	for _, r := range []testkit.Response{
		request(t, http.MethodGet, base+"/users/42", ""),
		request(t, http.MethodPut, base+"/users/42", `{"name": "x"}`),
		request(t, http.MethodDelete, base+"/users/42", ""),
		request(t, http.MethodGet, base+"/users/abc", ""),
	} {
		testkit.AssertFail(t, r, http.StatusNotFound, 110001, "user not found")
	}
	testkit.AssertFail(t, request(t, http.MethodPut, base+"/users/42", `{}`), http.StatusBadRequest, 100002, "invalid request parameters")
	long := `{"name": "` + strings.Repeat("x", 256) + `"}`
	testkit.AssertFail(t, request(t, http.MethodPost, base+"/users", long), http.StatusBadRequest, 100002, "invalid request parameters")
}

func TestDatabaseErrorsAnswerWithTheDatabaseCodeAndNoSQL(t *testing.T) {
	// A database never migrated has no users table: every user call fails.
	s, base := startHTTP(t, nil, "--db.dsn="+newDatabase(t))

	r := request(t, http.MethodGet, base+"/users", "")

	testkit.AssertFail(t, r, http.StatusInternalServerError, 100005, "database error")
	for _, leak := range []string{"users", "SELECT", "Error 1146", "doesn't exist", "test_"} {
		assert.NotContains(t, r.Raw, leak, "no SQL detail in the response")
	}
	failed := requestLogs(t, s, r.Body.TraceID, "request failed")
	var details string
	for _, l := range failed {
		details += l.raw
	}
	assert.Contains(t, details, "1146", "the details go to the log")
}

func TestReadyzFailsWhenTheDatabaseStopsWhileLivezStaysUp(t *testing.T) {
	// A server of its own, to stop without disturbing the other tests.
	ctx := context.Background()
	mysql, err := testkit.StartMySQL(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mysql.Terminate(ctx) })
	dsn := mysql.NewDatabase(t.Context(), t)
	require.Equal(t, 0, run(t, nil, "migrate", "--db.dsn="+dsn).code)
	s, _, admin := startBoth(t, nil, "--db.dsn="+dsn)

	ready, body := get(t, admin+"/readyz")
	require.Equal(t, http.StatusOK, ready, body)

	require.NoError(t, mysql.Stop(ctx))

	ready, body = get(t, admin+"/readyz")
	live, _ := get(t, admin+"/livez")
	assert.Equal(t, http.StatusServiceUnavailable, ready)
	assert.Regexp(t, `^db: (failed|timed out)\n$`, body)
	assert.Equal(t, http.StatusOK, live)
	l := s.waitFor(t, "readiness check failed", "")
	assert.Contains(t, l.raw, `"check":"db"`)
}

func TestSQLIsLoggedWithTheRequestTraceID(t *testing.T) {
	s, base := startHTTP(t, nil, "--log.level=debug")

	r := request(t, http.MethodGet, base+"/users", "")

	lines := requestLogs(t, s, r.Body.TraceID)
	var sqlLines []logLine
	for _, l := range lines {
		if l.Msg == "sql" {
			sqlLines = append(sqlLines, l)
		}
	}
	require.Len(t, sqlLines, 1, "one statement for the list")
	assert.Contains(t, sqlLines[0].raw, `"level":"DEBUG"`)
	assert.Contains(t, sqlLines[0].raw, `"sql":"SELECT * FROM `+"`users`"+` ORDER BY id"`)
	assert.NotContains(t, sqlLines[0].raw, `"slow"`, "below the threshold")
}

func TestSlowQueriesAreMarked(t *testing.T) {
	// Every statement takes longer than a nanosecond: each one is slow.
	s, base := startHTTP(t, nil, "--db.slow_threshold=1ns")

	r := request(t, http.MethodPost, base+"/users", `{"name": "ada"}`)

	var slow []logLine
	for _, l := range requestLogs(t, s, r.Body.TraceID) {
		if l.Msg == "slow sql" {
			slow = append(slow, l)
		}
	}
	require.Len(t, slow, 1, "logged at the default level: info")
	assert.Contains(t, slow[0].raw, `"level":"WARN"`)
	assert.Contains(t, slow[0].raw, `"slow":true`)
	assert.Contains(t, slow[0].raw, `"slow_threshold":"1ns"`)
	assert.Contains(t, slow[0].raw, "INSERT INTO `users`")
	assert.NotContains(t, slow[0].raw, "ada", "statements are logged without their values")
}

func TestDatabaseCallsJoinTheRequestTrace(t *testing.T) {
	recv := startOTLPReceiver(t, 0)
	s, base, _ := startBoth(t, nil, "--tracing.endpoint="+recv.root+"/v1/traces")

	r := request(t, http.MethodGet, base+"/users", "")
	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	code, _ := s.exit(t)
	require.Equal(t, 0, code, s.Stderr())

	byName := map[string]span{}
	for _, e := range recv.got() {
		for _, sp := range decodeSpans(t, e.body) {
			byName[sp.name] = sp
		}
	}
	server, ok := byName["GET /users"]
	require.True(t, ok, "spans: %v", byName)
	query, ok := byName["db.query"]
	require.True(t, ok, "spans: %v", byName)
	assert.Equal(t, r.Body.TraceID, query.traceID)
	assert.Equal(t, server.spanID, query.parentID, "the database call is a child of the request's span")
	assert.Equal(t, uint64(3), query.kind, "a client span")
}

// lockUsers holds a write lock on the users table of the database dsn names,
// on a connection of its own, until the returned function releases it.
func lockUsers(t *testing.T, dsn string) (unlock func()) {
	t.Helper()
	pool, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "LOCK TABLES users WRITE")
	require.NoError(t, err)
	var once sync.Once
	unlock = func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), "UNLOCK TABLES")
			_ = conn.Close()
			_ = pool.Close()
		})
	}
	t.Cleanup(unlock)
	return unlock
}

func TestADatabaseCallCutByTheRequestDeadlineAnswersTimeout(t *testing.T) {
	dsn := migratedDatabase(t)
	_, base := startHTTP(t, nil, "--db.dsn="+dsn, "--middleware.enabled=timeout", "--middleware.timeout.duration=200ms")
	var ada struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)

	unlock := lockUsers(t, dsn)
	for _, r := range []testkit.Response{
		request(t, http.MethodGet, base+"/users", ""),
		request(t, http.MethodGet, base+"/users/"+ada.ID, ""),
		request(t, http.MethodPost, base+"/users", `{"name": "bob"}`),
		request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name": "x"}`),
		request(t, http.MethodDelete, base+"/users/"+ada.ID, ""),
	} {
		testkit.AssertFail(t, r, http.StatusGatewayTimeout, 100008, "request timed out")
	}
	unlock()

	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users/"+ada.ID, ""), nil)
}

func TestNonCanonicalUserIDsNameNoUser(t *testing.T) {
	_, base := startHTTP(t, nil)
	var ada struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)
	require.Equal(t, "1", ada.ID)

	for _, r := range []testkit.Response{
		request(t, http.MethodGet, base+"/users/01", ""),
		request(t, http.MethodPut, base+"/users/01", `{"name": "x"}`),
		request(t, http.MethodDelete, base+"/users/+1", ""),
	} {
		testkit.AssertFail(t, r, http.StatusNotFound, 110001, "user not found")
	}
	var got struct{ ID, Name string }
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users/1", ""), &got)
	assert.Equal(t, struct{ ID, Name string }{"1", "ada"}, got, "untouched")
}
