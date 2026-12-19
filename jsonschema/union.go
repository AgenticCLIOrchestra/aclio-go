package jsonschema

import (
	"fmt"
	"reflect"
)

// UnionOf builds a single object schema holding the union of the given
// structs' fields, all optional. This is the loose-payload half of a
// discriminated union — a {type, data} envelope where which of data's fields
// are valid is decided by type and enforced by the decoder, while the schema
// stays one flat object (the dialect Claude's structured outputs accept has
// no oneOf-per-variant support worth leaning on). It generates DialectClaude;
// UnionOfFor takes the dialect.
//
// Fields sharing a name across structs are merged, recursively, into a
// schema accepting every variant's values. They must agree on their schema
// "type" at every depth (nested struct fields, slice items, map values), else
// the error names the field path (e.g. field "data.x", or "l[]" for a slice's
// items). An enum is kept only when every variant has one, its values
// unioned (first-seen order); a nested struct holds the union of the
// variants' properties and requires only what all of them require; a keyword
// such as format is kept only when all variants agree on it; descriptions
// are concatenated. A field that is "anything" ({}: an interface,
// json.RawMessage, a custom MarshalJSON) in one variant stays anything,
// though the other variants must still agree on type.
func UnionOf(values ...any) (map[string]any, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("jsonschema: UnionOf needs at least one value")
	}

	merged := map[string]any{}
	for _, v := range values {
		t := reflect.TypeOf(v)
		if t == nil {
			return nil, fmt.Errorf("jsonschema: UnionOf: untyped nil value")
		}
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, fmt.Errorf("jsonschema: UnionOf: %s is not a struct", t)
		}

		schema, err := FromReflectType(t)
		if err != nil {
			return nil, err
		}
		props, _ := schema["properties"].(map[string]any)
		for name, raw := range props {
			prop := raw.(map[string]any)
			existing, ok := merged[name].(map[string]any)
			if !ok {
				merged[name] = prop
				continue
			}
			mergedProp, err := mergeSchema(name, existing, prop)
			if err != nil {
				return nil, fmt.Errorf("jsonschema: UnionOf: %w", err)
			}
			merged[name] = mergedProp
		}
	}

	final := make(map[string]any, len(merged))
	for name, prop := range merged {
		final[name] = finalizeAny(prop.(map[string]any))
	}
	return map[string]any{
		"type":                 "object",
		"properties":           final,
		"additionalProperties": false,
	}, nil
}

// mergeSchema returns the schema accepting what a or b accepts, as far as
// the Claude dialect can say it; path names the field for errors. Types must
// be equal (an "anything" schema on either side widens the result to
// anything), enums union only when both sides have one, objects merge their
// properties recursively and require only what both require, arrays merge
// their items, a map's value schemas merge, descriptions concatenate, and any
// other keyword (format, ...) is kept only when both sides agree on it.
func mergeSchema(path string, a, b map[string]any) (map[string]any, error) {
	out := map[string]any{}
	if desc := mergeDescriptions(a["description"], b["description"]); desc != "" {
		out["description"] = desc
	}

	// An "anything" schema ({}: interface fields, json.RawMessage, custom
	// marshallers) has no type; the union of anything and X is anything.
	_, aTyped := a["type"]
	_, bTyped := b["type"]
	// The typed side is still merged with every later variant, so a type
	// conflict among typed variants errors whatever the argument order;
	// anyMarker records that the result widens to {} (see finalizeAny).
	if !aTyped || !bTyped {
		out[anyMarker] = true
		typed := b
		if !bTyped {
			typed = a
		}
		if _, ok := typed["type"]; ok {
			for k, v := range typed {
				if k != "description" {
					out[k] = v
				}
			}
		}
		return out, nil
	}
	if a[anyMarker] != nil || b[anyMarker] != nil {
		out[anyMarker] = true
	}
	if !reflect.DeepEqual(a["type"], b["type"]) {
		return nil, fmt.Errorf("field %q: conflicting types %v and %v", path, a["type"], b["type"])
	}
	out["type"] = a["type"]

	// An enum on one side only would reject the other side's free values.
	aEnum, aHasEnum := a["enum"].([]any)
	bEnum, bHasEnum := b["enum"].([]any)
	if aHasEnum && bHasEnum {
		out["enum"] = unionEnum(aEnum, bEnum)
	}

	aProps, aHasProps := a["properties"].(map[string]any)
	bProps, bHasProps := b["properties"].(map[string]any)
	switch {
	case aHasProps != bHasProps:
		return nil, fmt.Errorf("field %q: conflicting schemas: a struct and a map", path)
	case aHasProps:
		props := make(map[string]any, len(aProps)+len(bProps))
		for name, raw := range aProps {
			props[name] = raw
		}
		for name, raw := range bProps {
			existing, ok := props[name].(map[string]any)
			if !ok {
				props[name] = raw
				continue
			}
			merged, err := mergeSchema(path+"."+name, existing, raw.(map[string]any))
			if err != nil {
				return nil, err
			}
			props[name] = merged
		}
		out["properties"] = props
		if required := intersectRequired(a["required"], b["required"]); len(required) > 0 {
			out["required"] = required
		}
		if reflect.DeepEqual(a["additionalProperties"], b["additionalProperties"]) {
			out["additionalProperties"] = a["additionalProperties"]
		}
	default:
		aValues, aIsMap := a["additionalProperties"].(map[string]any)
		bValues, bIsMap := b["additionalProperties"].(map[string]any)
		if aIsMap && bIsMap {
			values, err := mergeSchema(path+"{}", aValues, bValues)
			if err != nil {
				return nil, err
			}
			out["additionalProperties"] = values
		}
	}

	aItems, aHasItems := a["items"].(map[string]any)
	bItems, bHasItems := b["items"].(map[string]any)
	if aHasItems && bHasItems {
		items, err := mergeSchema(path+"[]", aItems, bItems)
		if err != nil {
			return nil, err
		}
		out["items"] = items
	}

	for key, value := range a {
		switch key {
		case "type", "enum", "description", "properties", "required", "additionalProperties", "items", anyMarker:
			continue
		}
		if other, ok := b[key]; ok && reflect.DeepEqual(value, other) {
			out[key] = value
		}
	}
	return out, nil
}

