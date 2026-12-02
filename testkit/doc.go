// Package testkit is corekit's test support: MySQL, PostgreSQL and Redis
// servers in containers for integration tests (StartMySQL, StartPostgres,
// StartRedis), a server the tests of a package share (Shared), the
// program under test built once (Binaries) and run as a subprocess (Start,
// Run), and HTTP assertions
// on the response envelope (Do, AssertOK, AssertFail).
//
// It is imported only by tests. Its API exposes no testcontainers or
// driver type.
package testkit
