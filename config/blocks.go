package config

import (
	"errors"
	"reflect"

	"github.com/spf13/pflag"
)

var optionsType = reflect.TypeFor[Options]()

// blocks returns the options blocks of opts (a pointer to a struct), in
// field order: the fields whose pointer implements Options. Structs that
// are not blocks are searched for blocks, also behind a non-nil pointer; a
// block is not, because it handles its own inside.
func blocks(opts any) []Options {
	var out []Options
	if v := reflect.ValueOf(opts); v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct {
		walkBlocks(v.Elem(), &out, map[uintptr]bool{})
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
// pointer; fields that are unexported or tagged mapstructure:"-" are not
// searched, and a block is not searched for blocks, because its own methods
// handle its inside. Load completes and validates the same blocks, so opts'
// own methods handle only its fields outside the blocks.
func AddFlags(opts Options, fs *pflag.FlagSet) {
	for _, b := range blocks(opts) {
		b.AddFlags(fs)
	}
	opts.AddFlags(fs)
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
