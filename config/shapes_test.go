package config_test

import (
	"context"
	"errors"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/config"
)

// Probe is a block that records its calls and rejects itself when Bad.
type Probe struct {
	Bad  bool `mapstructure:"bad"`
	hits *[]string
}

func newProbe(bad bool) Probe { return Probe{Bad: bad, hits: &[]string{}} }

func (p *Probe) AddFlags(*pflag.FlagSet) { *p.hits = append(*p.hits, "AddFlags") }

func (p *Probe) Complete() error {
	*p.hits = append(*p.hits, "Complete")
	return nil
}

func (p *Probe) Validate() error {
	*p.hits = append(*p.hits, "Validate")
	if p.Bad {
		return errors.New("rejected")
	}
	return nil
}

// Level is a block whose type is not a struct.
type Level int

func (l *Level) AddFlags(fs *pflag.FlagSet) { fs.IntVar((*int)(l), "level", int(*l), "level") }
func (l *Level) Complete() error            { return nil }

func (l *Level) Validate() error {
	if *l < 0 {
		return errors.New("rejected")
	}
	return nil
}

// Partial has two of the three methods of a block.
type Partial struct{}

func (Partial) Complete() error { return nil }
func (Partial) Validate() error { return errors.New("rejected") }

// Bundle is a block holding a block.
type Bundle struct {
	Inner Probe `mapstructure:"inner"`
	hits  *[]string
}

func (b *Bundle) AddFlags(*pflag.FlagSet) {}
func (b *Bundle) Complete() error         { return nil }
func (b *Bundle) Validate() error {
	*b.hits = append(*b.hits, "Validate")
	return nil
}

// Group is not a block; it embeds one.
type Group struct {
	Probe
}

// root wraps fields into an options object whose own methods do nothing,
// except Validate, which fails when Guard is set.
type root[F any] struct {
	F     F `mapstructure:",squash"`
	Guard bool
}

func (r *root[F]) AddFlags(*pflag.FlagSet) {}
func (r *root[F]) Complete() error         { return nil }
func (r *root[F]) Validate() error {
	if r.Guard {
		return errors.New("guard: rejected")
	}
	return nil
}

type shape struct {
	name string
	opts config.Options
	// Either the options are rejected, naming the block…
	wantShapeErr string
	// …or the bad block is driven: Load fails with wantErr and each probe
	// saw every phase once.
	wantErr string
	probes  []*Probe
}

