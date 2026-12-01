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
	middleware.NewRegistry(opts)

	assert.EqualError(t, opts.Validate(), `middleware.enabled: unknown middleware "bogus"`)
}

func TestOptionsValidateRejectsEnabledNamesItCannotCheck(t *testing.T) {
	t.Run("no registry", func(t *testing.T) {
		opts := middleware.NewOptions()
		require.NoError(t, opts.Validate(), "nothing enabled, nothing to check")
		opts.Enabled = []string{"cors"}

		assert.EqualError(t, opts.Validate(), "middleware.enabled: no middleware registry checks the names; make one with middleware.NewRegistry on this block before the configuration loads")
	})
	t.Run("registry made for another copy", func(t *testing.T) {
		made := middleware.NewOptions()
		middleware.NewRegistry(made)
		opts := *made
		opts.Enabled = []string{"bogus"}

		assert.EqualError(t, opts.Validate(), "middleware.enabled: the middleware registry was made for another copy of this block; make it with middleware.NewRegistry on the block the options object holds")
	})
}
