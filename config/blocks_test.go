package config_test

import (
	"context"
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

	require.EqualError(t, err, "invalid config: host: must not be empty")
	assert.Equal(t, []string{"complete", "validate"}, opts.Front.calls)
	assert.Equal(t, []string{"complete", "validate"}, opts.Back.calls)
	assert.Equal(t, "example.com:80", opts.Front.Addr)
}

// portBlock is a block whose flag is named after the key it sits under.
type portBlock struct {
	Port  int        `mapstructure:"port"`
	Inner *portBlock `mapstructure:"inner"` // the block's own business; never reached by the pipeline
	key   string
}

func (o *portBlock) AddFlags(fs *pflag.FlagSet) { fs.IntVar(&o.Port, o.key+".port", o.Port, "port") }
func (o *portBlock) Complete() error            { return nil }
func (o *portBlock) Validate() error            { return nil }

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
	assert.ElementsMatch(t, []string{"name", "plain.port", "ptr.port", "group.deep.port"}, names)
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
