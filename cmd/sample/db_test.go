package main_test

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	_ "github.com/go-sql-driver/mysql" // drivers of query
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sample "github.com/hongling2511/corekit/cmd/sample"
	"github.com/hongling2511/corekit/testkit"
)

// dbServer is a database server in a container: a testkit.MySQL or a testkit.Postgres.
type dbServer interface {
	NewDatabase(ctx context.Context, t testing.TB) string
	Stop(ctx context.Context) error
	Terminate(ctx context.Context) error
}

// driver is a database the sample runs on. Its server the tests share is
// sample.DBServers[name], started on first use.
type driver struct {
	name      string // the value of db.driver
	sqlDriver string // the database/sql driver query uses
	start     func(context.Context) (dbServer, error)
}

var (
	mysqlDriver = &driver{name: "mysql", sqlDriver: "mysql", start: func(ctx context.Context) (dbServer, error) {
		return testkit.StartMySQL(ctx)
	}}
	postgresDriver = &driver{name: "postgres", sqlDriver: "pgx", start: func(ctx context.Context) (dbServer, error) {
		return testkit.StartPostgres(ctx)
	}}
	drivers = []*driver{mysqlDriver, postgresDriver}
)

// forEachDriver runs f as a subtest on each database the sample supports.
func forEachDriver(t *testing.T, f func(t *testing.T, d *driver)) {
	t.Helper()
	for _, d := range drivers {
		t.Run(d.name, func(t *testing.T) { f(t, d) })
	}
}

// startServer starts a server of d's database of its own, for a test that
// stops it, terminated when t ends.
func (d *driver) startServer(t *testing.T) dbServer {
	t.Helper()
	srv, err := d.start(context.Background())
	require.NoError(t, err, "start %s (needs Docker)", d.name)
	t.Cleanup(func() { _ = srv.Terminate(context.Background()) })
	return srv
}

// newDatabase returns the DSN of a fresh, empty database on the shared server.
func (d *driver) newDatabase(t *testing.T) string {
	t.Helper()
	return sample.DBServers[d.name].Get(t.Context(), t).NewDatabase(t.Context(), t)
}

// migratedDatabase returns the DSN of a fresh database that `sample
// migrate` has brought to the latest version.
func (d *driver) migratedDatabase(t *testing.T) string {
	t.Helper()
	dsn := d.newDatabase(t)
	r := run(t, nil, append([]string{"migrate"}, d.args(dsn)...)...)
	require.Equal(t, 0, r.code, r.stderr)
	return dsn
}

// args returns the flags that point the sample at the database dsn names.
func (d *driver) args(dsn string) []string {
	return []string{"--db.driver=" + d.name, "--db.dsn=" + dsn}
}

// latestMigration returns the version of the newest migration file the
// sample embeds for d.
func (d *driver) latestMigration(t *testing.T) int {
	t.Helper()
	return slices.Max(d.migrationVersions(t))
}

// migrationVersions returns the versions of the migration files the
// sample embeds for d: the numbers their names start with.
func (d *driver) migrationVersions(t *testing.T) []int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("migrations", d.name, "*.sql"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var versions []int
	for _, f := range files {
		n, err := strconv.Atoi(strings.SplitN(filepath.Base(f), "_", 2)[0])
		require.NoError(t, err, f)
		versions = append(versions, n)
	}
	slices.Sort(versions)
	return versions
}

// query runs a query on the database dsn names and returns its single value.
func (d *driver) query(t *testing.T, dsn, q string) string {
	t.Helper()
	conn, err := sql.Open(d.sqlDriver, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	var v sql.NullString
	require.NoError(t, conn.QueryRowContext(context.Background(), q).Scan(&v))
	return v.String
}

// migratedDatabase returns the DSN of a fresh MySQL database that `sample
// migrate` has brought to the latest version.
func migratedDatabase(t *testing.T) string { return mysqlDriver.migratedDatabase(t) }

func TestEveryDriverHasTheSameMigrationVersions(t *testing.T) {
	t.Parallel()
	want := mysqlDriver.migrationVersions(t)
	for _, d := range drivers {
		assert.Equal(t, want, d.migrationVersions(t), "migrations/%s holds a file for each version in migrations/mysql, and no other", d.name)
	}
}

func TestMigrateBringsTheDatabaseToTheLatestVersion(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.newDatabase(t)
		latest := strconv.Itoa(d.latestMigration(t))
		migrate := append([]string{"migrate"}, d.args(dsn)...)

		r := run(t, nil, migrate...)

		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, latest, d.query(t, dsn, "SELECT MAX(version_id) FROM goose_db_version"))
		assert.Equal(t, "0", d.query(t, dsn, "SELECT COUNT(*) FROM users"), "the users table exists")
		assert.Contains(t, r.stdout, `"msg":"migration applied"`)
		assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest)
		assert.Contains(t, r.stdout, `"msg":"starting"`, "migrate runs the same start-up pipeline")
		assert.NotContains(t, r.stdout+r.stderr, dsn, "the DSN, with its password, is redacted")

		t.Run("again, it applies nothing", func(t *testing.T) {
			r := run(t, nil, migrate...)

			require.Equal(t, 0, r.code, r.stderr)
			assert.NotContains(t, r.stdout, `"msg":"migration applied"`)
			assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest+`,"applied":0`)
		})
	})
}

