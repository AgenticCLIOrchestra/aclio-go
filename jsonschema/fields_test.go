package jsonschema

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Types for embedded-field resolution, each checked against what
// encoding/json does with it.

type baseReq struct {
	Note int `json:"note"`
}

type outerBefore struct {
	Note string `json:"note,omitempty"` // encoding/json uses this one
	baseReq
}

type outerAfter struct {
	baseReq
	Note string `json:"note,omitempty"`
}

type SameA struct {
	X string `json:"x"`
}

type SameB struct {
	X int `json:"x"`
}

// sameDepth is
//
//	struct {
//		SameA
//		SameB
//		Y string `json:"y"`
//	}
//
// built at run time, since go vet rejects the repeated tag in source.
var sameDepth = reflect.New(reflect.StructOf([]reflect.StructField{
	{Name: "SameA", Type: reflect.TypeFor[SameA](), Anonymous: true},
	{Name: "SameB", Type: reflect.TypeFor[SameB](), Anonymous: true},
	{Name: "Y", Type: reflect.TypeFor[string](), Tag: `json:"y"`},
})).Elem().Interface()

// sameDepthUntagged is the same conflict between untagged fields.
type sameDepthUntagged struct {
	untaggedX
	untaggedInt
	Y string `json:"y"`
}

type untaggedInt struct {
	X int
}

type taggedX struct {
	X int `json:"X"`
}

type untaggedX struct {
	X string
}

type taggedOverUntagged struct {
	untaggedX
	taggedX
}

type deepLeaf struct {
	Deep  int    `json:"deep"`
	Other string `json:"other"`
}

type deepMid struct {
	deepLeaf
}

type deepShadow struct {
	deepMid
	Deep string `json:"deep,omitempty"`
}

type midShadow struct {
	deepLeaf
	Deep bool `json:"deep"`
}

type twoLevels struct {
	midShadow
}

type namedEmbed struct {
	SameA `json:"a"`
	Y     string `json:"y"`
}

type innerLeaf struct {
	V int `json:"v"`
}

type unexportedNamed struct {
	innerLeaf `json:"in"`
	Y         int `json:"y"`
}

type unsettableNamed struct {
	*hidden `json:"h"`
	Y       int `json:"y"`
}

type selfEmbed struct {
	*selfEmbed
	X int `json:"x"`
}

type hidden struct {
	H int `json:"h"`
}

type unsettableEmbed struct {
	*hidden
	Y int `json:"y"`
}

type repeatedLeaf struct {
	R int `json:"r"`
}

type repeatedA struct{ repeatedLeaf }
type repeatedB struct{ repeatedLeaf }

type repeatedEmbed struct {
	repeatedA
	repeatedB
	Y int `json:"y"`
}

type quirkyTags struct {
	Bad     int    `json:"a\\b"`
	Strings []int  `json:"strings,string"`
	Number  int    `json:"number,string"`
	Ptr     *int   `json:"ptr,string"`
	Text    string `json:"text,string"`
}

// decodedKeys is the set of names json.Unmarshal fills into a fresh value of
// v's type, found by decoding each candidate name alone and checking the
// value changed. json.Unmarshal also matches names case-insensitively, so
// candidates must not differ only in case.
func decodedKeys(t *testing.T, v any, candidates []string) []string {
	t.Helper()
	typ := reflect.TypeOf(v)
	zero, _ := json.Marshal(reflect.New(typ).Interface())
	var got []string
	for _, name := range candidates {
		for _, value := range []string{`1`, `"1"`, `"\"1\""`, `true`, `[1]`, `{"x":"1"}`, `{"v":1}`} {
			p := reflect.New(typ)
			if !unmarshals(`{"`+name+`":`+value+`}`, p.Interface()) {
				continue
			}
			after, _ := json.Marshal(p.Interface())
			if string(after) != string(zero) {
				got = append(got, name)
				break
			}
		}
	}
	slices.Sort(got)
	return got
}

// unmarshals reports whether json.Unmarshal succeeds without panicking; an
// embedded pointer to an unexported struct with a tag name panics.
func unmarshals(doc string, v any) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return json.Unmarshal([]byte(doc), v) == nil
}

func propertyNames(schema map[string]any) []string {
	props, _ := schema["properties"].(map[string]any)
	return slices.Sorted(maps.Keys(props))
}

