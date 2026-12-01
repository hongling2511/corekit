package main

import (
	"context"
	"flag"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/hongling2511/corekit/app"
	"github.com/hongling2511/corekit/middleware"
	"github.com/hongling2511/corekit/testkit"
)

// miswiredEnv, set in the environment of this test binary, makes
// TestMiswiredSample run as the sample assembled the way it names, with the
// command line after the test flags, and exit with the sample's exit code.
const miswiredEnv = "COREKIT_SAMPLE_MISWIRED"

func TestMiswiredSample(t *testing.T) {
	how := os.Getenv(miswiredEnv)
	if how == "" {
		t.Skip("runs only as the process TestEnabledMiddlewaresWithoutTheBlocksRegistryFailStartup starts")
	}
	opts := newOptions()
	switch how {
	case "no-registry":
		opts.Middleware = *middleware.NewOptions()
	case "registry-on-a-copy":
		m := middleware.NewOptions()
		middleware.NewRegistry(m)
		opts.Middleware = *m
	default:
		t.Fatalf("unknown %s=%q", miswiredEnv, how)
	}
	os.Exit(app.New("sample", opts).Run(context.Background(), flag.Args()))
}

// The middleware names are checked at start-up only against the registry
// made for the block the options object holds; a sample assembled without
// it fails start-up instead of letting the names through.
func TestEnabledMiddlewaresWithoutTheBlocksRegistryFailStartup(t *testing.T) {
	tests := []struct {
		how  string
		want string
	}{
		{
			how:  "no-registry",
			want: "sample: invalid config: middleware.enabled: no middleware registry checks the names; make one with middleware.NewRegistry on this block before the configuration loads\n",
		},
		{
			how:  "registry-on-a-copy",
			want: "sample: invalid config: middleware.enabled: the middleware registry was made for another copy of this block; make it with middleware.NewRegistry on the block the options object holds\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.how, func(t *testing.T) {
			// TMPDIR keeps the temporary files of the process's TestMain,
			// which exits without cleaning up, inside this test's own.
			env := []string{miswiredEnv + "=" + tt.how, "TMPDIR=" + t.TempDir()}

			r := testkit.Run(t.Context(), t, os.Args[0], env, "-test.run=^TestMiswiredSample$", "version", "--middleware.enabled=cors")

			assert.Equal(t, 1, r.Code)
			assert.Equal(t, tt.want, r.Stderr)
			assert.Empty(t, r.Stdout, "the subcommand must not run")
		})
	}
}