func TestAnEmptyDriverIsMySQL(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		desc string
		args func(t *testing.T) []string
	}{
		{"by flag", func(*testing.T) []string { return []string{"--db.driver="} }},
		{"in the config file", func(t *testing.T) []string {
			return []string{"--config=" + writeConfig(t, "db:\n  driver: \"\"\n")}
		}},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			dsn := mysqlDriver.newDatabase(t)
			args := append(tt.args(t), "--db.dsn="+dsn)
			latest := strconv.Itoa(mysqlDriver.latestMigration(t))

			r := run(t, nil, append([]string{"migrate"}, args...)...)

			require.Equal(t, 0, r.code, r.stderr)
			assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest+`,"applied":`)
			assert.Equal(t, latest, mysqlDriver.query(t, dsn, "SELECT MAX(version_id) FROM goose_db_version"))
			r = run(t, nil, append([]string{"migrate"}, args...)...)
			require.Equal(t, 0, r.code, r.stderr)
			assert.Contains(t, r.stdout, `"msg":"database migrated","version":`+latest+`,"applied":0`)

			_, base := startHTTP(t, nil, args...)
			var ada struct{ ID, Name string }
			testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)
			assert.Equal(t, "ada", mysqlDriver.query(t, dsn, "SELECT name FROM users WHERE id = "+ada.ID))
		})
	}
}

func TestMigrateFailsWithoutAReachableDatabase(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ desc, driver, dsn, want string }{
		{desc: "no DSN", driver: "mysql", want: "db.dsn: must not be empty"},
		{desc: "no PostgreSQL DSN", driver: "postgres", want: "db.dsn: must not be empty"},
		{desc: "nothing listening", driver: "mysql", dsn: "root:pw@tcp(127.0.0.1:1)/app", want: "migrate"},
		{desc: "no PostgreSQL listening", driver: "postgres", dsn: "postgres://root:pw@127.0.0.1:1/app", want: "migrate"},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			r := run(t, nil, "migrate", "--db.driver="+tt.driver, "--db.dsn="+tt.dsn)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.NotContains(t, r.stderr, "pw@", "the DSN, with its password, is not printed")
		})
	}
}

func TestInvalidDatabaseOptionsAreRejected(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--db.dsn=not a dsn"}, "db.dsn: invalid MySQL data source name"},
		{[]string{"--db.driver=postgres", "--db.dsn=not a dsn"}, "db.dsn: invalid PostgreSQL data source name"},
		{[]string{"--db.driver=postgres", "--db.dsn=root:s3cr3t@tcp(db:3306)/app"}, "db.dsn: invalid PostgreSQL data source name"},
		{[]string{"--db.driver=postgres", "--db.dsn=postgres://root:s3cr3t@db:notaport/app"}, "db.dsn: invalid PostgreSQL data source name"},
		{[]string{"--db.max_open_conns=-1"}, "db.max_open_conns"},
		{[]string{"--db.max_idle_conns=-1"}, "db.max_idle_conns"},
		{[]string{"--db.conn_max_lifetime=-1s"}, "db.conn_max_lifetime"},
		{[]string{"--db.conn_max_idle_time=-1s"}, "db.conn_max_idle_time"},
		{[]string{"--db.slow_threshold=0s"}, "db.slow_threshold"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			r := run(t, nil, append([]string{"version"}, tt.args...)...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, tt.want)
			assert.NotContains(t, r.stderr, "s3cr3t", "the DSN, with its password, is not printed")
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
}

func TestAnUnsupportedDriverIsRejectedBeforeAnySubcommandRuns(t *testing.T) {
	t.Parallel()
	const want = `db.driver: invalid value "sqlite", want mysql or postgres`
	for _, args := range [][]string{{"serve"}, {"migrate"}, {"config", "print"}, {"version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := run(t, nil, append(args, "--db.driver=sqlite", "--db.dsn=file:app.db")...)

			assert.NotEqual(t, 0, r.code)
			assert.Contains(t, r.stderr, want)
			assert.Empty(t, r.stdout, "the subcommand must not run")
		})
	}
	t.Run("from the environment", func(t *testing.T) {
		r := run(t, []string{"SAMPLE_DB_DRIVER=sqlite"}, "version")

		assert.NotEqual(t, 0, r.code)
		assert.Contains(t, r.stderr, want)
	})
}

