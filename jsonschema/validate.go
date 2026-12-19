package jsonschema

import (
	"bytes"
	"encoding/json"
	"fmt"

	jsv "github.com/santhosh-tekuri/jsonschema/v6"
)

// Validate checks that the JSON document doc conforms to the JSON Schema
// schema (both raw JSON bytes). A nil return means the document is valid; a
// non-nil error describes either a broken schema or the first validation
// failure.
//
// The `format` keyword is an annotation, as draft 2020-12 has it and as the
// claude CLI's --json-schema treats it: it isn't asserted, so a string that
// isn't a date-time passes a time.Time field's "format": "date-time".
func Validate(schema, doc []byte) error {
	compiled, err := compile(schema)
	if err != nil {
		return err
	}
	instance, err := jsv.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		return fmt.Errorf("jsonschema: parsing document: %w", err)
	}
	return compiled.Validate(instance)
}

// ValidateValue checks that v (any Go value — struct, map, slice, ...)
// conforms to schema after being marshalled to JSON. Useful for asserting a
// value you're about to send matches the schema you advertised.
//
// A generated schema describes what a model should write, which never
// includes null in DialectClaude, nor for a field without omitempty or
// omitzero in DialectOpenAIStrict unless it is a pointer. encoding/json
// writes a nil pointer, slice or map as null, so for ValidateValue to pass:
// in DialectClaude, set such fields or tag them omitempty; in
// DialectOpenAIStrict, set them (a nil pointer is fine), since every property
// is required there and a zero omitempty or omitzero field is left out of the
// document, so it fails with "missing properties".
//
// A type whose MarshalText has a pointer receiver is a string in the schema,
// but encoding/json calls that method only on an addressable value: pass v as
// a pointer, or a value of that type passed by value is written in its plain
// shape (often an object) and fails with "want string".
func ValidateValue(schema []byte, v any) error {
	doc, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("jsonschema: marshalling value: %w", err)
	}
	return Validate(schema, doc)
}

func compile(schema []byte) (*jsv.Schema, error) {
	parsed, err := jsv.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("jsonschema: parsing schema: %w", err)
	}
	compiler := jsv.NewCompiler()
	if err := compiler.AddResource("schema.json", parsed); err != nil {
		return nil, fmt.Errorf("jsonschema: adding schema resource: %w", err)
	}
	compiled, err := compiler.Compile("schema.json")
	if err != nil {
		return nil, fmt.Errorf("jsonschema: compiling schema: %w", err)
	}
	return compiled, nil
}
