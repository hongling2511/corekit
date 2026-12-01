package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/pflag"
)

// AddFlags declares on fs the flags of every options block of opts and of
// opts itself, in the order Load completes and validates them.
//
// A block is a field whose type, or a pointer to it, implements Options: a
// struct or any other type. Blocks are found at any depth: inside a block,
// inside a struct field that is not a block and behind a non-nil pointer to
// one. Every block is driven once, after the blocks inside it, even when two
// fields hold it, and opts itself is driven last; so a block's own methods,
// like opts', handle only its fields outside the blocks inside it.
//
// No block is skipped silently. AddFlags and Load reject, naming the
// field, a block that is a nil pointer, sits behind a nil pointer, in a
// slice, array or map (whose element type declares Options, or whose values
// hold a block) or in an interface field (by the value it holds; a nil
// interface holds none), is embedded (also as a config.Options interface),
// or is in a field that is unexported or
// tagged mapstructure:"-", also inside a struct there; and a named field
// whose type has some but not all of the methods of Options (an embedded
// one lends them to its parent). Load finds the blocks again before every
// phase, so it completes and validates the blocks opts holds once decoding
// and Complete have run. A flag or shorthand declared twice, as when a
// block's parent still forwards AddFlags to it, is an error naming the flag.
func AddFlags(opts Options, fs *pflag.FlagSet) error {
	blocks, err := plan(opts)
	if err != nil {
		return err
	}
	for _, b := range blocks {
		if err := addFlags(fs, b.opts.AddFlags); err != nil {
			return err
		}
	}
	return nil
}

// addFlags declares the flags add declares onto fs, rejecting a flag fs
// already has.
func addFlags(fs *pflag.FlagSet, add func(*pflag.FlagSet)) error {
	own := pflag.NewFlagSet("", pflag.ContinueOnError)
	add(own)
	var err error
	own.VisitAll(func(f *pflag.Flag) {
		if err != nil {
			return
		}
		if fs.Lookup(f.Name) != nil {
			err = fmt.Errorf("flag %q is declared twice; the pipeline declares the flags of every options block, so do not forward AddFlags to blocks", f.Name)
			return
		}
		if f.Shorthand != "" {
			if other := fs.ShorthandLookup(f.Shorthand); other != nil {
				err = fmt.Errorf("flag shorthand %q of %q is declared twice, also by %q", f.Shorthand, f.Name, other.Name)
				return
			}
		}
		fs.AddFlag(f)
	})
	return err
}

// complete completes every block, in order.
func complete(blocks []block) error {
	var errs []error
	for _, b := range blocks {
		errs = append(errs, attribute(b.path, b.opts.Complete()))
	}
	return errors.Join(errs...)
}

// validate validates every block, in order.
func validate(blocks []block) error {
	var errs []error
	for _, b := range blocks {
		errs = append(errs, attribute(b.path, b.opts.Validate()))
	}
	return errors.Join(errs...)
}

// block is one options block to drive: opts itself (path "") or a block
// inside it.
type block struct {
	path string  // dotted configuration key of the block
	opts Options // the block
}

// plan returns the blocks of opts (a pointer to a struct) in the order they
// are driven, opts itself last, or an error naming every block the pipeline
// cannot drive.
func plan(opts Options) ([]block, error) {
	v := reflect.ValueOf(opts)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("options object %T: want a non-nil pointer to a struct", opts)
	}
	p := planner{seen: map[Options]bool{}, onPath: map[uintptr]bool{}}
	p.block(v, "")
	if err := errors.Join(p.errs...); err != nil {
		return nil, fmt.Errorf("invalid options object: %w", err)
	}
	return p.blocks, nil
}

type planner struct {
	blocks []block
	errs   []error
	seen   map[Options]bool // blocks already planned
	onPath map[uintptr]bool // pointers to groups on the current path, to cut cycles
}

func (p *planner) fail(path, format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...)))
}

// block plans the blocks inside the block ptr (a non-nil pointer), then ptr.
func (p *planner) block(ptr reflect.Value, path string) {
	o := ptr.Interface().(Options)
	if p.seen[o] {
		return
	}
	p.seen[o] = true
	if ptr.Elem().Kind() == reflect.Struct {
		p.fields(ptr.Elem(), path)
	}
	p.blocks = append(p.blocks, block{path: path, opts: o})
}

// fields plans the blocks in the fields of the struct v, whose key is path.
func (p *planner) fields(v reflect.Value, path string) {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts := tagParts(f)
		key := name
		if key == "" || key == "-" {
			key = strings.ToLower(f.Name)
		}
		namePath := join(path, key) // names the field in errors
		keyPath := namePath         // the key its values take
		if slices.Contains(opts, "squash") && f.Type.Kind() == reflect.Struct {
			keyPath = path
		}
		p.field(v.Field(i), f, name, namePath, keyPath)
	}
}

