package config

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/pflag"
)

// AddFlags declares on fs the flags of every block of opts, then those of
// opts itself.
//
// A block is a field whose pointer implements Options, at any depth: inside
// a block, inside a struct field that is not a block and behind a non-nil
// pointer. Fields that are unexported or tagged mapstructure:"-", slices,
// maps and interfaces are not searched. Every block is driven once, after
// the blocks inside it, so a block's own methods handle only its fields
// outside them; a method a struct only inherits from an embedded block is
// not called a second time. A pointer block that is nil here has no flags,
// even if decoding fills it later. Load completes and validates the same
// blocks in the same order.
//
// A flag declared twice, as when opts still forwards AddFlags to a block,
// is a programming error and panics, naming the flag.
func AddFlags(opts Options, fs *pflag.FlagSet) {
	for _, b := range blocks(opts) {
		if b.calls["AddFlags"] {
			addFlags(fs, b.opts.AddFlags)
		}
	}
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

// complete completes every block of opts and opts itself, blocks first.
func complete(opts Options) error {
	var errs []error
	for _, b := range blocks(opts) {
		if b.calls["Complete"] {
			errs = append(errs, attribute(b.path, b.opts.Complete()))
		}
	}
	return errors.Join(errs...)
}

// validate validates every block of opts and opts itself, blocks first.
func validate(opts Options) error {
	var errs []error
	for _, b := range blocks(opts) {
		if b.calls["Validate"] {
			errs = append(errs, attribute(b.path, b.opts.Validate()))
		}
	}
	return errors.Join(errs...)
}

// block is one options block to drive: opts itself (path "") or a block
// inside it.
type block struct {
	path  string          // dotted configuration key of the block
	opts  Options         // the block
	calls map[string]bool // the methods to call: the block's own, not ones inherited from an embedded block
}

// blocks returns the blocks of opts (a pointer to a struct) and opts itself
// last, each block after the blocks inside it and once, even when two fields
// hold it.
func blocks(opts Options) []block {
	var out []block
	v := reflect.ValueOf(opts)
	if v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct {
		walkBlock(v, "", &out, map[Options]bool{}, map[uintptr]bool{})
	}
	return out
}

// walkBlock appends the blocks inside the block p (a pointer to a struct)
// and then p itself.
func walkBlock(p reflect.Value, path string, out *[]block, seen map[Options]bool, onPath map[uintptr]bool) {
	o := p.Interface().(Options)
	if seen[o] {
		return
	}
	seen[o] = true
	embedded := walkFields(p.Elem(), path, out, seen, onPath)
	calls := map[string]bool{}
	for _, name := range []string{"AddFlags", "Complete", "Validate"} {
		calls[name] = !embedded || !inherited(p.Type(), name)
	}
	*out = append(*out, block{path: path, opts: o, calls: calls})
}

// walkFields appends the blocks in the fields of the struct v, whose key is
// path. It reports whether v embeds a block.
func walkFields(v reflect.Value, path string, out *[]block, seen map[Options]bool, onPath map[uintptr]bool) (embedsBlock bool) {
	for _, f := range structFields(v.Type()) {
		if len(f.index) > 1 {
			continue // inside a squashed struct, which is walked as a whole below
		}
		fv := v.Field(f.index[0])
		sf := v.Type().Field(f.index[0])
		embedsBlock = walkField(fv, join(path, f.key), sf.Anonymous, out, seen, onPath) || embedsBlock
	}
	for i := range v.NumField() {
		sf := v.Type().Field(i)
		if name, opts := tagParts(sf); sf.IsExported() && name != "-" && slices.Contains(opts, "squash") && sf.Type.Kind() == reflect.Struct {
			embedsBlock = walkField(v.Field(i), path, sf.Anonymous, out, seen, onPath) || embedsBlock
		}
	}
	return embedsBlock
}

// walkField appends the blocks in the field fv, whose key is path. It reports
// whether fv is an embedded block.
func walkField(fv reflect.Value, path string, anonymous bool, out *[]block, seen map[Options]bool, onPath map[uintptr]bool) bool {
	optionsType := reflect.TypeFor[Options]()
	switch {
	case fv.Kind() == reflect.Struct && reflect.PointerTo(fv.Type()).Implements(optionsType):
		walkBlock(fv.Addr(), path, out, seen, onPath)
		return anonymous
	case fv.Kind() == reflect.Struct:
		walkFields(fv, path, out, seen, onPath)
	case fv.Kind() == reflect.Pointer && fv.Type().Elem().Kind() == reflect.Struct && !fv.IsNil() && !onPath[fv.Pointer()]:
		onPath[fv.Pointer()] = true
		defer delete(onPath, fv.Pointer())
		if fv.Type().Implements(optionsType) {
			walkBlock(fv, path, out, seen, onPath)
			return anonymous
		}
		walkFields(fv.Elem(), path, out, seen, onPath)
	}
	return false
}

// inherited reports whether the method name of the pointer type t is one
// its struct only inherits from an embedded field: the compiler generates
// it, and the struct does not declare it on itself either.
func inherited(t reflect.Type, name string) bool {
	return generated(t, name) && generated(t.Elem(), name)
}

// generated reports whether t has no method name or only one the compiler
// generated.
func generated(t reflect.Type, name string) bool {
	m, ok := t.MethodByName(name)
	if !ok {
		return true
	}
	pc := m.Func.Pointer()
	file, _ := runtime.FuncForPC(pc).FileLine(pc)
	return file == "<autogenerated>"
}

// attribute names the block at path in each error of err that does not
// already start with the block's key, so two blocks of one type can be told
// apart. The errors of opts itself (path "") are left as they are.
func attribute(path string, err error) error {
	if err == nil || path == "" {
		return err
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok && isJoin(err, j.Unwrap()) {
		errs := j.Unwrap()
		out := make([]error, 0, len(errs))
		for _, e := range errs {
			out = append(out, attribute(path, e))
		}
		return errors.Join(out...)
	}
	if strings.HasPrefix(err.Error(), path+".") {
		return err
	}
	return fmt.Errorf("%s: %w", path, err)
}

// isJoin reports whether err's text is only its errors' texts joined by
// newlines, as errors.Join makes it.
func isJoin(err error, errs []error) bool {
	texts := make([]string, 0, len(errs))
	for _, e := range errs {
		if e != nil {
			texts = append(texts, e.Error())
		}
	}
	return err.Error() == strings.Join(texts, "\n")
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
