package jsonschema

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// strictUnsupportedKeywords are the keywords OpenAI strict structured outputs
// refuse.
var strictUnsupportedKeywords = []string{"allOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas"}

// CheckStrict checks a JSON Schema (raw JSON) against the rules of OpenAI's
// strict structured outputs, which `codex exec --output-schema` uses, and
// reports the first violation with its JSON path, e.g. "Codex (OpenAI
// strict) needs every property in required at $.properties.data (missing:
// answer)". It reads the schema and never changes it. It checks that the
// root is an object, that every object lists every property in required and
// has additionalProperties: false, that no schema is an unconstrained {}, and
// that none uses allOf, not, if/then/else or dependentRequired/Schemas. A nil
// return means none of those rules is broken, not that OpenAI will accept
// the schema: its limits on size and nesting aren't checked.
func CheckStrict(schema []byte) error {
	var root any
	if err := json.Unmarshal(schema, &root); err != nil {
		return fmt.Errorf("jsonschema: parsing schema: %w", err)
	}
	node, ok := root.(map[string]any)
	if !ok || !hasType(node, "object") {
		return strictViolation("an object at the root", "$", "")
	}
	return checkStrictNode(node, "$")
}

func strictViolation(need, path, detail string) error {
	msg := "jsonschema: Codex (OpenAI strict) needs " + need + " at " + path
	if detail != "" {
		msg += " (" + detail + ")"
	}
	return fmt.Errorf("%s", msg)
}

// hasType reports whether node's type is typ, or an array holding it.
func hasType(node map[string]any, typ string) bool {
	switch t := node["type"].(type) {
	case string:
		return t == typ
	case []any:
		return slices.Contains(t, any(typ))
	}
	return false
}

func checkStrictNode(node map[string]any, path string) error {
	for _, kw := range strictUnsupportedKeywords {
		if _, ok := node[kw]; ok {
			return strictViolation("no "+kw, path, "unsupported keyword")
		}
	}

	constrained := false
	for _, kw := range []string{"type", "anyOf", "$ref", "enum", "const"} {
		if _, ok := node[kw]; ok {
			constrained = true
			break
		}
	}
	if !constrained {
		return strictViolation("a type on every schema", path, `an unconstrained "anything" schema`)
	}

	props, hasProps := node["properties"].(map[string]any)
	if hasType(node, "object") || hasProps {
		if node["additionalProperties"] != false {
			return strictViolation("additionalProperties: false on every object", path, "")
		}
		required := map[string]bool{}
		if list, ok := node["required"].([]any); ok {
			for _, name := range list {
				if s, ok := name.(string); ok {
					if required[s] {
						return strictViolation("each name once in required", path, "duplicate: "+s)
					}
					required[s] = true
				}
			}
		}
		var missing []string
		for name := range props {
			if !required[name] {
				missing = append(missing, name)
			}
		}
		if _, ok := node["required"]; !ok || len(missing) > 0 {
			slices.Sort(missing)
			detail := "missing: " + strings.Join(missing, ", ")
			if len(missing) == 0 {
				detail = "no required"
			}
			return strictViolation("every property in required", path, detail)
		}
		for _, name := range sortedKeys(props) {
			if err := checkStrictChild(props[name], path+".properties."+name); err != nil {
				return err
			}
		}
	}

	switch items := node["items"].(type) {
	case map[string]any:
		if err := checkStrictNode(items, path+".items"); err != nil {
			return err
		}
	case []any:
		if err := checkStrictList(items, path+".items"); err != nil {
			return err
		}
	}
	for _, kw := range []string{"anyOf", "prefixItems"} {
		if list, ok := node[kw].([]any); ok {
			if err := checkStrictList(list, path+"."+kw); err != nil {
				return err
			}
		}
	}
	for _, kw := range []string{"$defs", "definitions"} {
		if defs, ok := node[kw].(map[string]any); ok {
			for _, name := range sortedKeys(defs) {
				if err := checkStrictChild(defs[name], path+"."+kw+"."+name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkStrictList(list []any, path string) error {
	for i, child := range list {
		if err := checkStrictChild(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

func checkStrictChild(child any, path string) error {
	node, ok := child.(map[string]any)
	if !ok {
		return strictViolation("a schema object", path, fmt.Sprintf("got %v", child))
	}
	return checkStrictNode(node, path)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
