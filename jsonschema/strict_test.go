package jsonschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

type strictChild struct {
	Value int `json:"value"`
}

type strictSample struct {
	Name     string       `json:"name" description:"The name"`
	Note     string       `json:"note,omitempty" description:"A note"`
	Count    *int         `json:"count"`
	Child    strictChild  `json:"child"`
	Maybe    *strictChild `json:"maybe,omitempty" description:"Maybe a child"`
	Tags     []string     `json:"tags"`
	MoreTags []string     `json:"more_tags,omitempty"`
	Kind     string       `json:"kind" enum:"a,b"`
	Mood     string       `json:"mood,omitempty" enum:"up,down"`
	When     time.Time    `json:"when"`
	Later    *time.Time   `json:"later,omitempty"`
	Stringed int          `json:"stringed,string,omitempty"`
}

const strictSampleSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "description": "The name"},
    "note": {"type": ["string", "null"], "description": "A note"},
    "count": {"type": ["integer", "null"]},
    "child": {"type": "object", "additionalProperties": false, "properties": {"value": {"type": "integer"}}, "required": ["value"]},
    "maybe": {
      "anyOf": [
        {"type": "object", "additionalProperties": false, "properties": {"value": {"type": "integer"}}, "required": ["value"]},
        {"type": "null"}
      ],
      "description": "Maybe a child"
    },
    "tags": {"type": "array", "items": {"type": "string"}},
    "more_tags": {"anyOf": [{"type": "array", "items": {"type": "string"}}, {"type": "null"}]},
    "kind": {"type": "string", "enum": ["a", "b"]},
    "mood": {"type": ["string", "null"], "enum": ["up", "down", null]},
    "when": {"type": "string", "format": "date-time"},
    "later": {"type": ["string", "null"], "format": "date-time"},
    "stringed": {"type": ["string", "null"]}
  },
  "required": ["name", "note", "count", "child", "maybe", "tags", "more_tags", "kind", "mood", "when", "later", "stringed"]
}`

// sameJSON reports whether a and b are the same JSON document, key order
// aside.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func TestFromTypeStrict(t *testing.T) {
	got, err := FromTypeJSONFor(DialectOpenAIStrict, strictSample{})
	if err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, got, []byte(strictSampleSchema)) {
		t.Errorf("strict schema =\n%s\nwant\n%s", got, strictSampleSchema)
	}
	if err := CheckStrict(got); err != nil {
		t.Errorf("CheckStrict(generated) = %v", err)
	}

	// Pointer roots are dereferenced, and an empty struct still gets required.
	empty, err := FromTypeJSONFor(DialectOpenAIStrict, &struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"additionalProperties":false,"properties":{},"required":[],"type":"object"}`; string(empty) != want {
		t.Errorf("empty struct = %s, want %s", empty, want)
	}
}

// What the model writes for absent optional fields under the strict schema
// validates against it, and decodes as if the fields were omitted.
func TestStrictNullsDecodeAsAbsent(t *testing.T) {
	schema, err := FromTypeJSONFor(DialectOpenAIStrict, strictSample{})
	if err != nil {
		t.Fatal(err)
	}
	doc := `{"name":"n","note":null,"count":null,"child":{"value":1},"maybe":null,"tags":[],"more_tags":null,"kind":"a","mood":null,"when":"2026-01-02T03:04:05Z","later":null,"stringed":null}`
	if err := Validate(schema, []byte(doc)); err != nil {
		t.Fatalf("Validate = %v", err)
	}
	var withNulls, omitted strictSample
	if err := json.Unmarshal([]byte(doc), &withNulls); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"name":"n","child":{"value":1},"tags":[],"kind":"a","when":"2026-01-02T03:04:05Z"}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(withNulls, omitted) {
		t.Errorf("nulls decode as %+v, omitted as %+v", withNulls, omitted)
	}
}

