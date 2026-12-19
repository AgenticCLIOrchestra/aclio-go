package jsonschema

import (
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

// level is a TextMarshaler of an integer kind: encoding/json writes it as a
// string.
type level int

func (l level) MarshalText() ([]byte, error) { return []byte("lvl" + string(rune('0'+l))), nil }

func (l *level) UnmarshalText(b []byte) error {
	s, ok := strings.CutPrefix(string(b), "lvl")
	if !ok || len(s) != 1 {
		return errors.New("bad level")
	}
	*l = level(s[0] - '0')
	return nil
}

// ptrText is a struct whose MarshalText has a pointer receiver.
type ptrText struct{ s string }

func (p *ptrText) MarshalText() ([]byte, error) { return []byte(p.s), nil }
func (p *ptrText) UnmarshalText(b []byte) error { p.s = string(b); return nil }

// textByte is a byte kind that marshals itself, so a slice of it is an array.
type textByte byte

func (b textByte) MarshalText() ([]byte, error) { return []byte{'a' + byte(b)}, nil }
func (b *textByte) UnmarshalText(t []byte) error {
	*b = textByte(t[0] - 'a')
	return nil
}

type byteArray struct {
	H [4]byte `json:"h"`
}

type byteSlice struct {
	B []byte `json:"b"`
}

type textBytes struct {
	B []textByte `json:"b"`
}

type intEnum struct {
	N int `json:"n" enum:"1, 2,3"`
}

type typedEnums struct {
	U  uint8   `json:"u" enum:"0,255"`
	F  float64 `json:"f" enum:"0.5,1"`
	F3 float32 `json:"f3" enum:"0.1,0.5"`
	B  bool    `json:"b" enum:"true"`
	S  int     `json:"s,string" enum:"1,2"`
	L  level   `json:"l" enum:"lvl1,lvl2"`
	Xs []int   `json:"xs" enum:"1,2"`
	Ss []string
	P  *int `json:"p,omitempty" enum:"7,8"`
}

type sliceEnum struct {
	Tags []string `json:"tags" enum:"a,b"`
}

type textMarshalers struct {
	L    level      `json:"l"`
	LP   *level     `json:"lp"`
	P    ptrText    `json:"p"`
	Addr netip.Addr `json:"addr"`
}

type omitZero struct {
	T time.Time `json:"t,omitzero"`
	N int       `json:"n,omitzero"`
}

// TestSchemaMatchesEncodingJSON checks, for each case, that the schema
// describes what encoding/json writes: the value's own json.Marshal output
// validates, decodes back to the value, and the shape the schema used to
// describe (which json.Unmarshal rejects) fails validation.
func TestSchemaMatchesEncodingJSON(t *testing.T) {
	lvl, seven := level(2), 7
	cases := []struct {
		name     string
		v        any // a pointer, so pointer-receiver marshallers run
		dialects []Dialect
		prop     string // a property and its expected schema in DialectClaude
		want     string
		reject   string // a document the schema must now reject
	}{
		{
			name: "byte array", v: &byteArray{H: [4]byte{1, 2, 3, 4}},
			prop: "h", want: `{"type":"array","items":{"type":"integer"}}`,
			reject: `{"h":"AQIDBA=="}`,
		},
		{
			name: "byte slice", v: &byteSlice{B: []byte{1, 2, 3, 4}},
			prop: "b", want: `{"type":"string"}`,
			reject: `{"b":[1,2,3,4]}`,
		},
		{
			name: "byte slice of TextMarshalers", v: &textBytes{B: []textByte{0, 1}},
			prop: "b", want: `{"type":"array","items":{"type":"string"}}`,
			reject: `{"b":"AAE="}`,
		},
		{
			name: "integer enum", v: &intEnum{N: 2},
			prop: "n", want: `{"type":"integer","enum":[1,2,3]}`,
			reject: `{"n":"2"}`,
		},
		{
			name: "typed enums", v: &typedEnums{U: 255, F: 0.5, F3: 0.1, B: true, S: 2, L: 1, Xs: []int{2, 1}, Ss: []string{}, P: &seven},
			prop: "u", want: `{"type":"integer","enum":[0,255]}`,
			reject: `{"u":255,"f":0.5,"f3":0.1,"b":"true","s":"2","l":"lvl1","xs":[2],"Ss":[]}`,
		},
		{
			name: "slice enum", v: &sliceEnum{Tags: []string{"b", "a"}},
			prop: "tags", want: `{"type":"array","items":{"type":"string","enum":["a","b"]}}`,
			reject: `{"tags":["c"]}`,
		},
		{
			name: "TextMarshalers", v: &textMarshalers{L: 1, LP: &lvl, P: ptrText{"x"}, Addr: netip.MustParseAddr("10.0.0.1")},
			prop: "l", want: `{"type":"string"}`,
			reject: `{"l":1,"lp":"lvl2","p":"x","addr":"10.0.0.1"}`,
		},
		{
			name: "omitzero zero", v: &omitZero{}, dialects: []Dialect{DialectClaude},
			prop: "t", want: `{"type":"string","format":"date-time"}`,
			reject: `{"t":1}`,
		},
		{
			name: "omitzero set", v: &omitZero{T: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC), N: 3},
			prop: "n", want: `{"type":"integer"}`,
			reject: `{"t":"2026-12-19T00:00:00Z","n":"3"}`,
		},
	}
	for _, tc := range cases {
		dialects := tc.dialects
		if dialects == nil {
			dialects = []Dialect{DialectClaude, DialectOpenAIStrict}
		}
		for _, d := range dialects {
			t.Run(tc.name, func(t *testing.T) {
				schema, err := FromTypeJSONFor(d, tc.v)
				if err != nil {
					t.Fatal(err)
				}
				if err := ValidateValue(schema, tc.v); err != nil {
					doc, _ := json.Marshal(tc.v)
					t.Errorf("dialect %d: json.Marshal output %s fails the schema %s: %v", d, doc, schema, err)
				}
				if err := Validate(schema, []byte(tc.reject)); err == nil {
					t.Errorf("dialect %d: schema %s accepts %s", d, schema, tc.reject)
				}

				doc, err := json.Marshal(tc.v)
				if err != nil {
					t.Fatal(err)
				}
				back := reflect.New(reflect.TypeOf(tc.v).Elem())
				if err := json.Unmarshal(doc, back.Interface()); err != nil {
					t.Fatalf("decoding %s: %v", doc, err)
				}
				if !reflect.DeepEqual(back.Interface(), tc.v) {
					t.Errorf("%s decodes to %+v, want %+v", doc, back.Elem(), reflect.ValueOf(tc.v).Elem())
				}

				if d != DialectClaude {
					return
				}
				var parsed map[string]any
				if err := json.Unmarshal(schema, &parsed); err != nil {
					t.Fatal(err)
				}
				got, _ := json.Marshal(parsed["properties"].(map[string]any)[tc.prop])
				if !sameJSON(t, got, []byte(tc.want)) {
					t.Errorf("property %s = %s, want %s", tc.prop, got, tc.want)
				}
			})
		}
	}
}

