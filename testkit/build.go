package testkit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Binaries builds programs under test for Start and Run, each package once,
// into a temporary directory that Close removes. The zero value is ready to
// use. A test package keeps one for all its tests and closes it in TestMain
// once m.Run returns.
type Binaries struct {
	mu    sync.Mutex
	dir   string
	built map[string]string // package → binary
}

// Build builds the main package pkg (as go build names it, relative to the
// test's package directory) on the first call for pkg and returns the
// binary; later calls return the same binary. When the test runs with
// -race, so is the program built. The build is stopped when ctx is done,
// and t fails when it does not succeed.
//
// go test caches a result by the files the test reads, and the program is
// built in a subprocess, so Build also reads the source files and
// directories of pkg and of the packages it imports from the main module,
// and go.mod and go.sum: a change to them, or a file or directory added to
// one of those packages or under a directory it embeds, runs the test
// again. go test records those reads only once
// the tests have started, so call Build from a test, not from TestMain.
func (b *Binaries) Build(ctx context.Context, t testing.TB, pkg string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if binary, ok := b.built[pkg]; ok {
		return binary
	}
	var flags []string
	if raceEnabled() {
		flags = append(flags, "-race")
	}
	if err := readSources(ctx, pkg, flags); err != nil {
		t.Fatalf("build %s: %v", pkg, err)
	}
	if b.dir == "" {
		dir, err := os.MkdirTemp("", "testkit-binaries-")
		if err != nil {
			t.Fatalf("build %s: %v", pkg, err)
		}
		b.dir, b.built = dir, map[string]string{}
	}
	// Each binary has a directory of its own and is named after its package.
	abs, err := filepath.Abs(pkg)
	if err != nil {
		t.Fatalf("build %s: %v", pkg, err)
	}
	binary := filepath.Join(b.dir, strconv.Itoa(len(b.built)), filepath.Base(abs))
	build := exec.CommandContext(ctx, "go", append(append([]string{"build"}, flags...), "-o", binary, pkg)...)
	var stderr bytes.Buffer
	build.Stderr = &stderr
	if err := build.Run(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, &stderr)
	}
	b.built[pkg] = binary
	return binary
}

// Close removes the binaries built, unless ctx is already done.
func (b *Binaries) Close(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dir == "" {
		return nil
	}
	err := os.RemoveAll(b.dir)
	b.dir, b.built = "", nil
	return err
}

// raceEnabled reports whether the running test binary was built with -race.
func raceEnabled() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "-race" {
			return s.Value == "true"
		}
	}
	return false
}

// sourcesTemplate lists, for each package of the main module that pkg is
// or imports, its directory and each file it is built from relative to it,
// separated by a tab, then the module's go.mod.
const sourcesTemplate = `{{if and .Module .Module.Main}}` +
	`{{range .GoFiles}}{{$.Dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .CgoFiles}}{{$.Dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{range .EmbedFiles}}{{$.Dir}}{{"\t"}}{{.}}{{"\n"}}{{end}}` +
	`{{.Module.GoMod}}{{"\n"}}{{end}}`

// readSources reads the files pkg is built from in the main module, every
// directory from a package's own down to each of its files, and go.mod and
// go.sum. go test keys a directory read by its entries, so a file or
// directory added there, such as one under a directory a //go:embed
// pattern names, runs the test again.
func readSources(ctx context.Context, pkg string, flags []string) error {
	list := exec.CommandContext(ctx, "go", append(append([]string{"list", "-deps"}, flags...), "-f", sourcesTemplate, pkg)...)
	var stderr bytes.Buffer
	list.Stderr = &stderr
	out, err := list.Output()
	if err != nil {
		return fmt.Errorf("go list: %w\n%s", err, &stderr)
	}
	read := map[string]bool{}
	readDir := func(dir string) error {
		if read[dir] {
			return nil
		}
		read[dir] = true
		_, err := os.ReadDir(dir)
		return err
	}
	for _, line := range strings.Split(string(out), "\n") {
		dir, file, ok := strings.Cut(line, "\t")
		if !ok { // go.mod, or the empty last line
			if line != "" && !read[line] {
				read[line] = true
				if _, err := os.ReadFile(line); err != nil {
					return err
				}
				_, _ = os.ReadFile(filepath.Join(filepath.Dir(line), "go.sum")) // a module may have none
			}
			continue
		}
		if _, err := os.ReadFile(filepath.Join(dir, file)); err != nil {
			return err
		}
		for sub := filepath.Dir(file); ; sub = filepath.Dir(sub) {
			if err := readDir(filepath.Join(dir, sub)); err != nil {
				return err
			}
			if sub == "." {
				break
			}
		}
	}
	return nil
}
