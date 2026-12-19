// Package jsonschema generates JSON Schemas from Go types (driven by `json`
// struct tags) and validates JSON documents against schemas.
//
// Schemas are generated in a Dialect, chosen at generation time. FromType,
// FromTypeJSON, FromReflectType and UnionOf generate DialectClaude, the
// dialect Claude's structured outputs accept: every object carries
// additionalProperties: false, required lists the fields without omitempty
// or omitzero, and recursive types are rejected (the API doesn't support
// recursive schemas).
// FromTypeFor, FromTypeJSONFor, FromReflectTypeFor and UnionOfFor take the
// dialect: DialectOpenAIStrict is the form OpenAI's strict structured outputs
// (and so `codex exec --output-schema`) require. CheckStrict checks a schema
// you wrote against those rules without changing it.
package jsonschema

import (
	"encoding"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Dialect is the flavour of JSON Schema a generator emits, chosen for the
// structured outputs that will consume it.
type Dialect int

const (
	// DialectClaude is what Claude's structured outputs (the claude CLI's
	// --json-schema) accept: closed objects, required listing the fields
	// without omitempty or omitzero, an optional field simply left out of
	// required. It is the default, and what FromType, FromTypeJSON,
	// FromReflectType and UnionOf generate.
	DialectClaude Dialect = iota
	// DialectOpenAIStrict is what OpenAI's strict structured outputs (and so
	// `codex exec --output-schema`) require: the root is an object, and every
	// object is closed (additionalProperties: false) and lists every property
	// in required. An optional field (omitempty, omitzero, or a pointer) is
	// nullable instead: a scalar's type gains "null" (["string", "null"],
	// ...), an object or array becomes anyOf [schema, {"type": "null"}] with
	// the description kept beside the anyOf, and an enum gains null.
	//
	// What strict mode can't express is an error naming the Go field and
	// type: a free-form map (every key must be named: use a struct), an
	// "anything" schema (interface fields, json.RawMessage, types with a
	// custom MarshalJSON) and a root that isn't an object, besides the
	// recursive types and non-string map keys no dialect supports.
	//
	// The model writes null for an optional field it leaves empty, which
	// encoding/json decodes as the zero value (a nil pointer, "", ...), the
	// same as a field Claude omits: a decoded value can't tell the two apart.
	DialectOpenAIStrict
)

// FromType builds a JSON Schema for the dynamic type of v, following the same
// `json` struct-tag rules encoding/json uses: tag names, `-` skips, omitempty
// and omitzero make a field optional, `,string` encodes a scalar as a string,
// anonymous embedded structs are flattened, and a name several fields share
// resolves as encoding/json resolves it (the shallowest field wins, then a
// single tagged one; any other tie leaves the name out). A []byte slice is a
// base64 string but a [N]byte array an array of integers, and a type
// implementing encoding.TextMarshaler (and not json.Marshaler) a string, as
// encoding/json writes them. Two extra struct tags are honoured: a
// `description:"..."` tag becomes the property's description, and an
// `enum:"a,b,c"` tag constrains the property to those values, parsed to the
// field's kind (integers, numbers or booleans; a value that doesn't parse is
// an error) and, on a slice or array, constraining each element.
//
// It generates DialectClaude; FromTypeFor takes the dialect.
func FromType(v any) (map[string]any, error) {
	return FromTypeFor(DialectClaude, v)
}

// FromTypeJSON is FromType marshalled to JSON, ready to hand to a validator
// or the claude CLI's --json-schema flag. It generates DialectClaude;
// FromTypeJSONFor takes the dialect.
func FromTypeJSON(v any) ([]byte, error) {
	return FromTypeJSONFor(DialectClaude, v)
}

// FromReflectType builds a JSON Schema for t in DialectClaude; see FromType.
func FromReflectType(t reflect.Type) (map[string]any, error) {
	return FromReflectTypeFor(DialectClaude, t)
}

// FromTypeFor is FromType generating dialect d.
func FromTypeFor(d Dialect, v any) (map[string]any, error) {
	t := reflect.TypeOf(v)
	if t == nil {
		return nil, fmt.Errorf("jsonschema: cannot derive a schema from an untyped nil")
	}
	return FromReflectTypeFor(d, t)
}

// FromTypeJSONFor is FromTypeFor marshalled to JSON: in DialectClaude ready
// for the claude CLI's --json-schema, in DialectOpenAIStrict for the codex
// CLI's --output-schema.
func FromTypeJSONFor(d Dialect, v any) ([]byte, error) {
	schema, err := FromTypeFor(d, v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(schema)
}

// FromReflectTypeFor builds a JSON Schema for t in dialect d; see FromType.
func FromReflectTypeFor(d Dialect, t reflect.Type) (map[string]any, error) {
	if err := checkDialect(d); err != nil {
		return nil, err
	}
	schema, err := schemaFor(d, t, map[reflect.Type]bool{})
	if err != nil {
		return nil, err
	}
	if d == DialectOpenAIStrict && schema["type"] != "object" {
		return nil, fmt.Errorf("jsonschema: %s is not an object, and OpenAI strict structured outputs need an object at the root: wrap it in a struct", t)
	}
	return schema, nil
}

func checkDialect(d Dialect) error {
	switch d {
	case DialectClaude, DialectOpenAIStrict:
		return nil
	default:
		return fmt.Errorf("jsonschema: unknown dialect %d", int(d))
	}
}

// strictUnsupported is the error for a type OpenAI strict structured outputs
// can't express.
func strictUnsupported(t reflect.Type, what string) error {
	return fmt.Errorf("jsonschema: %s is %s, which OpenAI strict structured outputs can't express", t, what)
}

var (
	timeType          = reflect.TypeOf(time.Time{})
	rawMessageType    = reflect.TypeOf(json.RawMessage{})
	marshalerType     = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
)

// implements reports whether t or *t implements iface: json.Unmarshal always
// goes through the pointer, so a pointer receiver counts too.
func implements(t, iface reflect.Type) bool {
	return t.Implements(iface) || reflect.PointerTo(t).Implements(iface)
}

func schemaFor(d Dialect, t reflect.Type, visiting map[reflect.Type]bool) (map[string]any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	strict := d == DialectOpenAIStrict

	switch t {
	case timeType:
		return map[string]any{"type": "string", "format": "date-time"}, nil
	case rawMessageType:
		if strict {
			return nil, strictUnsupported(t, `free-form JSON (an "anything" schema); use a concrete type`)
		}
		return map[string]any{}, nil
	}
	// A custom marshaller can emit any shape; the honest schema is "anything".
	if implements(t, marshalerType) {
		if strict {
			return nil, strictUnsupported(t, `a type with a custom MarshalJSON (an "anything" schema); use a plain type or pass the schema explicitly`)
		}
		return map[string]any{}, nil
	}
	// encoding/json writes a TextMarshaler's MarshalText as a JSON string,
	// and decodes the type only from a JSON string, whatever its kind.
	if implements(t, textMarshalerType) {
		return map[string]any{"type": "string"}, nil
	}

	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}, nil

	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil

	case reflect.String:
		return map[string]any{"type": "string"}, nil

	case reflect.Slice, reflect.Array:
		// encoding/json emits a []byte slice as a base64 string, unless its
		// element type marshals itself; a [N]byte array is an array of
		// numbers like any other array.
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 &&
			!implements(t.Elem(), marshalerType) && !implements(t.Elem(), textMarshalerType) {
			return map[string]any{"type": "string"}, nil
		}
		items, err := schemaFor(d, t.Elem(), visiting)
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil

	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("jsonschema: unsupported map key type %s (only string keys)", t.Key())
		}
		if strict {
			return nil, strictUnsupported(t, "a free-form map (strict mode needs every key named); use a struct")
		}
		values, err := schemaFor(d, t.Elem(), visiting)
		if err != nil {
			return nil, err
		}
		// Note: Claude structured outputs only accept additionalProperties:
		// false, so open maps can't be expressed there — prefer a struct.
		return map[string]any{"type": "object", "additionalProperties": values}, nil

	case reflect.Interface:
		if strict {
			return nil, strictUnsupported(t, `an interface (an "anything" schema); use a concrete type`)
		}
		return map[string]any{}, nil

	case reflect.Struct:
		if visiting[t] {
			return nil, fmt.Errorf("jsonschema: recursive type %s is not supported", t)
		}
		visiting[t] = true
		defer delete(visiting, t)

		properties := map[string]any{}
		required := []string{}
		if err := addStructFields(d, t, properties, &required, visiting); err != nil {
			return nil, err
		}
		schema := map[string]any{
			"type":                 "object",
			"properties":           properties,
			"additionalProperties": false,
		}
		// Strict mode wants required on every object, even an empty one.
		if strict || len(required) > 0 {
			schema["required"] = required
		}
		return schema, nil

	default:
		return nil, fmt.Errorf("jsonschema: unsupported type %s (kind %s)", t, t.Kind())
	}
}

