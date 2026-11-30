// Package testkit is corekit's test support: a MySQL server in a container
// for integration tests (StartMySQL), the program under test run as a
// subprocess (Start, Run) and HTTP assertions on the response envelope
// (Do, AssertOK, AssertFail).
//
// It is imported only by tests. Its API exposes no testcontainers or
// driver type.
package testkit
