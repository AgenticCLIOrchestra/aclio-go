package jsonschema

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"unicode"
)

// jsonField is one field of a struct as encoding/json sees it.
type jsonField struct {
	name      string              // JSON name: the tag's, else the Go field's
	tag       bool                // whether name came from the tag
	index     []int               // index path from the outer struct
	field     reflect.StructField // the field itself
	parent    reflect.Type        // the struct declaring it
	omitEmpty bool
	omitZero  bool // Go 1.24+: omitted when zero, so optional like omitEmpty
	quoted    bool // `,string` on a scalar, which encoding/json honours
	// unsettable: reached through (or itself) an embedded pointer to an
	// unexported struct type, which json.Unmarshal can't allocate.
	unsettable bool
}

// structFields lists the fields encoding/json encodes and decodes for the
// struct type t, mirroring its typeFields: embedded structs without a tag
// name are walked breadth first, each struct type once; then, per JSON name,
// the shallowest field wins, at that depth a single tagged field wins, and
// any other tie drops the name. The winners come in index order (declaration
// order, an embedded struct's fields where it is embedded).
//
// A winner reached through an embedded pointer to an unexported struct type
// is left out after the resolution, so that it still shadows or cancels
// deeper fields: json.Unmarshal fails on it ("cannot set embedded pointer to
// unexported struct") while the pointer is nil, as it is in a fresh value.
func structFields(t reflect.Type) []jsonField {
	type embed struct {
		typ        reflect.Type
		index      []int
		unsettable bool
	}
	var current []embed
	next := []embed{{typ: t}}
	var count, nextCount map[reflect.Type]int
	visited := map[reflect.Type]bool{}
	var fields []jsonField

	for len(next) > 0 {
		current, next = next, nil
		count, nextCount = nextCount, map[reflect.Type]int{}

		for _, e := range current {
			// Each struct type is walked once, which also ends a struct
			// embedding itself through a pointer.
			if visited[e.typ] {
				continue
			}
			visited[e.typ] = true

			for i := 0; i < e.typ.NumField(); i++ {
				sf := e.typ.Field(i)
				if sf.Anonymous {
					et := sf.Type
					if et.Kind() == reflect.Pointer {
						et = et.Elem()
					}
					// An unexported embedded non-struct has nothing to
					// promote.
					if !sf.IsExported() && et.Kind() != reflect.Struct {
						continue
					}
				} else if !sf.IsExported() {
					continue
				}
				tag := sf.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts := parseJSONTag(tag)
				if !isValidTag(name) {
					name = ""
				}
				index := make([]int, len(e.index)+1)
				copy(index, e.index)
				index[len(e.index)] = i

				ft := sf.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				unsettable := e.unsettable || (!sf.IsExported() && sf.Type.Kind() == reflect.Pointer)

				// A tagged, non-embedded or non-struct field is recorded; an
				// untagged embedded struct is walked at the next depth.
				if name != "" || !sf.Anonymous || ft.Kind() != reflect.Struct {
					f := jsonField{
						name:       name,
						tag:        name != "",
						index:      index,
						field:      sf,
						parent:     e.typ,
						omitEmpty:  opts["omitempty"],
						omitZero:   opts["omitzero"],
						quoted:     opts["string"] && isQuotable(ft.Kind()),
						unsettable: unsettable,
					}
					if f.name == "" {
						f.name = sf.Name
					}
					fields = append(fields, f)
					// The same struct type embedded twice at one depth: its
					// fields tie with themselves and cancel out.
					if count[e.typ] > 1 {
						fields = append(fields, f)
					}
					continue
				}

				nextCount[ft]++
				if nextCount[ft] == 1 {
					next = append(next, embed{typ: ft, index: index, unsettable: unsettable})
				}
			}
		}
	}

	slices.SortFunc(fields, func(a, b jsonField) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		if c := cmp.Compare(len(a.index), len(b.index)); c != 0 {
			return c
		}
		if a.tag != b.tag {
			if a.tag {
				return -1
			}
			return 1
		}
		return slices.Compare(a.index, b.index)
	})

	var out []jsonField
	for i := 0; i < len(fields); {
		j := i + 1
		for j < len(fields) && fields[j].name == fields[i].name {
			j++
		}
		group := fields[i:j]
		i = j
		// The first sorts shallowest, then tagged; if the second matches it
		// on both, no field dominates and the name is dropped.
		if len(group) > 1 && len(group[0].index) == len(group[1].index) && group[0].tag == group[1].tag {
			continue
		}
		if !group[0].unsettable {
			out = append(out, group[0])
		}
	}

	slices.SortFunc(out, func(a, b jsonField) int { return slices.Compare(a.index, b.index) })
	return out
}

// isQuotable reports whether encoding/json honours `,string` on a field of
// kind k; it ignores the option on any other kind.
func isQuotable(k reflect.Kind) bool {
	switch k {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.String:
		return true
	}
	return false
}

// isValidTag reports whether s is a tag name encoding/json accepts; a field
// with any other tag name keeps its Go name.
func isValidTag(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
			// Backslash and quote chars are reserved, but otherwise any
			// punctuation chars are allowed in a tag name.
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}