// The Claude dialect is today's output, byte for byte, whichever function
// generates it.
func TestFromTypeClaudeUnchanged(t *testing.T) {
	const want = `{"additionalProperties":false,"properties":{"active":{"type":"boolean"},"age":{"type":"integer"},"anything":{},"child":{"additionalProperties":false,"properties":{"value":{"type":"integer"}},"required":["value"],"type":"object"},"inherited":{"type":"string"},"maybe_ptr":{"additionalProperties":false,"properties":{"value":{"type":"integer"}},"required":["value"],"type":"object"},"meta":{"additionalProperties":{"type":"integer"},"type":"object"},"name":{"description":"The name","type":"string"},"raw":{},"score":{"type":"number"},"stringed":{"type":"string"},"tags":{"items":{"type":"string"},"type":"array"},"when":{"format":"date-time","type":"string"}},"required":["inherited","name","score","active","tags","meta","child","when","raw","anything","stringed"],"type":"object"}`
	got, err := FromTypeJSON(sample{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("FromTypeJSON =\n%s\nwant\n%s", got, want)
	}
	gotFor, err := FromTypeJSONFor(DialectClaude, sample{})
	if err != nil {
		t.Fatal(err)
	}
	if string(gotFor) != want {
		t.Errorf("FromTypeJSONFor(DialectClaude) =\n%s\nwant\n%s", gotFor, want)
	}
	// The Claude dialect still accepts a scalar root.
	if _, err := FromTypeFor(DialectClaude, ""); err != nil {
		t.Errorf("Claude scalar root: %v", err)
	}
}

type customJSON struct{}

func (customJSON) MarshalJSON() ([]byte, error) { return []byte(`1`), nil }

type strictInner struct {
	Meta map[string]int `json:"meta"`
}

func TestFromTypeStrictErrors(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want []string
	}{
		{"map", struct {
			Meta map[string]int `json:"meta"`
		}{}, []string{"field .Meta", "map[string]int", "free-form map"}},
		{"nested map", struct {
			Inner strictInner `json:"inner"`
		}{}, []string{"field strictInner.Meta", "map[string]int"}},
		{"interface", struct {
			Anything any `json:"anything"`
		}{}, []string{"field .Anything", "interface {}"}},
		{"raw message", struct {
			Raw json.RawMessage `json:"raw"`
		}{}, []string{"field .Raw", "json.RawMessage"}},
		{"custom marshaller", struct {
			C customJSON `json:"c"`
		}{}, []string{"field .C", "jsonschema.customJSON", "MarshalJSON"}},
		{"recursive", recursive{}, []string{"recursive type"}},
		{"non-string map key", struct {
			M map[int]string `json:"m"`
		}{}, []string{"map key type int"}},
		{"scalar root", "", []string{"string is not an object", "root"}},
		{"array root", []strictChild{}, []string{"is not an object", "root"}},
	}
	for _, c := range cases {
		_, err := FromTypeFor(DialectOpenAIStrict, c.v)
		if err == nil {
			t.Errorf("%s: want an error", c.name)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q doesn't mention %q", c.name, err, w)
			}
		}
	}
}

func TestUnknownDialect(t *testing.T) {
	if _, err := FromTypeFor(Dialect(7), strictChild{}); err == nil {
		t.Error("FromTypeFor: want an error for an unknown dialect")
	}
	if _, err := UnionOfFor(Dialect(7), strictChild{}); err == nil {
		t.Error("UnionOfFor: want an error for an unknown dialect")
	}
}

func TestUnionOfForStrict(t *testing.T) {
	schema, err := UnionOfFor(DialectOpenAIStrict, mouseLike{}, keyboardLike{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(schema)
	const want = `{"anyOf":[
	  {"type":"object","additionalProperties":false,
	   "properties":{"action":{"type":"string","enum":["click","move"]},"selector":{"type":["string","null"]},"x":{"type":["number","null"]}},
	   "required":["action","selector","x"]},
	  {"type":"object","additionalProperties":false,
	   "properties":{"action":{"type":"string","enum":["type","press"]},"text":{"type":"string"}},
	   "required":["action","text"]}
	]}`
	if !sameJSON(t, got, []byte(want)) {
		t.Errorf("UnionOfFor(strict) =\n%s\nwant\n%s", got, want)
	}

	// Nested in an envelope, as OpenAI requires, it passes CheckStrict.
	envelope, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{"type": map[string]any{"type": "string"}, "data": schema},
		"required":   []string{"type", "data"},
	})
	if err := CheckStrict(envelope); err != nil {
		t.Errorf("CheckStrict(envelope) = %v", err)
	}

	if _, err := UnionOfFor(DialectOpenAIStrict, ""); err == nil {
		t.Error("want an error for a non-struct variant")
	}
	if _, err := UnionOfFor(DialectOpenAIStrict); err == nil {
		t.Error("want an error for no variants")
	}
}