func shapes() []shape {
	value := &root[struct {
		B Probe `mapstructure:"b"`
	}]{}
	value.F.B = newProbe(true)

	pointer := &root[struct {
		B *Probe `mapstructure:"b"`
	}]{}
	pointer.F.B = &Probe{Bad: true, hits: &[]string{}}

	nilPointer := &root[struct {
		B *Probe `mapstructure:"b"`
	}]{}

	level := Level(-1)
	nonStruct := &root[struct {
		B *Level `mapstructure:"b"`
	}]{}
	nonStruct.F.B = &level

	nonStructValue := &root[struct {
		C Level `mapstructure:"c"`
	}]{}
	nonStructValue.F.C = -1

	nested := &root[struct {
		B Bundle `mapstructure:"b"`
	}]{}
	nested.F.B = Bundle{Inner: newProbe(true), hits: &[]string{}}

	embedded := &root[Group]{}
	embedded.F.Probe = newProbe(false)

	embeddedInBlock := &root[struct {
		G Group `mapstructure:"g"`
	}]{Guard: true}

	shared := &Probe{Bad: true, hits: &[]string{}}
	duplicate := &root[struct {
		A *Probe `mapstructure:"a"`
		B *Probe `mapstructure:"b"`
	}]{}
	duplicate.F.A, duplicate.F.B = shared, shared

	sameType := &root[struct {
		A Probe `mapstructure:"a"`
		B Probe `mapstructure:"b"`
	}]{}
	sameType.F.A, sameType.F.B = newProbe(false), newProbe(true)

	partial := &root[struct {
		B Partial `mapstructure:"b"`
	}]{}

	unexported := &root[struct {
		b Probe
	}]{}

	ignored := &root[struct {
		B Probe `mapstructure:"-"`
	}]{}

	inSlice := &root[struct {
		B []Probe `mapstructure:"b"`
	}]{}

	badLevel := Level(-1)
	inAny := &root[struct {
		B any `mapstructure:"b"`
	}]{}
	inAny.F.B = &badLevel

	inOptions := &root[struct {
		B config.Options `mapstructure:"b"`
	}]{}
	inOptions.F.B = &badLevel

	nilInterfaces := &root[struct {
		A any            `mapstructure:"a"`
		B config.Options `mapstructure:"b"`
		C any            `mapstructure:"c"`
	}]{}
	nilInterfaces.F.C = 7

	squashedEmbedded := &root[struct {
		Probe `mapstructure:",squash"`
	}]{}
	squashedEmbedded.F.Probe = newProbe(false)

	hiddenGroup := &root[struct {
		g struct {
			B Probe `mapstructure:"b"`
		}
	}]{}

	inArray := &root[struct {
		B [1]Probe `mapstructure:"b"`
	}]{}

	inMap := &root[struct {
		B map[string]Probe `mapstructure:"b"`
	}]{}

	optionsSlice := &root[struct {
		Items []config.Options `mapstructure:"items"`
	}]{}

	optionsMap := &root[struct {
		Items map[string]config.Options `mapstructure:"items"`
	}]{}

	anyMapLevel := Level(-1)
	blockInAnyMap := &root[struct {
		Items map[string]any `mapstructure:"items"`
	}]{}
	blockInAnyMap.F.Items = map[string]any{"port": &anyMapLevel}

	blockInAnySlice := &root[struct {
		Items []any `mapstructure:"items"`
	}]{}
	blockInAnySlice.F.Items = []any{1, []any{newProbe(false)}}

	plainContainers := &root[struct {
		M map[string]any `mapstructure:"m"`
		S []any          `mapstructure:"s"`
	}]{}
	plainContainers.F.M = map[string]any{"a": 1, "b": []any{"x"}}
	plainContainers.F.S = []any{map[string]any{"k": "v"}}

	embeddedInterface := &embeddedOptionsInterface{}

	nilGroup := &root[struct {
		G *struct {
			B Probe `mapstructure:"b"`
		} `mapstructure:"g"`
	}]{}

	return []shape{
		{name: "value", opts: value, wantErr: "invalid config: b: rejected", probes: []*Probe{&value.F.B}},
		{name: "pointer", opts: pointer, wantErr: "invalid config: b: rejected", probes: []*Probe{pointer.F.B}},
		{name: "nil pointer", opts: nilPointer, wantShapeErr: "b: nil options block"},
		{name: "pointer to a non-struct", opts: nonStruct, wantErr: "invalid config: b: rejected"},
		{name: "non-struct value", opts: nonStructValue, wantErr: "invalid config: c: rejected"},
		{name: "nested", opts: nested, wantErr: "invalid config: b.inner: rejected", probes: []*Probe{&nested.F.B.Inner}},
		{name: "embedded in the options object", opts: embedded, wantShapeErr: "probe: embedded options block"},
		{name: "embedded in a group", opts: embeddedInBlock, wantShapeErr: "g.probe: embedded options block"},
		{name: "one block in two fields", opts: duplicate, wantErr: "invalid config: a: rejected", probes: []*Probe{shared}},
		{name: "two blocks of one type", opts: sameType, wantErr: "invalid config: b: rejected", probes: []*Probe{&sameType.F.A, &sameType.F.B}},
		{name: "some of the methods", opts: partial, wantShapeErr: "b: config_test.Partial has Complete, Validate but not AddFlags"},
		{name: "unexported field", opts: unexported, wantShapeErr: "b: unexported field holds an options block"},
		{name: "field tagged -", opts: ignored, wantShapeErr: `b: field tagged mapstructure:"-" holds an options block`},
		{name: "in a slice", opts: inSlice, wantShapeErr: "b: options blocks in a slice are not supported"},
		{name: "in an array", opts: inArray, wantShapeErr: "b: options blocks in a array are not supported"},
		{name: "in a map", opts: inMap, wantShapeErr: "b: options blocks in a map are not supported"},
		{name: "in an any field", opts: inAny, wantShapeErr: "b: field of interface type holds an options block"},
		{name: "in a config.Options field", opts: inOptions, wantShapeErr: "b: field of interface type holds an options block"},
		{name: "nil and non-block interfaces", opts: nilInterfaces},
		{name: "slice of config.Options, empty", opts: optionsSlice, wantShapeErr: "items: options blocks in a slice are not supported"},
		{name: "map of config.Options, empty", opts: optionsMap, wantShapeErr: "items: options blocks in a map are not supported"},
		{name: "block held in a map of any", opts: blockInAnyMap, wantShapeErr: "items: options blocks in a map are not supported"},
		{name: "block nested in a slice of any", opts: blockInAnySlice, wantShapeErr: "items: options blocks in a slice are not supported"},
		{name: "containers of plain values", opts: plainContainers},
		{name: "embedded config.Options interface, nil", opts: embeddedInterface, wantShapeErr: "options: embedded options block"},
		{name: "embedded with squash", opts: squashedEmbedded, wantShapeErr: "probe: embedded options block"},
		{name: "exported block in an unexported group", opts: hiddenGroup, wantShapeErr: "g: unexported field holds options blocks"},
		{name: "nil pointer to a group of blocks", opts: nilGroup, wantShapeErr: "g: nil pointer to a struct holding options blocks"},
	}
}

