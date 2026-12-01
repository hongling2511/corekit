package middleware_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/middleware"
)

func TestOptionsValidateChecksNamesAgainstItsRegistry(t *testing.T) {
	opts := middleware.NewOptions()
	opts.Enabled = []string{"cors", "bogus"}
	require.NoError(t, opts.Validate(), "without a registry, names are checked when the middlewares are built")

	middleware.NewRegistry(opts)

	assert.EqualError(t, opts.Validate(), `middleware.enabled: unknown middleware "bogus"`)
}