// addStructFields writes t's fields into properties/required, resolved the
// way encoding/json resolves them (see structFields): embedded structs are
// flattened, a shallower field shadows a deeper one of the same name, and a
// name two fields tie for is left out, so the schema describes exactly the
// fields json.Unmarshal fills in. Each field is required, or not, by its own
// options; in DialectOpenAIStrict every field is required, an optional one
// (omitempty, omitzero, or a pointer) being nullable instead.
func addStructFields(d Dialect, t reflect.Type, properties map[string]any, required *[]string, visiting map[reflect.Type]bool) error {
	for _, f := range structFields(t) {
		field, name := f.field, f.name

		var prop map[string]any
		if f.quoted {
			prop = map[string]any{"type": "string"}
		} else {
			var err error
			prop, err = schemaFor(d, field.Type, visiting)
			if err != nil {
				return fmt.Errorf("field %s.%s: %w", f.parent.Name(), field.Name, err)
			}
		}

		if enum := field.Tag.Get("enum"); enum != "" {
			if err := addEnum(prop, field.Type, strings.Split(enum, ",")); err != nil {
				return fmt.Errorf("field %s.%s: %w", f.parent.Name(), field.Name, err)
			}
		}

		// omitzero (Go 1.24+) leaves a zero value out as omitempty leaves an
		// empty one: either makes the field optional.
		optional := f.omitEmpty || f.omitZero
		if d == DialectOpenAIStrict {
			if optional || field.Type.Kind() == reflect.Pointer {
				prop = nullable(prop)
			}
			optional = false
		}

		if desc := field.Tag.Get("description"); desc != "" {
			prop["description"] = desc
		}

		properties[name] = prop
		// structFields returns each name once; the check is a safeguard.
		if !optional && !slices.Contains(*required, name) {
			*required = append(*required, name)
		}
	}
	return nil
}

