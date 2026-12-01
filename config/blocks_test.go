package config_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/config"
)

// composedOptions composes two blocks and forwards nothing to them: the
// pipeline completes and validates every block itself.
type composedOptions struct {
	Name  string       `mapstructure:"name"`
	Front orderOptions `mapstructure:"front"`
	Back  orderOptions `mapstructure:"back"`
}

func (o *composedOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Name, "name", o.Name, "name")
}
func (o *composedOptions) Complete() error { return nil }
func (o *composedOptions) Validate() error { return nil }

func TestLoadValidatesBlocksTheOptionsObjectDoesNotForward(t *testing.T) {
	opts := &composedOptions{Front: orderOptions{Host: "example.com"}}

	err := config.Load(context.Background(), opts, config.Source{})

	require.EqualError(t, err, "invalid config: back: host: must not be empty", "the error names the block of two of one type")
	assert.Equal(t, []string{"complete", "validate"}, opts.Front.calls)
	assert.Equal(t, []string{"complete", "validate"}, opts.Back.calls)
	assert.Equal(t, "example.com:80", opts.Front.Addr)
}

// portBlock is a block whose flag is named after the key it sits under.
type portBlock struct {
	Port  int        `mapstructure:"port"`
	Inner *portBlock `mapstructure:"inner"` // a block inside the block, also driven by the pipeline
	key   string
}

func (o *portBlock) AddFlags(fs *pflag.FlagSet) { fs.IntVar(&o.Port, o.key+".port", o.Port, "port") }
func (o *portBlock) Complete() error            { return nil }
func (o *portBlock) Validate() error {
	if o.Port < 0 {
		return fmt.Errorf("port: invalid value %d", o.Port)
	}
	return nil
}

// groupedOptions holds blocks directly, inside a plain group struct and
// behind pointers, one of them nil.
type groupedOptions struct {
	Name  string     `mapstructure:"name"`
	Plain portBlock  `mapstructure:"plain"`
	Ptr   *portBlock `mapstructure:"ptr"`
	Nil   *portBlock `mapstructure:"nil"`
	Group struct {
		Deep portBlock `mapstructure:"deep"`
	} `mapstructure:"group"`
	Skipped portBlock `mapstructure:"-"`
	hidden  portBlock
}

func (o *groupedOptions) AddFlags(fs *pflag.FlagSet) { fs.StringVar(&o.Name, "name", o.Name, "name") }
func (o *groupedOptions) Complete() error            { return nil }
func (o *groupedOptions) Validate() error            { return nil }

func TestAddFlagsDeclaresTheFlagsOfEveryBlock(t *testing.T) {
	opts := &groupedOptions{
		Plain:   portBlock{key: "plain", Inner: &portBlock{key: "plain.inner"}},
		Ptr:     &portBlock{key: "ptr"},
		Skipped: portBlock{key: "skipped"},
		hidden:  portBlock{key: "hidden"},
	}
	opts.Group.Deep.key = "group.deep"
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)

	config.AddFlags(opts, fs)

	var names []string
	fs.VisitAll(func(f *pflag.Flag) { names = append(names, f.Name) })
	assert.ElementsMatch(t, []string{"name", "plain.port", "plain.inner.port", "ptr.port", "group.deep.port"}, names)
	require.NoError(t, fs.Parse([]string{"--name=n", "--plain.port=1", "--ptr.port=2", "--group.deep.port=3"}))
	require.NoError(t, config.Load(context.Background(), opts, config.Source{Flags: fs}))
	assert.Equal(t, []int{1, 2, 3}, []int{opts.Plain.Port, opts.Ptr.Port, opts.Group.Deep.Port})
	assert.Equal(t, "n", opts.Name)
}

// forwardingOptions forwards to its block the old way, declaring its flag a
// second time.
type forwardingOptions struct {
	Server portBlock `mapstructure:"server"`
}

func (o *forwardingOptions) AddFlags(fs *pflag.FlagSet) { o.Server.AddFlags(fs) }
func (o *forwardingOptions) Complete() error            { return nil }
func (o *forwardingOptions) Validate() error            { return nil }

func TestAddFlagsRejectsAFlagDeclaredTwiceNamingIt(t *testing.T) {
	opts := &forwardingOptions{Server: portBlock{key: "server"}}

	assert.PanicsWithValue(t, `config: flag "server.port" is declared twice; the pipeline declares the flags of every options block, so do not forward AddFlags to blocks`, func() {
		config.AddFlags(opts, pflag.NewFlagSet("test", pflag.ContinueOnError))
	})
}

// sharedOptions reaches one block through two fields.
type sharedOptions struct {
	A *portBlock `mapstructure:"a"`
	B *portBlock `mapstructure:"b"`
}