// Every shape of block is either driven and validated, or rejected at
// start-up naming the block: none is skipped silently.
func TestEveryBlockShapeIsDrivenOrRejected(t *testing.T) {
	for _, s := range shapes() {
		t.Run(s.name, func(t *testing.T) {
			addErr := config.AddFlags(s.opts, pflag.NewFlagSet("test", pflag.ContinueOnError))
			loadErr := config.Load(context.Background(), s.opts, config.Source{})

			if s.wantShapeErr != "" {
				require.Error(t, addErr)
				assert.Contains(t, addErr.Error(), s.wantShapeErr)
				require.Error(t, loadErr)
				assert.Contains(t, loadErr.Error(), s.wantShapeErr)
				return
			}
			require.NoError(t, addErr)
			if s.wantErr == "" {
				require.NoError(t, loadErr)
				return
			}
			require.EqualError(t, loadErr, s.wantErr)
			for _, p := range s.probes {
				assert.Equal(t, []string{"AddFlags", "Complete", "Validate"}, *p.hits)
			}
		})
	}
}

// The options object's own Validate runs alongside its blocks'.
func TestOptionsObjectValidateRunsWithBlocks(t *testing.T) {
	opts := &root[struct {
		B Probe `mapstructure:"b"`
	}]{Guard: true}
	opts.F.B = newProbe(true)
	require.NoError(t, config.AddFlags(opts, pflag.NewFlagSet("test", pflag.ContinueOnError)))

	err := config.Load(context.Background(), opts, config.Source{})

	assert.EqualError(t, err, "invalid config: b: rejected\nguard: rejected")
}

// Guard lends its Validate to whatever embeds it.
type Guard struct{}

func (Guard) Validate() error { return errors.New("guard: rejected") }

// guardedOptions takes its Validate from the embedded Guard.
type guardedOptions struct {
	Guard
	B *Level `mapstructure:"b"`
}

func (o *guardedOptions) AddFlags(*pflag.FlagSet) {}
func (o *guardedOptions) Complete() error         { return nil }

func TestPromotedMethodsOfTheOptionsObjectRun(t *testing.T) {
	level := Level(0)
	opts := &guardedOptions{B: &level}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	require.NoError(t, config.AddFlags(opts, fs))
	require.NoError(t, fs.Parse([]string{"--level=-3"}))

	err := config.Load(context.Background(), opts, config.Source{Flags: fs})

	assert.EqualError(t, err, "invalid config: b: rejected\nguard: rejected", "the non-struct block took its flag and was validated, and so was the options object")
	assert.Equal(t, Level(-3), level)
}

