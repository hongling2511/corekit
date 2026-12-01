package testkit

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// Shared is a server that the tests of a package share, started on first
// use, so that each test does not start one of its own, such as a *MySQL
// or a *Postgres. Tests keep apart on it by each taking a database of its
// own; a test that stops the server starts one of its own instead. A test package keeps one Shared per server for all its
// tests and terminates it in TestMain once m.Run returns.
type Shared[S interface{ Terminate(context.Context) error }] struct {
	start func(context.Context) (S, error)

	mu      sync.Mutex
	started bool
	server  S
	err     error
}

// NewShared returns a Shared that starts its server with start.
func NewShared[S interface{ Terminate(context.Context) error }](start func(context.Context) (S, error)) *Shared[S] {
	return &Shared[S]{start: start}
}

// Get returns the server, starting it on the first call; tests calling
// at the same time wait for that start. ctx bounds the start. When the
// server failed to start, Get fails t, and every later caller's test,
// without trying again.
func (s *Shared[S]) Get(ctx context.Context, t testing.TB) S {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		s.started = true
		s.server, s.err = s.start(ctx)
	}
	if s.err == errTerminated {
		t.Fatal("the shared server has been terminated")
	}
	if s.err != nil {
		t.Fatalf("start the shared server (needs Docker): %v", s.err)
	}
	return s.server
}

// Terminate terminates the server if one was started; later calls do
// nothing.
func (s *Shared[S]) Terminate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.err != nil {
		return nil
	}
	var none S
	server := s.server
	s.server, s.err = none, errTerminated
	return server.Terminate(ctx)
}

// errTerminated is why Get fails once the server has been terminated.
var errTerminated = errors.New("terminated")
