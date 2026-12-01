package main

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/middleware"
)

// runOptions runs the sample's start-up pipeline in process on opts and
// returns its exit code and stderr.
func runOptions(t *testing.T, opts *Options, args ...string) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	code := app.New("sample", opts).Run(context.Background(), args)
	os.Stderr = orig
	_ = w.Close()
	return code, <-done
}

// The middleware names are checked at start-up only against the registry
// made for the block the options object holds; a sample assembled without
// it fails start-up instead of letting the names through.
func TestEnabledMiddlewaresWithoutTheBlocksRegistryFailStartup(t *testing.T) {
	tests := []struct {
		desc  string
		setup func(o *Options)
		want  string
	}{
		{
			desc:  "no registry",
			setup: func(o *Options) { o.Middleware = *middleware.NewOptions() },
			want:  "sample: invalid config: middleware.enabled: no middleware registry checks the names; make one with middleware.NewRegistry on this block before the configuration loads\n",
		},
		{
			desc: "registry made for another copy",
			setup: func(o *Options) {
				m := middleware.NewOptions()
				middleware.NewRegistry(m)
				o.Middleware = *m
			},
			want: "sample: invalid config: middleware.enabled: the middleware registry was made for another copy of this block; make it with middleware.NewRegistry on the block the options object holds\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			opts := newOptions()
			tt.setup(opts)

			code, stderr := runOptions(t, opts, "version", "--middleware.enabled=cors")

			assert.Equal(t, 1, code)
			assert.Equal(t, tt.want, stderr)
		})
	}
}

func TestEnabledMiddlewaresCheckedAgainstTheSamplesRegistry(t *testing.T) {
	code, stderr := runOptions(t, newOptions(), "version", "--middleware.enabled=cors,bogus")

	assert.Equal(t, 1, code)
	assert.Equal(t, "sample: invalid config: middleware.enabled: unknown middleware \"bogus\"\n", stderr)
}
