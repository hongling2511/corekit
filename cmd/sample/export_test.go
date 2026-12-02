package main

import (
	"context"

	"github.com/hongling2511/corekit/testkit"
)

// DBServers are the database servers the sample's tests share, by driver,
// whether in package main or in main_test, each test on a database of its
// own. main_test's TestMain terminates them.
var DBServers = map[string]*testkit.Shared[dbServer]{
	"mysql":    testkit.NewShared(func(ctx context.Context) (dbServer, error) { return testkit.StartMySQL(ctx) }),
	"postgres": testkit.NewShared(func(ctx context.Context) (dbServer, error) { return testkit.StartPostgres(ctx) }),
}
