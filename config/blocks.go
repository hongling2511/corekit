package config

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/spf13/pflag"
)

var optionsType = reflect.TypeFor[Options]()

// blocks returns the options blocks of opts (a pointer to a struct), in
// field order: the fields whose pointer implements Options, each block once
// even when two fields hold it. Structs that are not blocks are searched for
// blocks, also behind a non-nil pointer; a block is not, because it handles
// its own inside.
func blocks(opts any) []Options {
	var found []Options
	if v := reflect.ValueOf(opts); v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct {
		walkBlocks(v.Elem(), &found, map[uintptr]bool{})
	}
	var out []Options
	seen := map[Options]bool{}
	for _, b := range found {
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	return out
}

func walkBlocks(v reflect.Value, out *[]Options, onPath map[uintptr]bool) {
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if name, _ := tagParts(f); !f.IsExported() || name == "-" {
			continue
		}
		fv := v.Field(i)
		switch {
		case fv.Kind() == reflect.Struct && reflect.PointerTo(fv.Type()).Implements(optionsType):
			*out = append(*out, fv.Addr().Interface().(Options))
		case fv.Kind() == reflect.Pointer && fv.Type().Implements(optionsType) && !fv.IsNil():
			*out = append(*out, fv.Interface().(Options))
		case fv.Kind() == reflect.Struct:
			walkBlocks(fv, out, onPath)
		case fv.Kind() == reflect.Pointer && fv.Type().Elem().Kind() == reflect.Struct && !fv.IsNil() && !onPath[fv.Pointer()]:
			onPath[fv.Pointer()] = true
			walkBlocks(fv.Elem(), out, onPath)
			delete(onPath, fv.Pointer())
		}
	}
}

// AddFlags declares on fs the flags of every block of opts, then those of
// opts itself. A block is a field of opts whose pointer implements Options,
// also inside a struct field that is not a block and behind a non-nil
// pointer; fields that are unexported or tagged mapstructure:"-", slices,
// maps and interfaces are not searched, and a block is not searched for
// blocks, because its own methods handle its inside. A pointer block that is
// nil here has no flags, even if decoding fills it later. Load completes and
// validates the blocks, so opts' own methods handle only its fields outside
// them. A flag declared twice, as when opts still forwards AddFlags to a
// block, is a programming error and panics, naming the flag.
func AddFlags(opts Options, fs *pflag.FlagSet) {
	for _, b := range blocks(opts) {
		addFlags(fs, b.AddFlags)
	}
	addFlags(fs, opts.AddFlags)
}

// addFlags declares the flags add declares onto fs, rejecting a flag fs
// already has.
func addFlags(fs *pflag.FlagSet, add func(*pflag.FlagSet)) {
	own := pflag.NewFlagSet("", pflag.ContinueOnError)
	add(own)
	own.VisitAll(func(f *pflag.Flag) {
		if fs.Lookup(f.Name) != nil {
			panic(fmt.Sprintf("config: flag %q is declared twice; the pipeline declares the flags of every options block, so do not forward AddFlags to blocks", f.Name))
		}
		fs.AddFlag(f)
	})
}

// complete completes every block of opts, then opts itself.
func complete(opts Options) error {
	var errs []error
	for _, b := range blocks(opts) {
		errs = append(errs, b.Complete())
	}
	return errors.Join(append(errs, opts.Complete())...)
}

// validate validates every block of opts, then opts itself.
func validate(opts Options) error {
	var errs []error
	for _, b := range blocks(opts) {
		errs = append(errs, b.Validate())
	}
	return errors.Join(append(errs, opts.Validate())...)
}
