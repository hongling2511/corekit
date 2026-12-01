package testkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// WaitTimeout bounds Process.WaitFor and Process.Exit, within the
// deadline of their context.
const WaitTimeout = 10 * time.Second

// Result is the outcome of a program run to completion.
type Result struct {
	Code           int
	Stdout, Stderr string
}

// Run runs binary with args in a fresh directory, with a clean environment
// (PATH and a fresh HOME) plus env, and waits for it to exit. The program
// is killed when ctx is done; with ctx already done it does not start and t
// fails.
func Run(ctx context.Context, t testing.TB, binary string, env []string, args ...string) Result {
	t.Helper()
	cmd := command(ctx, t, binary, env, args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code, err := exitCode(cmd.Run())
	if err != nil {
		t.Fatalf("run %s: %v", binary, err)
	}
	return Result{Code: code, Stdout: stdout.String(), Stderr: stderr.String()}
}

// pipeWait bounds how long, once the program has exited or been killed, Run
// and Start wait for its output to close.
const pipeWait = 500 * time.Millisecond

// command returns the program, killed when ctx is done. Only the program
// itself is killed: a process it started lives on, and once pipeWait has
// passed its output is no longer read or waited for.
func command(ctx context.Context, t testing.TB, binary string, env, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = pipeWait
	cmd.Dir = t.TempDir()
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, env...)
	return cmd
}

// exitCode returns the exit code err reports (-1 for a signal, 0 for a
// program that succeeded while a process it started kept its output open
// past pipeWait), or err when the program could not run.
func exitCode(err error) (int, error) {
	if errors.Is(err, exec.ErrWaitDelay) {
		return 0, nil // the program succeeded; a process it started held its output
	}
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 0, err
}

// Line is one line a Process wrote to stdout, with its fields when it is a
// JSON object, such as a JSON log record.
type Line struct {
	Raw    string
	Fields map[string]any
}

// String returns the field key as a string, or "" when it is not one.
func (l Line) String(key string) string {
	s, _ := l.Fields[key].(string)
	return s
}

// Process is a long-running program under test, such as a server, whose
// stdout is read line by line. WaitFor, Seen and Exit are called from one
// goroutine at a time, like the test's own goroutine.
type Process struct {
	cmd    *exec.Cmd
	lines  chan Line  // stdout lines; closed at EOF
	waited chan error // the result of cmd.Wait, once stdout is closed
	stderr *lockedBuffer
	seen   []Line
	given  []bool // whether WaitFor has returned seen[i]
}

// Start starts binary as Run does, without waiting for it. The process is
// killed when ctx is done, and in any case when t ends.
func Start(ctx context.Context, t testing.TB, binary string, env []string, args ...string) *Process {
	t.Helper()
	cmd := command(ctx, t, binary, env, args)
	// stdout goes through a pipe of our own, not an *os.File: Wait then
	// stops copying pipeWait after the program exits even when a process it
	// started holds the other end, and closing the writer ends the reader.
	stdout, stdoutW := io.Pipe()
	cmd.Stdout = stdoutW
	p := &Process{cmd: cmd, lines: make(chan Line, 100), waited: make(chan error, 1), stderr: &lockedBuffer{}}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", binary, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		for range p.lines { // drain so the reader ends and Wait reaps the process
		}
	})
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = stdoutW.Close()
		exited <- err
	}()
	go func() {
		defer close(p.lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			l := Line{Raw: sc.Text()}
			_ = json.Unmarshal(sc.Bytes(), &l.Fields)
			p.lines <- l
		}
		_, _ = io.Copy(io.Discard, stdout)
		p.waited <- <-exited
	}()
	return p
}

// WaitFor returns the first line that matches among those read so far and
// not yet returned by WaitFor, else reads stdout lines until one matches.
// Waits for several lines thus succeed in any order, and each line is
// returned at most once. It fails t when the process exits first, or no line
// matches within WaitTimeout or before ctx is done.
func (p *Process) WaitFor(ctx context.Context, t testing.TB, match func(Line) bool) Line {
	t.Helper()
	if err := ctx.Err(); err != nil { // a done wait takes no line
		t.Fatalf("the process did not write the line waited for: %v", err)
	}
	for i, l := range p.seen {
		if !p.given[i] && match(l) {
			p.given[i] = true
			return l
		}
	}
	ctx, cancel := context.WithTimeout(ctx, WaitTimeout)
	defer cancel()
	for {
		select {
		case l, ok := <-p.lines:
			if !ok {
				t.Fatalf("the process exited before writing the line waited for; stderr: %s", p.stderr)
			}
			p.see(l)
			if match(l) {
				p.given[len(p.given)-1] = true
				return l
			}
		case <-ctx.Done():
			t.Fatalf("the process did not write the line waited for: %v", ctx.Err())
		}
	}
}

// see records l as read.
func (p *Process) see(l Line) {
	p.seen = append(p.seen, l)
	p.given = append(p.given, false)
}

// Seen returns the stdout lines read so far by WaitFor and Exit.
func (p *Process) Seen() []Line { return p.seen }

// Signal sends sig to the process, unless ctx is already done.
func (p *Process) Signal(ctx context.Context, sig os.Signal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.cmd.Process.Signal(sig)
}

// Stderr returns what the process has written to stderr so far.
func (p *Process) Stderr() string { return p.stderr.String() }

// Exit reads the remaining stdout lines, waits for the process to exit and
// returns its exit code, -1 when a signal ended it. It fails t when the
// process does not exit within WaitTimeout or before ctx is done.
func (p *Process) Exit(ctx context.Context, t testing.TB) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, WaitTimeout)
	defer cancel()
	for lines := p.lines; lines != nil; {
		select {
		case l, ok := <-lines:
			if !ok {
				lines = nil
				break
			}
			p.see(l)
		case <-ctx.Done():
			t.Fatalf("the process did not exit: %v", ctx.Err())
		}
	}
	var err error
	select {
	case err = <-p.waited:
	case <-ctx.Done():
		t.Fatalf("the process did not exit: %v", ctx.Err())
	}
	code, err := exitCode(err)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// lockedBuffer is a strings.Builder safe to read while the process writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