// embeddedOptionsInterface takes all its methods from an embedded, nil,
// config.Options.
type embeddedOptionsInterface struct {
	config.Options
}

// Endpoint is a block that rejects a negative port.
type Endpoint struct {
	Port int `mapstructure:"port"`
}

func (e *Endpoint) AddFlags(*pflag.FlagSet) {}
func (e *Endpoint) Complete() error         { return nil }
func (e *Endpoint) Validate() error {
	if e.Port < 0 {
		return errors.New("negative port")
	}
	return nil
}

// replacingOptions swaps its block for another in Complete.
type replacingOptions struct {
	Endpoint *Endpoint `mapstructure:"endpoint"`
}

func (o *replacingOptions) AddFlags(*pflag.FlagSet) {}
func (o *replacingOptions) Complete() error {
	o.Endpoint = &Endpoint{Port: -1}
	return nil
}
func (o *replacingOptions) Validate() error { return nil }

// replacedToNilOptions drops its block in Complete.
type replacedToNilOptions struct {
	Endpoint *Endpoint `mapstructure:"endpoint"`
}

func (o *replacedToNilOptions) AddFlags(*pflag.FlagSet) {}
func (o *replacedToNilOptions) Complete() error {
	o.Endpoint = nil
	return nil
}
func (o *replacedToNilOptions) Validate() error { return nil }

// decodingOptions swaps its block for another while it is decoded.
type decodingOptions struct {
	Endpoint *Endpoint `mapstructure:"endpoint"`
}

func (o *decodingOptions) UnmarshalMapstructure(any) error {
	o.Endpoint = &Endpoint{Port: -1}
	return nil
}
func (o *decodingOptions) AddFlags(*pflag.FlagSet) {}
func (o *decodingOptions) Complete() error         { return nil }
func (o *decodingOptions) Validate() error         { return nil }

// Each phase drives the blocks the options object holds at that moment, so
// the block that takes effect is the one validated.
func TestValidateSeesTheBlocksCompleteLeaves(t *testing.T) {
	t.Run("replaced", func(t *testing.T) {
		opts := &replacingOptions{Endpoint: &Endpoint{Port: 80}}

		err := config.Load(context.Background(), opts, config.Source{})

		assert.EqualError(t, err, "invalid config: endpoint: negative port")
	})
	t.Run("replaced while decoding", func(t *testing.T) {
		opts := &decodingOptions{Endpoint: &Endpoint{Port: 80}}

		err := config.Load(context.Background(), opts, config.Source{})

		assert.EqualError(t, err, "invalid config: endpoint: negative port")
	})
	t.Run("set to nil", func(t *testing.T) {
		opts := &replacedToNilOptions{Endpoint: &Endpoint{Port: 80}}

		err := config.Load(context.Background(), opts, config.Source{})

		assert.EqualError(t, err, "invalid options object: endpoint: nil options block; set it before start-up")
	})
}

type shortA struct{ On bool }

func (o *shortA) AddFlags(fs *pflag.FlagSet) { fs.BoolVarP(&o.On, "one", "x", false, "one") }
func (o *shortA) Complete() error            { return nil }
func (o *shortA) Validate() error            { return nil }

type shortB struct{ On bool }

func (o *shortB) AddFlags(fs *pflag.FlagSet) { fs.BoolVarP(&o.On, "two", "x", false, "two") }
func (o *shortB) Complete() error            { return nil }
func (o *shortB) Validate() error            { return nil }

func TestAddFlagsRejectsAShorthandDeclaredTwiceNamingIt(t *testing.T) {
	opts := &root[struct {
		A shortA `mapstructure:"a"`
		B shortB `mapstructure:"b"`
	}]{}

	err := config.AddFlags(opts, pflag.NewFlagSet("test", pflag.ContinueOnError))

	assert.EqualError(t, err, `flag shorthand "x" of "two" is declared twice, also by "one"`)
}