func (o *sharedOptions) AddFlags(*pflag.FlagSet) {}
func (o *sharedOptions) Complete() error         { return nil }
func (o *sharedOptions) Validate() error         { return nil }

func TestABlockSharedByTwoFieldsIsDrivenOnce(t *testing.T) {
	block := &portBlock{key: "shared"}
	opts := &sharedOptions{A: block, B: block}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)

	config.AddFlags(opts, fs)

	assert.NotNil(t, fs.Lookup("shared.port"))
}

// bundleBlock is a block that holds a block of its own and forwards nothing
// to it.
type bundleBlock struct {
	Label string    `mapstructure:"label"`
	Child portBlock `mapstructure:"child"`
	calls *[]string
}

func (o *bundleBlock) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Label, "bundle.label", o.Label, "label")
}

func (o *bundleBlock) Complete() error {
	*o.calls = append(*o.calls, "bundle complete")
	return nil
}

func (o *bundleBlock) Validate() error {
	*o.calls = append(*o.calls, "bundle validate")
	return nil
}

type nestedOptions struct {
	Bundle bundleBlock `mapstructure:"bundle"`
}

func (o *nestedOptions) AddFlags(*pflag.FlagSet) {}
func (o *nestedOptions) Complete() error         { return nil }
func (o *nestedOptions) Validate() error         { return nil }

func TestPipelineDrivesBlocksInsideBlocks(t *testing.T) {
	var calls []string
	opts := &nestedOptions{Bundle: bundleBlock{calls: &calls, Child: portBlock{key: "bundle.child", Port: -1}}}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)

	config.AddFlags(opts, fs)
	require.NoError(t, fs.Parse([]string{"--bundle.child.port=-2", "--bundle.label=l"}))
	err := config.Load(context.Background(), opts, config.Source{Flags: fs})

	require.EqualError(t, err, "invalid config: bundle.child: port: invalid value -2")
	assert.Equal(t, []string{"bundle complete", "bundle validate"}, calls)
	assert.Equal(t, "l", opts.Bundle.Label)
}

// CountBlock counts its calls and fails completion when told to.
type CountBlock struct {
	Fail  bool `mapstructure:"fail"`
	calls map[string]int
}

func (o *CountBlock) AddFlags(*pflag.FlagSet) { o.calls["AddFlags"]++ }

func (o *CountBlock) Complete() error {
	o.calls["Complete"]++
	if o.Fail {
		return errors.New("fail: completion failed")
	}
	return nil
}

func (o *CountBlock) Validate() error {
	o.calls["Validate"]++
	return nil
}

type twoCountOptions struct {
	Left  CountBlock `mapstructure:"left"`
	Right CountBlock `mapstructure:"right"`
}

func (o *twoCountOptions) AddFlags(*pflag.FlagSet) {}
func (o *twoCountOptions) Complete() error         { return nil }
func (o *twoCountOptions) Validate() error         { return nil }

func TestCompletionErrorsNameTheirBlock(t *testing.T) {
	opts := &twoCountOptions{Left: CountBlock{calls: map[string]int{}}, Right: CountBlock{Fail: true, calls: map[string]int{}}}

	err := config.Load(context.Background(), opts, config.Source{})

	require.EqualError(t, err, "complete config: right: fail: completion failed")
}

// embeddingOptions only embeds a block: Go promotes the block's methods to it.
type embeddingOptions struct {
	CountBlock `mapstructure:",squash"`
}

// overridingOptions embeds a block and declares its own Validate.
type overridingOptions struct {
	CountBlock `mapstructure:",squash"`
	validated  int
}

func (o *overridingOptions) Validate() error {
	o.validated++
	return nil
}

func TestEmbeddedBlockIsDrivenOnce(t *testing.T) {
	t.Run("promoted methods", func(t *testing.T) {
		opts := &embeddingOptions{CountBlock{calls: map[string]int{}}}
		require.NotPanics(t, func() { config.AddFlags(opts, pflag.NewFlagSet("test", pflag.ContinueOnError)) })

		require.NoError(t, config.Load(context.Background(), opts, config.Source{}))

		assert.Equal(t, map[string]int{"AddFlags": 1, "Complete": 1, "Validate": 1}, opts.calls)
	})
	t.Run("own method", func(t *testing.T) {
		opts := &overridingOptions{CountBlock: CountBlock{calls: map[string]int{}}}
		config.AddFlags(opts, pflag.NewFlagSet("test", pflag.ContinueOnError))

		require.NoError(t, config.Load(context.Background(), opts, config.Source{}))

		assert.Equal(t, map[string]int{"AddFlags": 1, "Complete": 1, "Validate": 1}, opts.calls)
		assert.Equal(t, 1, opts.validated)
	})
}