func TestUnionOfForClaudeUnchanged(t *testing.T) {
	const want = `{"additionalProperties":false,"properties":{"action":{"enum":["click","move","type","press"],"type":"string"},"selector":{"type":"string"},"text":{"type":"string"},"x":{"type":"number"}},"type":"object"}`
	for name, f := range map[string]func(...any) (map[string]any, error){
		"UnionOf":                   UnionOf,
		"UnionOfFor(DialectClaude)": func(v ...any) (map[string]any, error) { return UnionOfFor(DialectClaude, v...) },
	} {
		schema, err := f(mouseLike{}, keyboardLike{})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(schema)
		if string(got) != want {
			t.Errorf("%s =\n%s\nwant\n%s", name, got, want)
		}
	}
}

func TestCheckStrict(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		want   string // "" means it passes
	}{
		{"strict", `{"type":"object","additionalProperties":false,"properties":{"a":{"type":["string","null"]}},"required":["a"]}`, ""},
		{"refs and defs", `{"type":"object","additionalProperties":false,"properties":{"a":{"$ref":"#/$defs/x"}},"required":["a"],"$defs":{"x":{"type":"object","additionalProperties":false,"properties":{},"required":[]}}}`, ""},
		{"not json", `{`, "parsing schema"},
		{"scalar root", `{"type":"string"}`, "needs an object at the root at $"},
		{"anyOf root", `{"anyOf":[{"type":"object","additionalProperties":false,"properties":{},"required":[]}]}`, "needs an object at the root at $"},
		{"missing required", `{"type":"object","additionalProperties":false,"properties":{"data":{"type":"object","additionalProperties":false,"properties":{"answer":{"type":"string"},"word":{"type":"string"}},"required":["word"]}},"required":["data"]}`,
			"Codex (OpenAI strict) needs every property in required at $.properties.data (missing: answer)"},
		{"no required", `{"type":"object","additionalProperties":false,"properties":{}}`, "needs every property in required at $ (no required)"},
		{"open object", `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`, "needs additionalProperties: false on every object at $"},
		{"open map", `{"type":"object","additionalProperties":false,"properties":{"m":{"type":"object","additionalProperties":{"type":"integer"}}},"required":["m"]}`, "additionalProperties: false on every object at $.properties.m"},
		{"anything", `{"type":"object","additionalProperties":false,"properties":{"a":{}},"required":["a"]}`, "a type on every schema at $.properties.a"},
		{"array items", `{"type":"object","additionalProperties":false,"properties":{"l":{"type":"array","items":{"type":"object","properties":{}}}},"required":["l"]}`, "at $.properties.l.items"},
		{"anyOf branch", `{"type":"object","additionalProperties":false,"properties":{"u":{"anyOf":[{"type":"null"},{"description":"x"}]}},"required":["u"]}`, "at $.properties.u.anyOf[1]"},
		{"allOf", `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string","allOf":[]}},"required":["a"]}`, "needs no allOf at $.properties.a"},
		{"duplicate required", `{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a","a"]}`, "each name once in required at $ (duplicate: a)"},
		{"defs", `{"type":"object","additionalProperties":false,"properties":{},"required":[],"$defs":{"x":{"type":"object"}}}`, "at $.$defs.x"},
	}
	for _, c := range cases {
		before := c.schema
		err := CheckStrict([]byte(c.schema))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: CheckStrict = %v, want nil", c.name, err)
		case c.want != "" && err == nil:
			t.Errorf("%s: CheckStrict = nil, want %q", c.name, c.want)
		case c.want != "" && !strings.Contains(err.Error(), c.want):
			t.Errorf("%s: CheckStrict = %q, want it to contain %q", c.name, err, c.want)
		}
		if c.schema != before {
			t.Errorf("%s: schema changed", c.name)
		}
	}
}

type shadowBase struct {
	Note string `json:"note,omitempty"`
	ID   int    `json:"id"`
}

type shadowOuter struct {
	shadowBase
	Note string `json:"note,omitempty"`
}

func TestStrictShadowedEmbeddedFieldRequiredOnce(t *testing.T) {
	out, err := FromTypeJSONFor(DialectOpenAIStrict, shadowOuter{})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Required) != 2 {
		t.Errorf("required = %v, want note and id once each", got.Required)
	}
	if err := CheckStrict(out); err != nil {
		t.Errorf("CheckStrict: %v", err)
	}
}