// anyMarker is an internal key on a merged schema marking that some variant
// allows anything there; finalizeAny turns such schemas into {} (keeping the
// description) once every variant has been merged.
const anyMarker = "\x00any"

func finalizeAny(s map[string]any) map[string]any {
	if s[anyMarker] != nil {
		out := map[string]any{}
		if d, ok := s["description"]; ok {
			out["description"] = d
		}
		return out
	}
	out := make(map[string]any, len(s))
	for k, v := range s {
		out[k] = v
	}
	if props, ok := s["properties"].(map[string]any); ok {
		np := make(map[string]any, len(props))
		for n, p := range props {
			np[n] = finalizeAny(p.(map[string]any))
		}
		out["properties"] = np
	}
	if items, ok := s["items"].(map[string]any); ok {
		out["items"] = finalizeAny(items)
	}
	if ap, ok := s["additionalProperties"].(map[string]any); ok {
		out["additionalProperties"] = finalizeAny(ap)
	}
	return out
}

// mergeDescriptions concatenates two descriptions, skipping empty and
// repeated ones.
func mergeDescriptions(a, b any) string {
	aDesc, _ := a.(string)
	bDesc, _ := b.(string)
	switch {
	case aDesc == "":
		return bDesc
	case bDesc == "" || aDesc == bDesc:
		return aDesc
	default:
		return aDesc + "; " + bDesc
	}
}

// unionEnum returns a's values then b's not in a, in first-seen order.
func unionEnum(a, b []any) []any {
	out := make([]any, 0, len(a)+len(b))
	seen := map[any]bool{}
	for _, v := range append(append([]any{}, a...), b...) {
		if !seen[v] {
			out = append(out, v)
			seen[v] = true
		}
	}
	return out
}

// intersectRequired returns the names both lists hold, in a's order.
func intersectRequired(a, b any) []string {
	aReq, _ := a.([]string)
	bReq, _ := b.([]string)
	inB := make(map[string]bool, len(bReq))
	for _, name := range bReq {
		inB[name] = true
	}
	var out []string
	for _, name := range aReq {
		if inB[name] {
			out = append(out, name)
		}
	}
	return out
}

// UnionOfFor is UnionOf generating dialect d. DialectClaude is UnionOf's flat
// merge. In DialectOpenAIStrict, where that merge would make the model write
// every field of every variant (as null at best), it is instead
// {"anyOf": [...]} holding one closed object per struct, each requiring only
// its own fields (see DialectOpenAIStrict). OpenAI refuses an anyOf at the
// root, so nest it in a property of an object schema (the data of a
// {type, data} envelope).
func UnionOfFor(d Dialect, values ...any) (map[string]any, error) {
	if err := checkDialect(d); err != nil {
		return nil, err
	}
	if d == DialectClaude {
		return UnionOf(values...)
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("jsonschema: UnionOfFor needs at least one value")
	}

	variants := make([]any, 0, len(values))
	for _, v := range values {
		t := reflect.TypeOf(v)
		if t == nil {
			return nil, fmt.Errorf("jsonschema: UnionOfFor: untyped nil value")
		}
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, fmt.Errorf("jsonschema: UnionOfFor: %s is not a struct", t)
		}
		schema, err := FromReflectTypeFor(d, t)
		if err != nil {
			return nil, err
		}
		variants = append(variants, schema)
	}
	return map[string]any{"anyOf": variants}, nil
}
