package jsonschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

type mouseLike struct {
	Action   string   `json:"action" enum:"click,move"`
	Selector *string  `json:"selector,omitempty"`
	X        *float64 `json:"x,omitempty"`
}

type keyboardLike struct {
	Action string `json:"action" enum:"type,press"`
	Text   string `json:"text"`
}

type namedA struct {
	Name string `json:"name" description:"a: the name"`
}

type namedB struct {
	Name string `json:"name" description:"b: the name"`
}

func TestUnionOf(t *testing.T) {
	schema, err := UnionOf(mouseLike{}, keyboardLike{})
	if err != nil {
		t.Fatal(err)
	}

	if schema["type"] != "object" || schema["additionalProperties"] != false {
		t.Fatalf("envelope = %v", schema)
	}
	props := schema["properties"].(map[string]any)

	for _, field := range []string{"action", "selector", "x", "text"} {
		if _, ok := props[field]; !ok {
			t.Errorf("missing field %q", field)
		}
	}

	// All fields optional: no required key at all.
	if _, ok := schema["required"]; ok {
		t.Error("union schema should have no required fields")
	}

	gotEnum := props["action"].(map[string]any)["enum"].([]any)
	wantEnum := []any{"click", "move", "type", "press"}
	if !reflect.DeepEqual(gotEnum, wantEnum) {
		t.Errorf("action enum = %v, want %v", gotEnum, wantEnum)
	}
}

func TestUnionOfMergesDescriptions(t *testing.T) {
	schema, err := UnionOf(namedA{}, namedB{})
	if err != nil {
		t.Fatal(err)
	}
	desc := schema["properties"].(map[string]any)["name"].(map[string]any)["description"]
	if desc != "a: the name; b: the name" {
		t.Errorf("description = %q", desc)
	}
}

func TestUnionOfTypeConflict(t *testing.T) {
	type a struct {
		V string `json:"v"`
	}
	type b struct {
		V int `json:"v"`
	}
	if _, err := UnionOf(a{}, b{}); err == nil {
		t.Fatal("expected a type-conflict error")
	}
}

func TestUnionOfDeterministicJSON(t *testing.T) {
	// Generated schemas often end up embedded in prompts; unstable bytes
	// would invalidate prompt caches on every run.
	first, err := UnionOf(mouseLike{}, keyboardLike{})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	for i := 0; i < 10; i++ {
		next, err := UnionOf(mouseLike{}, keyboardLike{})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(next)
		if string(a) != string(b) {
			t.Fatalf("UnionOf JSON is not deterministic:\n%s\n%s", a, b)
		}
	}
}

func TestEnumTag(t *testing.T) {
	schema, err := FromType(keyboardLike{})
	if err != nil {
		t.Fatal(err)
	}
	enum := schema["properties"].(map[string]any)["action"].(map[string]any)["enum"].([]any)
	if !reflect.DeepEqual(enum, []any{"type", "press"}) {
		t.Errorf("enum = %v", enum)
	}
}

type unionA struct {
	Kind string `json:"kind,omitempty" enum:"a,b"`
	Data struct {
		X int `json:"x"`
	} `json:"data,omitempty"`
	L []time.Time `json:"l,omitempty"`
}

type unionB struct {
	Kind string `json:"kind,omitempty"`
	Data struct {
		Y string `json:"y"`
	} `json:"data,omitempty"`
	L []string `json:"l,omitempty"`
}

func TestUnionOfAcceptsEveryVariant(t *testing.T) {
	docs := []string{
		`{"kind":"a"}`,
		`{"kind":"zzz"}`,
		`{"data":{"x":1}}`,
		`{"data":{"y":"hi"}}`,
		`{"l":["2026-12-19T00:00:00Z"]}`,
		`{"l":["not a time"]}`,
	}
	for _, order := range [][]any{{unionA{}, unionB{}}, {unionB{}, unionA{}}} {
		schema, err := UnionOf(order...)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range docs {
			if err := Validate(raw, []byte(doc)); err != nil {
				t.Errorf("UnionOf(%T, %T) rejects %s: %v", order[0], order[1], doc, err)
			}
		}
		// Still closed: an unknown nested field is rejected.
		if err := Validate(raw, []byte(`{"data":{"z":1}}`)); err == nil {
			t.Errorf("UnionOf(%T, %T) accepts an unknown nested field", order[0], order[1])
		}
	}
}

