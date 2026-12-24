// Command openapi3 converts the Swagger 2.0 document swag generates from
// annotations to OpenAPI 3, and marks as required what swag cannot: the
// data an operation adds to the envelope, and the fields of a list.
// It is a module of its own, so the library does not depend on kin-openapi.
//
// Usage: openapi3 <swagger.json >openapi.json
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
)

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "openapi3:", err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	var v2 openapi2.T
	if err := json.NewDecoder(in).Decode(&v2); err != nil {
		return err
	}
	v3, err := openapi2conv.ToV3(&v2)
	if err != nil {
		return err
	}
	for _, item := range v3.Paths.Map() {
		for _, op := range item.Operations() {
			for _, r := range op.Responses.Map() {
				for _, media := range r.Value.Content {
					for _, part := range media.Schema.Value.AllOf {
						if part.Ref == "" {
							requireAll(part.Value)
						}
					}
				}
			}
		}
	}
	// Read back what is written: references resolve, and it is valid.
	doc, err := json.MarshalIndent(v3, "", "  ")
	if err != nil {
		return err
	}
	loader := openapi3.NewLoader()
	loaded, err := loader.LoadFromData(doc)
	if err != nil {
		return err
	}
	if err := loaded.Validate(loader.Context); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", doc)
	return err
}

// requireAll marks every property of an inline object, at any depth, as
// required. An object without properties is data that is always null.
func requireAll(s *openapi3.Schema) {
	for name, p := range s.Properties {
		if !slices.Contains(s.Required, name) {
			s.Required = append(s.Required, name)
		}
		if p.Ref != "" {
			continue
		}
		if p.Value.Type.Is("object") && len(p.Value.Properties) == 0 {
			p.Value.Nullable = true
		}
		requireAll(p.Value)
	}
	slices.Sort(s.Required)
}