func TestTheDSNIsASecret(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ driver, dsn string }{
		{"mysql", "app:s3cr3t-pw@tcp(db:3306)/app"},
		{"postgres", "postgres://app:s3cr3t-pw@db:5432/app"},
	} {
		t.Run(tt.driver, func(t *testing.T) {
			args := []string{"--db.driver=" + tt.driver, "--db.dsn=" + tt.dsn}

			got := printedConfig(t, nil, args...)

			assert.Equal(t, "******", got["db.dsn"])
			assert.Equal(t, tt.driver, got["db.driver"])
			r := run(t, nil, append([]string{"version"}, args...)...)
			assert.NotContains(t, r.stdout+r.stderr, "s3cr3t-pw")
		})
	}
}

func TestUsersAreKeptInTheDatabase(t *testing.T) {
	t.Parallel()
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		s, base := startHTTP(t, nil, d.args(dsn)...)

		var ada, bob, renamed struct{ ID, Name string }
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "bob"}`), &bob)
		testkit.AssertOK(t, request(t, http.MethodPut, base+"/users/"+ada.ID, `{"name": "ada lovelace"}`), &renamed)
		testkit.AssertOK(t, request(t, http.MethodDelete, base+"/users/"+bob.ID, ""), nil)

		assert.Equal(t, "ada lovelace", renamed.Name)
		assert.Equal(t, ada.ID, renamed.ID)
		assert.Equal(t, "1", d.query(t, dsn, "SELECT COUNT(*) FROM users"))
		assert.Equal(t, "ada lovelace", d.query(t, dsn, "SELECT name FROM users WHERE id = "+ada.ID))

		// A new process on the same database finds the users where the last left them.
		require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
		code, _ := s.exit(t)
		require.Equal(t, 0, code, s.Stderr())
		_, base = startHTTP(t, nil, d.args(dsn)...)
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
	})
}

func TestMissingUsersAnswerNotFound(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for _, tt := range []struct {
		d     *driver
		cause string   // what the driver says of the missing table, in the log
		leaks []string // what the driver says, never in the response
	}{
		{mysqlDriver, "1146", []string{"Error 1146", "doesn't exist"}},
		{postgresDriver, "42P01", []string{"42P01", "does not exist", "relation"}},
	} {
		t.Run(tt.d.name, func(t *testing.T) {
			// A database never migrated has no users table: every user call fails.
			s, base := startHTTP(t, nil, tt.d.args(tt.d.newDatabase(t))...)

			r := request(t, http.MethodGet, base+"/users", "")

			testkit.AssertFail(t, r, http.StatusInternalServerError, 100005, "database error")
			for _, leak := range append([]string{"users", "SELECT", "test_"}, tt.leaks...) {
				assert.NotContains(t, r.Raw, leak, "no SQL detail in the response")
			}
			failed := requestLogs(t, s, r.Body.TraceID, "request failed")
			var details string
			for _, l := range failed {
				details += l.raw
			}
			assert.Contains(t, details, tt.cause, "the details go to the log")
		})
	}
}

func TestReadyzFailsWhenTheDatabaseStopsWhileLivezStaysUp(t *testing.T) {
	forEachDriver(t, func(t *testing.T, d *driver) {
		// A server of its own, to stop without disturbing the other tests.
		ctx := context.Background()
		srv := d.startServer(t)
		dsn := srv.NewDatabase(t.Context(), t)
		require.Equal(t, 0, run(t, nil, append([]string{"migrate"}, d.args(dsn)...)...).code)
		s, _, admin := startBoth(t, nil, d.args(dsn)...)

		ready, body := get(t, admin+"/readyz")
		require.Equal(t, http.StatusOK, ready, body)

		require.NoError(t, srv.Stop(ctx))

		ready, body = get(t, admin+"/readyz")
		live, _ := get(t, admin+"/livez")
		assert.Equal(t, http.StatusServiceUnavailable, ready)
		assert.Regexp(t, `^db: (failed|timed out)\n$`, body)
		assert.Equal(t, http.StatusOK, live)
		l := s.waitFor(t, "readiness check failed", "")
		assert.Contains(t, l.raw, `"check":"db"`)
	})
}

func TestSQLIsLoggedWithTheRequestTraceID(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		d    *driver
		want string // the list statement, as logged
	}{
		{mysqlDriver, `"sql":"SELECT * FROM ` + "`users`" + ` ORDER BY id LIMIT ?"`},
		{postgresDriver, `"sql":"SELECT * FROM \"users\" ORDER BY id LIMIT $1`},
	} {
		t.Run(tt.d.name, func(t *testing.T) {
			s, base := startHTTP(t, nil, append(tt.d.args(tt.d.migratedDatabase(t)), "--log.level=debug")...)

			r := request(t, http.MethodGet, base+"/users", "")

			lines := requestLogs(t, s, r.Body.TraceID)
			var sqlLines []logLine
			for _, l := range lines {
				if l.Msg == "sql" {
					sqlLines = append(sqlLines, l)
				}
			}
			require.Len(t, sqlLines, 2, "a count and a page for the list")
			assert.Contains(t, sqlLines[0].raw, `"sql":"SELECT count(*) FROM `)
			assert.Contains(t, sqlLines[1].raw, tt.want)
			for _, l := range sqlLines {
				assert.Contains(t, l.raw, `"level":"DEBUG"`)
				assert.NotContains(t, l.raw, `"slow"`, "below the threshold")
			}
		})
	}
}