func TestUnionOfMergesNested(t *testing.T) {
	type a struct {
		Kind string    `json:"kind" enum:"a,b"`
		When time.Time `json:"when"`
		Data struct {
			Shared string `json:"shared" enum:"p"`
			X      int    `json:"x"`
		} `json:"data"`
		Any any `json:"any"`
	}
	type b struct {
		Kind string `json:"kind"`
		When string `json:"when"`
		Data struct {
			Shared string `json:"shared" enum:"q"`
			Y      string `json:"y"`
		} `json:"data"`
		Any int `json:"any"`
	}
	schema, err := UnionOf(a{}, b{})
	if err != nil {
		t.Fatal(err)
	}
	props := schema["properties"].(map[string]any)

	if _, ok := props["kind"].(map[string]any)["enum"]; ok {
		t.Errorf("kind keeps an enum only one variant has: %v", props["kind"])
	}
	if _, ok := props["when"].(map[string]any)["format"]; ok {
		t.Errorf("when keeps a format only one variant has: %v", props["when"])
	}
	if !reflect.DeepEqual(props["any"], map[string]any{}) {
		t.Errorf("any = %v, want {}", props["any"])
	}

	data := props["data"].(map[string]any)
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"shared": map[string]any{"type": "string", "enum": []any{"p", "q"}},
			"x":      map[string]any{"type": "integer"},
			"y":      map[string]any{"type": "string"},
		},
		"required":             []string{"shared"},
		"additionalProperties": false,
	}
	if !reflect.DeepEqual(data, want) {
		t.Errorf("data = %v, want %v", data, want)
	}

	// The same format on both sides is kept.
	type c struct {
		When time.Time `json:"when"`
	}
	schema, err = UnionOf(c{}, c{})
	if err != nil {
		t.Fatal(err)
	}
	when := schema["properties"].(map[string]any)["when"].(map[string]any)
	if when["format"] != "date-time" {
		t.Errorf("when = %v, want format date-time", when)
	}
}

func TestUnionOfNestedTypeConflict(t *testing.T) {
	type nestedA struct {
		Data struct {
			X int `json:"x"`
		} `json:"data"`
	}
	type nestedB struct {
		Data struct {
			X string `json:"x"`
		} `json:"data"`
	}
	type itemsA struct {
		L []int `json:"l"`
	}
	type itemsB struct {
		L []string `json:"l"`
	}
	type mapA struct {
		M map[string]int `json:"m"`
	}
	type mapB struct {
		M map[string]string `json:"m"`
	}
	type structM struct {
		M struct {
			K int `json:"k"`
		} `json:"m"`
	}
	for _, tc := range []struct {
		a, b any
		path string
	}{
		{nestedA{}, nestedB{}, `field "data.x"`},
		{itemsA{}, itemsB{}, `field "l[]"`},
		{mapA{}, mapB{}, `field "m{}"`},
		{mapA{}, structM{}, `field "m"`},
	} {
		_, err := UnionOf(tc.a, tc.b)
		if err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("UnionOf(%T, %T) error = %v, want one naming %s", tc.a, tc.b, err, tc.path)
		}
	}
}

func TestUnionOfDropsItemsFormat(t *testing.T) {
	schema, err := UnionOf(unionA{}, unionB{})
	if err != nil {
		t.Fatal(err)
	}
	l := schema["properties"].(map[string]any)["l"].(map[string]any)
	want := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	if !reflect.DeepEqual(l, want) {
		t.Errorf("l = %v, want %v", l, want)
	}
}

// An "anything" variant must not hide a type conflict between the typed
// variants, wherever it sits in the argument list or the nesting.
func TestUnionOfAnyDoesNotHideConflict(t *testing.T) {
	type anyV struct {
		V any `json:"v"`
	}
	type intV struct {
		V int `json:"v"`
	}
	type strV struct {
		V string `json:"v"`
	}
	orders := [][]any{
		{anyV{}, intV{}, strV{}},
		{intV{}, anyV{}, strV{}},
		{intV{}, strV{}, anyV{}},
	}
	for _, o := range orders {
		_, err := UnionOf(o...)
		if err == nil || !strings.Contains(err.Error(), `field "v"`) {
			t.Errorf("UnionOf(%T, %T, %T) error = %v, want conflict on field \"v\"", o[0], o[1], o[2], err)
		}
	}

	type anyD struct {
		D struct {
			X any `json:"x"`
		} `json:"d"`
	}
	type intD struct {
		D struct {
			X int `json:"x"`
		} `json:"d"`
	}
	type strD struct {
		D struct {
			X string `json:"x"`
		} `json:"d"`
	}
	for _, o := range [][]any{{anyD{}, intD{}, strD{}}, {intD{}, strD{}, anyD{}}} {
		_, err := UnionOf(o...)
		if err == nil || !strings.Contains(err.Error(), `field "d.x"`) {
			t.Errorf("nested: error = %v, want conflict on d.x", err)
		}
	}

	// Without a conflict, the result is {} in every order.
	for _, o := range [][]any{{anyV{}, intV{}}, {intV{}, anyV{}}} {
		got, err := UnionOf(o...)
		if err != nil {
			t.Fatal(err)
		}
		v := got["properties"].(map[string]any)["v"].(map[string]any)
		if len(v) != 0 {
			t.Errorf("v = %v, want {}", v)
		}
	}
}
