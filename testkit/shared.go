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
// own; a test that stops the server starts one of its own instead. A test
// package keeps one Shared per server for all its tests and terminates it
// in TestMain once m.Run returns.
type Shared[S interface{ Terminate(context.Context) error }] struct {
	start func(context.Context) (S, error)

	mu     sync.Mutex
	done   chan struct{} // closed once the start has ended; nil before it begins
	server S
	err    error
}

// NewShared returns a Shared that starts its server with start.
func NewShared[S interface{ Terminate(context.Context) error }](start func(context.Context) (S, error)) *Shared[S] {
	return &Shared[S]{start: start}
}

// Get returns the server, starting it on the first call, bounded by ctx.
// A test calling while another starts it waits for that start, or until
// its own ctx is done. When the server failed to start, Get fails t, and
// every later caller's test, without trying again.
func (s *Shared[S]) Get(ctx context.Context, t testing.TB) S {
	t.Helper()
	s.mu.Lock()
	done, first := s.done, s.done == nil
	if first {
		done = make(chan struct{})
		s.done = done
	}
	s.mu.Unlock()

	if first {
		s.run(ctx, done)
	} else {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("wait for the shared server to start: %v", ctx.Err())
		}
	}

	s.mu.Lock()
	server, err := s.server, s.err
	s.mu.Unlock()
	if errors.Is(err, errTerminated) {
		t.Fatal("the shared server has been terminated")
	}
	if err != nil {
		t.Fatalf("start the shared server (needs Docker): %v", err)
	}
	return server
}

// run starts the server and records the outcome, then closes done, even
// if start does not return.
func (s *Shared[S]) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	err := errors.New("the start did not return")
	defer func() {
		if err != nil {
			s.mu.Lock()
			s.err = err
			s.mu.Unlock()
		}
	}()
	server, err := s.start(ctx)
	s.mu.Lock()
	s.server = server
	s.mu.Unlock()
}

// Terminate terminates the server if one was started, waiting for a start
// under way, or until ctx is done. When it fails the server is kept, so a
// later call tries again; once it succeeds, later calls do nothing.
func (s *Shared[S]) Terminate(ctx context.Context) error {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil
	}
	if err := s.server.Terminate(ctx); err != nil {
		return err
	}
	var none S
	s.server, s.err = none, errTerminated
	return nil
}

// errTerminated is why Get fails once the server has been terminated.
var errTerminated = errors.New("terminated")