func TestSlowQueriesAreMarked(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		d                *driver
		users, secretsIn string // the start of each insert, as logged
	}{
		{mysqlDriver, "INSERT INTO `users`", "INSERT INTO `secrets`"},
		{postgresDriver, `INSERT INTO \"users\"`, `INSERT INTO \"secrets\"`},
	} {
		t.Run(tt.d.name, func(t *testing.T) {
			// Every statement takes longer than a nanosecond: each one is slow.
			s, base := startHTTP(t, nil, append(tt.d.args(tt.d.migratedDatabase(t)), "--db.slow_threshold=1ns")...)

			r := request(t, http.MethodPost, base+"/users", `{"name": "ada"}`)

			var slow []logLine
			for _, l := range requestLogs(t, s, r.Body.TraceID) {
				if l.Msg == "slow sql" {
					slow = append(slow, l)
				}
			}
			require.Len(t, slow, 2, "the user's and its initial secret's inserts, logged at the default level: info")
			assert.Contains(t, slow[0].raw, tt.users)
			assert.Contains(t, slow[1].raw, tt.secretsIn)
			for _, l := range slow {
				assert.Contains(t, l.raw, `"level":"WARN"`)
				assert.Contains(t, l.raw, `"slow":true`)
				assert.Contains(t, l.raw, `"slow_threshold":"1ns"`)
				// The random trace ID may spell "ada" by chance.
				noTraceID := strings.ReplaceAll(l.raw, l.TraceID, "")
				assert.NotContains(t, noTraceID, "ada", "statements are logged without their values")
				assert.NotContains(t, noTraceID, "default", "statements are logged without their values")
			}
		})
	}
}

func TestDatabaseCallsJoinTheRequestTrace(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		d      *driver
		system string // the span's db.system.name
	}{
		{mysqlDriver, "mysql"},
		{postgresDriver, "postgresql"},
	} {
		t.Run(tt.d.name, func(t *testing.T) {
			recv := startOTLPReceiver(t, 0)
			s, base, _ := startBoth(t, nil, append(tt.d.args(tt.d.migratedDatabase(t)), "--tracing.endpoint="+recv.root+"/v1/traces")...)

			r := request(t, http.MethodGet, base+"/users", "")
			require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
			code, _ := s.exit(t)
			require.Equal(t, 0, code, s.Stderr())

			byName := map[string]span{}
			var exported []byte
			for _, e := range recv.got() {
				exported = append(exported, e.body...)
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
			assert.Contains(t, string(exported), tt.system, "db.system.name")
		})
	}
}

// lock holds a lock on the users table of the database dsn names that
// blocks every read and write, on a connection of its own, until the
// returned function releases it.
func (d *driver) lock(t *testing.T, dsn string) (unlock func()) {
	t.Helper()
	pool, err := sql.Open(d.sqlDriver, dsn)
	require.NoError(t, err)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	lock, release := "LOCK TABLES users WRITE", "UNLOCK TABLES"
	if d == postgresDriver {
		// A PostgreSQL lock lasts until its transaction ends.
		_, err = conn.ExecContext(t.Context(), "BEGIN")
		require.NoError(t, err)
		lock, release = "LOCK TABLE users IN ACCESS EXCLUSIVE MODE", "ROLLBACK"
	}
	_, err = conn.ExecContext(t.Context(), lock)
	require.NoError(t, err)
	var once sync.Once
	unlock = func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), release)
			_ = conn.Close()
			_ = pool.Close()
		})
	}
	t.Cleanup(unlock)
	return unlock
}

func TestADatabaseCallCutByTheRequestDeadlineAnswersTimeout(t *testing.T) {
	forEachDriver(t, func(t *testing.T, d *driver) {
		dsn := d.migratedDatabase(t)
		_, base := startHTTP(t, nil, append(d.args(dsn), "--middleware.enabled=timeout", "--middleware.timeout.duration=200ms")...)
		var ada struct{ ID, Name string }
		testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &ada)

		unlock := d.lock(t, dsn)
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
	})
}

func TestNonCanonicalUserIDsNameNoUser(t *testing.T) {
	t.Parallel()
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