func TestEmbeddedFieldResolution(t *testing.T) {
	cases := []struct {
		name  string
		value any
		// want is the schema in each dialect.
		claude, strict string
	}{
		{
			name:   "outer before embedded",
			value:  outerBefore{},
			claude: `{"additionalProperties":false,"properties":{"note":{"type":"string"}},"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"note":{"type":["string","null"]}},"required":["note"],"type":"object"}`,
		},
		{
			name:   "outer after embedded",
			value:  outerAfter{},
			claude: `{"additionalProperties":false,"properties":{"note":{"type":"string"}},"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"note":{"type":["string","null"]}},"required":["note"],"type":"object"}`,
		},
		{
			name:   "same-depth conflict",
			value:  sameDepth,
			claude: `{"additionalProperties":false,"properties":{"y":{"type":"string"}},"required":["y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"y":{"type":"string"}},"required":["y"],"type":"object"}`,
		},
		{
			name:   "same-depth conflict between untagged fields",
			value:  sameDepthUntagged{},
			claude: `{"additionalProperties":false,"properties":{"y":{"type":"string"}},"required":["y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"y":{"type":"string"}},"required":["y"],"type":"object"}`,
		},
		{
			name:   "tagged over untagged",
			value:  taggedOverUntagged{},
			claude: `{"additionalProperties":false,"properties":{"X":{"type":"integer"}},"required":["X"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"X":{"type":"integer"}},"required":["X"],"type":"object"}`,
		},
		{
			name:   "shadowed two levels down",
			value:  deepShadow{},
			claude: `{"additionalProperties":false,"properties":{"deep":{"type":"string"},"other":{"type":"string"}},"required":["other"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"deep":{"type":["string","null"]},"other":{"type":"string"}},"required":["other","deep"],"type":"object"}`,
		},
		{
			name:   "shadowed one level inside an embedded struct",
			value:  twoLevels{},
			claude: `{"additionalProperties":false,"properties":{"deep":{"type":"boolean"},"other":{"type":"string"}},"required":["other","deep"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"deep":{"type":"boolean"},"other":{"type":"string"}},"required":["other","deep"],"type":"object"}`,
		},
		{
			name:   "embedded struct with a name tag",
			value:  namedEmbed{},
			claude: `{"additionalProperties":false,"properties":{"a":{"additionalProperties":false,"properties":{"x":{"type":"string"}},"required":["x"],"type":"object"},"y":{"type":"string"}},"required":["a","y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"a":{"additionalProperties":false,"properties":{"x":{"type":"string"}},"required":["x"],"type":"object"},"y":{"type":"string"}},"required":["a","y"],"type":"object"}`,
		},
		{
			name:   "unexported embedded struct with a name tag",
			value:  unexportedNamed{},
			claude: `{"additionalProperties":false,"properties":{"in":{"additionalProperties":false,"properties":{"v":{"type":"integer"}},"required":["v"],"type":"object"},"y":{"type":"integer"}},"required":["in","y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"in":{"additionalProperties":false,"properties":{"v":{"type":"integer"}},"required":["v"],"type":"object"},"y":{"type":"integer"}},"required":["in","y"],"type":"object"}`,
		},
		{
			name:   "embedded pointer to an unexported struct with a name tag",
			value:  unsettableNamed{},
			claude: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
		},
		{
			name:   "struct embedding itself",
			value:  selfEmbed{},
			claude: `{"additionalProperties":false,"properties":{"x":{"type":"integer"}},"required":["x"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"x":{"type":"integer"}},"required":["x"],"type":"object"}`,
		},
		{
			name:   "embedded pointer to an unexported struct",
			value:  unsettableEmbed{},
			claude: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
		},
		{
			name:   "same struct embedded twice at one depth",
			value:  repeatedEmbed{},
			claude: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"y":{"type":"integer"}},"required":["y"],"type":"object"}`,
		},
		{
			name:   "invalid tag names and ,string on non-scalars",
			value:  quirkyTags{},
			claude: `{"additionalProperties":false,"properties":{"Bad":{"type":"integer"},"number":{"type":"string"},"ptr":{"type":"string"},"strings":{"items":{"type":"integer"},"type":"array"},"text":{"type":"string"}},"required":["Bad","strings","number","ptr","text"],"type":"object"}`,
			strict: `{"additionalProperties":false,"properties":{"Bad":{"type":"integer"},"number":{"type":"string"},"ptr":{"type":["string","null"]},"strings":{"items":{"type":"integer"},"type":"array"},"text":{"type":"string"}},"required":["Bad","strings","number","ptr","text"],"type":"object"}`,
		},
	}

	for _, c := range cases {
		for _, d := range []struct {
			dialect Dialect
			want    string
		}{{DialectClaude, c.claude}, {DialectOpenAIStrict, c.strict}} {
			schema, err := FromTypeFor(d.dialect, c.value)
			if err != nil {
				t.Errorf("%s (dialect %d): %v", c.name, d.dialect, err)
				continue
			}
			out, _ := json.Marshal(schema)
			if string(out) != d.want {
				t.Errorf("%s (dialect %d):\n got %s\nwant %s", c.name, d.dialect, out, d.want)
			}
			if d.dialect == DialectOpenAIStrict {
				if err := CheckStrict(out); err != nil {
					t.Errorf("%s: CheckStrict: %v", c.name, err)
				}
			}
			// Required never repeats a name.
			if req, _ := schema["required"].([]string); len(slices.Compact(slices.Sorted(slices.Values(req)))) != len(req) {
				t.Errorf("%s (dialect %d): required %v repeats a name", c.name, d.dialect, req)
			}
		}

		// The properties are exactly what json.Unmarshal fills in.
		schema, _ := FromType(c.value)
		candidates := []string{"note", "y", "deep", "other", "a", "h", "in", "r", "Bad", "a\\b", "strings", "number", "ptr", "text"}
		if strings.Contains(c.name, "tagged") {
			candidates = append(candidates, "X")
		} else {
			candidates = append(candidates, "x")
		}
		if got, want := propertyNames(schema), decodedKeys(t, c.value, candidates); !slices.Equal(got, want) {
			t.Errorf("%s: properties %v, json.Unmarshal fills %v", c.name, got, want)
		}
	}
}

// The issue's first example: the schema's note is the outer optional string,
// so a document following it decodes.
func TestEmbeddedOuterFieldDecodes(t *testing.T) {
	out, _ := json.Marshal(outerBefore{Note: "s"})
	if string(out) != `{"note":"s"}` {
		t.Fatalf("json.Marshal = %s", out)
	}
	for _, d := range []Dialect{DialectClaude, DialectOpenAIStrict} {
		schema, err := FromTypeJSONFor(d, outerBefore{})
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(schema, out); err != nil {
			t.Errorf("dialect %d: json.Marshal output fails the schema: %v", d, err)
		}
		if err := Validate(schema, []byte(`{"note":1}`)); err == nil {
			t.Errorf("dialect %d: schema accepts an integer note, which doesn't decode", d)
		}
	}
}

// Types without conflicts keep exactly the schemas they had.
func TestEmbeddedNoConflictUnchanged(t *testing.T) {
	type inner struct {
		A string `json:"a"`
		B int    `json:"b,omitempty"`
	}
	type outer struct {
		First string `json:"first"`
		inner
		Last *inner `json:"last,omitempty"`
	}
	want := map[Dialect]string{
		DialectClaude:       `{"additionalProperties":false,"properties":{"a":{"type":"string"},"b":{"type":"integer"},"first":{"type":"string"},"last":{"additionalProperties":false,"properties":{"a":{"type":"string"},"b":{"type":"integer"}},"required":["a"],"type":"object"}},"required":["first","a"],"type":"object"}`,
		DialectOpenAIStrict: `{"additionalProperties":false,"properties":{"a":{"type":"string"},"b":{"type":["integer","null"]},"first":{"type":"string"},"last":{"anyOf":[{"additionalProperties":false,"properties":{"a":{"type":"string"},"b":{"type":["integer","null"]}},"required":["a","b"],"type":"object"},{"type":"null"}]}},"required":["first","a","b","last"],"type":"object"}`,
	}
	for d, w := range want {
		out, err := FromTypeJSONFor(d, outer{})
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != w {
			t.Errorf("dialect %d:\n got %s\nwant %s", d, out, w)
		}
	}
}

func TestEmbeddedFieldErrorNamesDeclaringStruct(t *testing.T) {
	type withMap struct {
		M map[string]int `json:"m"`
	}
	type outer struct{ withMap }
	_, err := FromTypeFor(DialectOpenAIStrict, outer{})
	if err == nil || !strings.Contains(err.Error(), "field withMap.M") {
		t.Errorf("err = %v, want it to name withMap.M", err)
	}
}
