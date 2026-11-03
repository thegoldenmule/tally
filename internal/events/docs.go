package events

import (
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
)

// FieldDoc documents one payload field.
type FieldDoc struct {
	// Name is the JSON path, dotted for nested objects ("proposal_snapshot.confidence").
	Name string `json:"name"`
	// Type is a JSON-ish type: string, integer, number, boolean, time,
	// object, any, or "[]T" / "map[string]T".
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
	Doc      string `json:"doc,omitempty"`
	Enum     string `json:"enum,omitempty"`
}

// TypeDoc documents one registered payload, generated from the registry by
// reflection over the payload struct (json and doc struct tags).
type TypeDoc struct {
	Type     string     `json:"type"`
	Version  int        `json:"version"`
	Latest   bool       `json:"latest"`
	Category Category   `json:"category"`
	Stream   string     `json:"stream"`
	Doc      string     `json:"doc"`
	GoType   string     `json:"go_type"`
	Fields   []FieldDoc `json:"fields"`
}

// Docs returns the documentation of every registration, in [Registry.Specs] order.
func (r *Registry) Docs() []TypeDoc {
	specs := r.Specs()
	out := make([]TypeDoc, 0, len(specs))
	for _, s := range specs {
		latest, _ := r.Latest(s.Type)
		out = append(out, TypeDoc{
			Type: s.Type, Version: s.Version, Latest: latest.Version == s.Version,
			Category: s.Category, Stream: s.Stream, Doc: s.Doc,
			GoType: s.GoType.String(), Fields: fieldDocs(s.GoType, "", 0),
		})
	}
	return out
}

// WriteDocs writes the catalog as Markdown ("md") or JSON ("json").
func (r *Registry) WriteDocs(w io.Writer, format string) error {
	docs := r.Docs()
	switch format {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(docs)
	case "md", "":
	default:
		return fmt.Errorf("events: unknown docs format %q (want md or json)", format)
	}
	var b strings.Builder
	b.WriteString("# tally event catalog\n\nGenerated from the events registry (`tally events types`).\n")
	for _, cat := range []Category{CategoryObservation, CategoryUserAction, CategorySystem, ""} {
		var section []TypeDoc
		for _, d := range docs {
			if d.Category == cat {
				section = append(section, d)
			}
		}
		if len(section) == 0 {
			continue
		}
		title := map[Category]string{CategoryObservation: "Observations", CategoryUserAction: "User actions", CategorySystem: "System and integration", "": "Other"}[cat]
		fmt.Fprintf(&b, "\n## %s\n", title)
		for _, d := range section {
			latest := ""
			if d.Latest {
				latest = ", latest"
			}
			fmt.Fprintf(&b, "\n### `%s` v%d%s\n\nStream `%s` · Go `%s`\n\n%s\n\n", d.Type, d.Version, latest, d.Stream, d.GoType, d.Doc)
			if len(d.Fields) == 0 {
				b.WriteString("No fields.\n")
				continue
			}
			b.WriteString("| Field | Type | Notes |\n|---|---|---|\n")
			for _, f := range d.Fields {
				notes := f.Doc
				if f.Enum != "" {
					notes = strings.TrimSpace(notes + " (" + strings.ReplaceAll(f.Enum, ",", " | ") + ")")
				}
				opt := ""
				if f.Optional {
					opt = "?"
				}
				fmt.Fprintf(&b, "| `%s%s` | %s | %s |\n", f.Name, opt, strings.ReplaceAll(f.Type, "|", "\\|"), strings.ReplaceAll(notes, "|", "\\|"))
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var (
	timeType          = reflect.TypeFor[time.Time]()
	rawType           = reflect.TypeFor[json.RawMessage]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

func fieldDocs(t reflect.Type, prefix string, depth int) []FieldDoc {
	var out []FieldDoc
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		ft := f.Type
		optional := strings.Contains(opts, "omitempty")
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
			optional = true
		}
		if f.Anonymous && name == "" && ft.Kind() == reflect.Struct {
			out = append(out, fieldDocs(ft, prefix, depth)...)
			continue
		}
		if name == "" {
			name = f.Name
		}
		full := prefix + name
		typ := typeName(ft)
		out = append(out, FieldDoc{Name: full, Type: typ, Optional: optional, Doc: f.Tag.Get("doc"), Enum: f.Tag.Get("enum")})
		if typ == "object" && depth < 3 {
			out = append(out, fieldDocs(ft, full+".", depth+1)...)
		}
		if strings.HasPrefix(typ, "[]object") && depth < 3 {
			out = append(out, fieldDocs(ft.Elem(), full+"[].", depth+1)...)
		}
	}
	return out
}

func typeName(t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == timeType:
		return "time"
	case t == rawType:
		return "any"
	case t.Implements(textMarshalerType):
		return "string"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "[]" + typeName(t.Elem())
	case reflect.Map:
		return "map[string]" + typeName(t.Elem())
	case reflect.Struct:
		return "object"
	}
	return "any"
}