func TestTypedEnumSchemas(t *testing.T) {
	for d, want := range map[Dialect]string{
		DialectClaude: `{"type":"object","additionalProperties":false,
			"required":["u","f","f3","b","s","l","xs","Ss"],
			"properties":{
				"u":{"type":"integer","enum":[0,255]},
				"f":{"type":"number","enum":[0.5,1]},
				"f3":{"type":"number","enum":[0.1,0.5]},
				"b":{"type":"boolean","enum":[true]},
				"s":{"type":"string","enum":["1","2"]},
				"l":{"type":"string","enum":["lvl1","lvl2"]},
				"xs":{"type":"array","items":{"type":"integer","enum":[1,2]}},
				"Ss":{"type":"array","items":{"type":"string"}},
				"p":{"type":"integer","enum":[7,8]}}}`,
		DialectOpenAIStrict: `{"type":"object","additionalProperties":false,
			"required":["u","f","f3","b","s","l","xs","Ss","p"],
			"properties":{
				"u":{"type":"integer","enum":[0,255]},
				"f":{"type":"number","enum":[0.5,1]},
				"f3":{"type":"number","enum":[0.1,0.5]},
				"b":{"type":"boolean","enum":[true]},
				"s":{"type":"string","enum":["1","2"]},
				"l":{"type":"string","enum":["lvl1","lvl2"]},
				"xs":{"type":"array","items":{"type":"integer","enum":[1,2]}},
				"Ss":{"type":"array","items":{"type":"string"}},
				"p":{"type":["integer","null"],"enum":[7,8,null]}}}`,
	} {
		got, err := FromTypeJSONFor(d, typedEnums{})
		if err != nil {
			t.Fatal(err)
		}
		if !sameJSON(t, got, []byte(want)) {
			t.Errorf("dialect %d:\n got %s\nwant %s", d, got, want)
		}
	}
}

func TestOmitZeroStrictNullable(t *testing.T) {
	got, err := FromTypeJSONFor(DialectOpenAIStrict, omitZero{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"object","additionalProperties":false,"required":["t","n"],
		"properties":{"t":{"type":["string","null"],"format":"date-time"},"n":{"type":["integer","null"]}}}`
	if !sameJSON(t, got, []byte(want)) {
		t.Errorf("got %s, want %s", got, want)
	}
	if err := Validate(got, []byte(`{"t":null,"n":null}`)); err != nil {
		t.Errorf("nulls rejected: %v", err)
	}
}

func TestEnumTagErrors(t *testing.T) {
	cases := []struct {
		v    any
		want string
	}{
		{struct {
			N int `enum:"1,x"`
		}{}, `field .N: jsonschema: enum value "x" is not a valid integer for int`},
		{struct {
			N uint `enum:"-1"`
		}{}, `enum value "-1" is not a valid integer for uint`},
		{struct {
			N int8 `enum:"300"`
		}{}, `enum value "300" is not a valid integer for int8`},
		{struct {
			F float64 `enum:"NaN"`
		}{}, `enum value "NaN" is not a valid number for float64`},
		{struct {
			B bool `enum:"maybe"`
		}{}, `enum value "maybe" is not a valid boolean for bool`},
		{struct {
			Xs []int `enum:"a"`
		}{}, `enum value "a" is not a valid integer for int`},
		{struct {
			C nested `enum:"a"`
		}{}, `enum tag on jsonschema.nested, a JSON object`},
	}
	for _, tc := range cases {
		for _, d := range []Dialect{DialectClaude, DialectOpenAIStrict} {
			_, err := FromTypeFor(d, tc.v)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%T in dialect %d: err = %v, want it to contain %q", tc.v, d, err, tc.want)
			}
		}
	}
}

func TestUnionOfTypedEnums(t *testing.T) {
	type a struct {
		N int `json:"n,omitempty" enum:"1,2"`
	}
	type b struct {
		N uint `json:"n,omitempty" enum:"2,3"`
	}
	schema, err := UnionOf(a{}, b{})
	if err != nil {
		t.Fatal(err)
	}
	enum := schema["properties"].(map[string]any)["n"].(map[string]any)["enum"]
	if !reflect.DeepEqual(enum, []any{json.Number("1"), json.Number("2"), json.Number("3")}) {
		t.Errorf("enum = %#v", enum)
	}
}