// field plans the blocks in the field f of a struct, whose value is v. A
// panic while inspecting it becomes an error naming the field.
func (p *planner) field(v reflect.Value, f reflect.StructField, name, namePath, keyPath string) {
	defer func() {
		if r := recover(); r != nil {
			p.fail(namePath, "cannot inspect the field: %v", r)
		}
	}()
	switch {
	case !f.IsExported() && valueHoldsBlocks(v):
		p.fail(namePath, "unexported field holds %s; export it", blocksIn(v))
	case name == "-" && valueHoldsBlocks(v):
		p.fail(namePath, `field tagged mapstructure:"-" holds %s; give it a key`, blocksIn(v))
	case f.Anonymous && (isOptionsBlock(f.Type) || declaresOptions(f.Type)):
		p.fail(namePath, "embedded options block; hold it in a named field instead")
	case f.IsExported() && name != "-":
		// An embedded type's methods are promoted to its parent, which uses
		// them: only a named field can be a block missing some methods.
		p.value(v, keyPath, !f.Anonymous)
	}
}

// valueHoldsBlocks reports whether v holds an options block: by its type,
// or, for an interface and the elements of a slice, array or map, by the
// values it holds.
func valueHoldsBlocks(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface:
		return !v.IsNil() && valueHoldsBlocks(v.Elem())
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if valueHoldsBlocks(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			if valueHoldsBlocks(it.Value()) {
				return true
			}
		}
	}
	return holdsBlocks(v.Type(), map[reflect.Type]bool{})
}

// blocksIn names what v holds for an error: one block or blocks inside it.
func blocksIn(v reflect.Value) string {
	if isOptionsBlock(v.Type()) {
		return "an options block"
	}
	return "options blocks"
}

// value plans the blocks in the field value v, whose key is path. named
// says v is a named field, which is rejected if it has some of the methods
// of Options but not all.
func (p *planner) value(v reflect.Value, path string, named bool) {
	t := v.Type()
	if t.Kind() == reflect.Interface {
		if valueHoldsBlocks(v) {
			p.fail(path, "field of interface type holds an options block; declare the field with the block's type")
		}
		return
	}
	if msg := partial(t); named && msg != "" {
		p.fail(path, "%s", msg)
		return
	}
	switch {
	case t.Kind() != reflect.Pointer && isOptionsBlock(t):
		p.block(v.Addr(), path)
	case t.Kind() == reflect.Pointer && isOptionsBlock(t):
		if v.IsNil() {
			p.fail(path, "nil options block; set it before start-up")
			return
		}
		p.block(v, path)
	case t.Kind() == reflect.Struct:
		p.fields(v, path)
	case t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct:
		if v.IsNil() {
			if holdsBlocks(t.Elem(), map[reflect.Type]bool{}) {
				p.fail(path, "nil pointer to a struct holding options blocks; set it before start-up")
			}
			return
		}
		if p.onPath[v.Pointer()] {
			return
		}
		p.onPath[v.Pointer()] = true
		p.fields(v.Elem(), path)
		delete(p.onPath, v.Pointer())
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map:
		if valueHoldsBlocks(v) {
			p.fail(path, "options blocks in a %s are not supported", t.Kind())
		}
	}
}

// isOptionsBlock reports whether t, or a pointer to t, implements Options.
func isOptionsBlock(t reflect.Type) bool {
	options := reflect.TypeFor[Options]()
	if t.Kind() == reflect.Interface {
		return false // what it holds is checked by its value
	}
	return t.Implements(options) || (t.Kind() != reflect.Pointer && reflect.PointerTo(t).Implements(options))
}

// declaresOptions reports whether t is an interface type whose values are
// all options blocks, such as config.Options.
func declaresOptions(t reflect.Type) bool {
	return t.Kind() == reflect.Interface && t.Implements(reflect.TypeFor[Options]())
}

// partial describes a type t that has some of the methods of Options, by
// name, without being a block; it is "" for any other type.
func partial(t reflect.Type) string {
	if isOptionsBlock(t) {
		return ""
	}
	pt := t
	if t.Kind() != reflect.Pointer {
		pt = reflect.PointerTo(t)
	}
	var has, lacks []string
	for _, name := range []string{"AddFlags", "Complete", "Validate"} {
		if _, ok := pt.MethodByName(name); ok {
			has = append(has, name)
		} else {
			lacks = append(lacks, name)
		}
	}
	switch {
	case len(has) == 0:
		return ""
	case len(lacks) == 0:
		return fmt.Sprintf("%s has AddFlags, Complete and Validate, but not with the signatures of config.Options", t)
	default:
		return fmt.Sprintf("%s has %s but not %s; an options block implements all of config.Options", t, strings.Join(has, ", "), strings.Join(lacks, ", "))
	}
}

// holdsBlocks reports whether a value of type t can hold an options block,
// through exported fields, pointers, slices, arrays and maps; an interface
// type can when it declares the methods of Options.
func holdsBlocks(t reflect.Type, seen map[reflect.Type]bool) bool {
	if isOptionsBlock(t) || declaresOptions(t) {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsBlocks(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if name, _ := tagParts(f); f.IsExported() && name != "-" && holdsBlocks(f.Type, seen) {
				return true
			}
		}
	}
	return false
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