// addEnum constrains prop, the schema of a field of Go type t, to the values
// of its `enum` tag, typed as encoding/json writes them: an integer, number or
// boolean schema gets numbers or booleans parsed to t's kind (a value that
// doesn't parse is an error), a string schema (strings, `,string` scalars,
// TextMarshalers, []byte) or an unconstrained one keeps strings, and an
// array's enum goes on its items, constraining each element.
func addEnum(prop map[string]any, t reflect.Type, values []string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	typ, _ := prop["type"].(string)
	if typ == "array" {
		return addEnum(prop["items"].(map[string]any), t.Elem(), values)
	}

	enum := make([]any, len(values))
	for i, raw := range values {
		v := strings.TrimSpace(raw)
		var (
			value any
			err   error
		)
		switch typ {
		case "", "string":
			value = v
		case "boolean":
			value, err = strconv.ParseBool(v)
		case "integer":
			switch t.Kind() {
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				var u uint64
				if u, err = strconv.ParseUint(v, 10, t.Bits()); err == nil {
					value = json.Number(strconv.FormatUint(u, 10))
				}
			default:
				var n int64
				if n, err = strconv.ParseInt(v, 10, t.Bits()); err == nil {
					value = json.Number(strconv.FormatInt(n, 10))
				}
			}
		case "number":
			var f float64
			f, err = strconv.ParseFloat(v, t.Bits())
			if err == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
				err = fmt.Errorf("not finite")
			}
			// Written at t's own precision, as encoding/json writes it
			// (0.1 for a float32, not 0.10000000149011612).
			value = json.Number(strconv.FormatFloat(f, 'g', -1, t.Bits()))
		default:
			return fmt.Errorf("jsonschema: enum tag on %s, a JSON %s, which a list of tag values can't describe", t, typ)
		}
		if err != nil {
			return fmt.Errorf("jsonschema: enum value %q is not a valid %s for %s", v, typ, t)
		}
		enum[i] = value
	}
	prop["enum"] = enum
	return nil
}

// nullable makes prop also accept null, the strict dialect's optional field:
// a scalar's type gains "null" (and its enum null), an object or array
// becomes anyOf [prop, {"type": "null"}].
func nullable(prop map[string]any) map[string]any {
	switch typ := prop["type"]; typ {
	case "object", "array":
		return map[string]any{"anyOf": []any{prop, map[string]any{"type": "null"}}}
	default:
		prop["type"] = []any{typ, "null"}
		if enum, ok := prop["enum"].([]any); ok {
			prop["enum"] = append(enum, nil)
		}
		return prop
	}
}

// parseJSONTag splits a `json` tag into its name and option set.
func parseJSONTag(tag string) (name string, opts map[string]bool) {
	opts = map[string]bool{}
	parts := strings.Split(tag, ",")
	name = parts[0]
	for _, opt := range parts[1:] {
		opts[opt] = true
	}
	return name, opts
}
