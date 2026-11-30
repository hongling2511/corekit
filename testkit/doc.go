// Package testkit is corekit's test support: a MySQL server and a Redis
// server in containers for integration tests (StartMySQL, StartRedis), the
// program under test run as a subprocess (Start, Run) and HTTP assertions
// on the response envelope (Do, AssertOK, AssertFail).
//
// It is imported only by tests. Its API exposes no testcontainers or
// driver type.
package testkit
