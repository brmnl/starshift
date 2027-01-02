package jsonschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Types of the tests. Their members follow the conventions of the
// documents.
type (
	stamp string
	state string
	code  string
	free  struct{}

	common struct {
		Kind    string `json:"kind"`
		Started stamp  `json:"started_at"`
	}

	part struct {
		Name string  `json:"name"`
		Note *string `json:"note"`
	}

	sample struct {
		common
		Count      int       `json:"count"`
		DurationMS int64     `json:"duration_ms"`
		Ratio      float64   `json:"ratio"`
		Enabled    bool      `json:"enabled"`
		Note       *string   `json:"note"`
		Tags       []string  `json:"tags"`
		Parts      []part    `json:"parts"`
		Until      *stamp    `json:"until"`
		State      state     `json:"state"`
		Code       code      `json:"code"`
		Later      *struct{} `json:"later"`
		Skipped    string    `json:"-"`
		hidden     string
	}
)

// namedTypes returns the rules of the named types of the tests.
func namedTypes() map[reflect.Type]*Schema {
	return map[reflect.Type]*Schema{
		reflect.TypeFor[stamp](): DateTime(),
		reflect.TypeFor[state](): Closed("on", "off"),
		reflect.TypeFor[code]():  Open("codes"),
		reflect.TypeFor[free]():  Any("A value of any form."),
	}
}

func TestGenerate(t *testing.T) {
	const (
		timestamp = `"description":"Timestamp in RFC 3339 form in UTC."`
		closed    = `"description":"Closed enumeration: no value is added within a major version."`
		open      = `"description":"Open enumeration of codes: values are added within a major version, and a reader treats a value that it does not know as unknown."`
	)
	tests := []struct {
		name string
		typ  reflect.Type
		want string
	}{
		{name: "string", typ: reflect.TypeFor[string](), want: `{"type":"string"}`},
		{name: "boolean", typ: reflect.TypeFor[bool](), want: `{"type":"boolean"}`},
		{name: "integer", typ: reflect.TypeFor[int64](), want: `{"type":"integer"}`},
		{name: "unsigned_integer", typ: reflect.TypeFor[uint16](), want: `{"type":"integer"}`},
		{name: "number", typ: reflect.TypeFor[float64](), want: `{"type":"number"}`},
		{name: "value_that_can_be_null", typ: reflect.TypeFor[*string](), want: `{"type":["string","null"]}`},
		{name: "list", typ: reflect.TypeFor[[]int](), want: `{"type":"array","items":{"type":"integer"}}`},
		{name: "list_of_values_that_can_be_null", typ: reflect.TypeFor[[]*string](), want: `{"type":"array","items":{"type":["string","null"]}}`},
		{name: "object_without_members", typ: reflect.TypeFor[struct{}](), want: `{"type":"object","properties":{},"additionalProperties":true}`},
		{name: "timestamp", typ: reflect.TypeFor[stamp](), want: `{` + timestamp + `,"type":"string","format":"date-time"}`},
		{name: "closed_enumeration", typ: reflect.TypeFor[state](), want: `{` + closed + `,"type":"string","enum":["on","off"]}`},
		{name: "open_enumeration", typ: reflect.TypeFor[code](), want: `{` + open + `,"type":"string"}`},
		{name: "value_of_any_form", typ: reflect.TypeFor[free](), want: `{"description":"A value of any form."}`},
		{name: "value_of_any_form_or_null", typ: reflect.TypeFor[*free](), want: `{"description":"A value of any form."}`},
		{name: "list_of_values_of_any_form", typ: reflect.TypeFor[[]free](), want: `{"type":"array","items":{"description":"A value of any form."}}`},
		{
			name: "object",
			typ:  reflect.TypeFor[sample](),
			want: `{"type":"object","properties":{` +
				`"kind":{"type":"string"},` +
				`"started_at":{` + timestamp + `,"type":"string","format":"date-time"},` +
				`"count":{"type":"integer"},` +
				`"duration_ms":{"type":"integer"},` +
				`"ratio":{"type":"number"},` +
				`"enabled":{"type":"boolean"},` +
				`"note":{"type":["string","null"]},` +
				`"tags":{"type":"array","items":{"type":"string"}},` +
				`"parts":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"note":{"type":["string","null"]}},"required":["name","note"],"additionalProperties":true}},` +
				`"until":{` + timestamp + `,"type":["string","null"],"format":"date-time"},` +
				`"state":{` + closed + `,"type":"string","enum":["on","off"]},` +
				`"code":{` + open + `,"type":"string"},` +
				`"later":{"type":["object","null"],"properties":{},"additionalProperties":true}` +
				`},"required":["kind","started_at","count","duration_ms","ratio","enabled","note","tags","parts","until","state","code","later"],"additionalProperties":true}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema, err := Generate(tt.typ, namedTypes())
			if err != nil {
				t.Fatalf("Generate: got error %v, want none", err)
			}
			got, err := json.Marshal(schema)
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("schema:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestGenerate_DoesNotChangeTheNamedTypes(t *testing.T) {
	named := namedTypes()
	if _, err := Generate(reflect.TypeFor[sample](), named); err != nil {
		t.Fatalf("Generate: got error %v, want none", err)
	}
	unchanged := namedTypes()
	for typ, rule := range named {
		t.Run(typ.Name(), func(t *testing.T) {
			if want := unchanged[typ]; !reflect.DeepEqual(rule, want) {
				t.Errorf("rule after Generate: got %+v, want it unchanged, %+v", rule, want)
			}
		})
	}
}

// encoder is a type that writes its own JSON form.
type encoder struct{}

func (encoder) MarshalJSON() ([]byte, error) { return []byte(`"x"`), nil }

// textEncoder is a type that writes its own text form.
type textEncoder struct{}

func (*textEncoder) MarshalText() ([]byte, error) { return []byte("x"), nil }

func TestGenerate_Refuses(t *testing.T) {
	tests := []struct {
		name string
		typ  reflect.Type
		want string
	}{
		{name: "member_without_a_tag", typ: reflect.TypeFor[struct{ Name string }](), want: "has no member name"},
		{name: "member_with_an_empty_name", typ: reflect.TypeFor[struct {
			Name string `json:",omitempty"`
		}](), want: "has no member name"},
		{name: "member_that_can_be_left_out", typ: reflect.TypeFor[struct {
			Name string `json:"name,omitempty"`
		}](), want: `the option "omitempty"`},
		{name: "member_written_as_a_string", typ: reflect.TypeFor[struct {
			Count int `json:"count,string"`
		}](), want: `the option "string"`},
		{name: "name_in_mixed_case", typ: reflect.TypeFor[struct {
			Name string `json:"toolVersion"`
		}](), want: "not in lower case with underscores"},
		{name: "name_with_a_hyphen", typ: reflect.TypeFor[struct {
			Name string `json:"tool-version"`
		}](), want: "not in lower case with underscores"},
		{name: "name_that_ends_with_an_underscore", typ: reflect.TypeFor[struct {
			Name string `json:"tool_"`
		}](), want: "not in lower case with underscores"},
		{name: "name_twice", typ: reflect.StructOf([]reflect.StructField{
			{Name: "A", Type: reflect.TypeFor[string](), Tag: `json:"name"`},
			{Name: "B", Type: reflect.TypeFor[string](), Tag: `json:"name"`},
		}), want: "occurs twice"},
		{name: "name_twice_through_an_embedded_struct", typ: reflect.TypeFor[struct {
			common
			Kind string `json:"kind"`
		}](), want: "occurs twice"},
		{name: "embedded_pointer", typ: reflect.TypeFor[struct{ *common }](), want: "is no struct"},
		{name: "map", typ: reflect.TypeFor[struct {
			Scope map[string]any `json:"scope"`
		}](), want: "not known from the type"},
		{name: "interface", typ: reflect.TypeFor[struct {
			Value any `json:"value"`
		}](), want: "not known from the type"},
		{name: "type_that_encodes_itself", typ: reflect.TypeFor[struct {
			At time.Time `json:"at"`
		}](), want: "encodes itself"},
		{name: "type_that_writes_its_json_form", typ: reflect.TypeFor[[]encoder](), want: "encodes itself"},
		{name: "type_that_writes_its_text_form", typ: reflect.TypeFor[textEncoder](), want: "encodes itself"},
		{name: "list_of_bytes", typ: reflect.TypeFor[[]byte](), want: "list of bytes"},
		{name: "enumeration_that_can_be_null", typ: reflect.TypeFor[*state](), want: "pointer to an enumeration"},
		{name: "pointer_to_a_pointer", typ: reflect.TypeFor[**string](), want: "value that can be null"},
		{name: "function", typ: reflect.TypeFor[func()](), want: "not known from the type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema, err := Generate(tt.typ, namedTypes())
			if err == nil {
				t.Fatalf("Generate: got the schema %+v, want an error", schema)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Generate: got error %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestSchema_Encode(t *testing.T) {
	schema, err := Generate(reflect.TypeFor[part](), nil)
	if err != nil {
		t.Fatalf("Generate: got error %v, want none", err)
	}
	schema.Dialect = Dialect
	schema.Title = "part/v1"
	schema.Description = "A part."
	got, err := schema.Encode()
	if err != nil {
		t.Fatalf("Encode: got error %v, want none", err)
	}
	want := `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "part/v1",
  "description": "A part.",
  "type": "object",
  "properties": {
    "name": {
      "type": "string"
    },
    "note": {
      "type": [
        "string",
        "null"
      ]
    }
  },
  "required": [
    "name",
    "note"
  ],
  "additionalProperties": true
}
`
	if string(got) != want {
		t.Errorf("Encode:\n got %s\nwant %s", got, want)
	}
}

// A schema that Generate writes holds only what a Validator reads.
func TestSchema_Encode_IsReadByTheValidator(t *testing.T) {
	schema, err := Generate(reflect.TypeFor[sample](), namedTypes())
	if err != nil {
		t.Fatalf("Generate: got error %v, want none", err)
	}
	schema.Dialect = Dialect
	schema.Title = "sample/v1"
	schema.Description = "A sample."
	encoded, err := schema.Encode()
	if err != nil {
		t.Fatalf("Encode: got error %v, want none", err)
	}
	validator, err := NewValidator(encoded)
	if err != nil {
		t.Fatalf("NewValidator: got error %v, want none", err)
	}
	note := "a note"
	until := stamp("2026-12-29T10:15:02Z")
	tests := []struct {
		name     string
		document sample
		// wantProblems is the number of problems of the document.
		wantProblems int
	}{
		{
			name: "every_member_set",
			document: sample{
				common: common{Kind: "sample", Started: "2026-12-29T10:15:02Z"},
				Count:  2, DurationMS: 1500, Ratio: 0.5, Enabled: true, Note: &note,
				Tags: []string{"a"}, Parts: []part{{Name: "one", Note: &note}, {Name: "two"}},
				Until: &until, State: "on", Code: "area.condition", Later: &struct{}{},
				Skipped: "not written", hidden: "not written",
			},
		},
		{
			name:     "values_that_do_not_exist",
			document: sample{common: common{Started: "2026-12-29T10:15:02Z"}, Tags: []string{}, Parts: []part{}, State: "off"},
		},
		{
			// The lists are null, the state is no value of the
			// enumeration and the timestamp is no timestamp.
			name:         "zero_value",
			document:     sample{},
			wantProblems: 4,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			document, err := json.Marshal(tt.document)
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if problems := validator.ValidateClosed(document); len(problems) != tt.wantProblems {
				t.Errorf("problems of %s: got %d (%v), want %d", document, len(problems), problems, tt.wantProblems)
			}
		})
	}
}

func TestFileName(t *testing.T) {
	tests := []struct {
		name       string
		identifier string
		want       string
		wantErr    bool
	}{
		{name: "kind_of_one_word", identifier: "version/v1", want: "version-v1.schema.json"},
		{name: "kind_error", identifier: "error/v1", want: "error-v1.schema.json"},
		{name: "kind_with_a_hyphen", identifier: "operation-log/v12", want: "operation-log-v12.schema.json"},
		{name: "empty", identifier: "", wantErr: true},
		{name: "no_version", identifier: "version", wantErr: true},
		{name: "version_without_the_letter", identifier: "version/1", wantErr: true},
		{name: "version_zero", identifier: "version/v0", wantErr: true},
		{name: "version_with_a_leading_zero", identifier: "version/v01", wantErr: true},
		{name: "kind_in_upper_case", identifier: "Version/v1", wantErr: true},
		{name: "three_parts", identifier: "version/v1/extra", wantErr: true},
		{name: "path_to_another_folder", identifier: "../version/v1", wantErr: true},
		{name: "kind_with_an_underscore", identifier: "operation_log/v1", wantErr: true},
		{name: "kind_that_starts_with_a_hyphen", identifier: "-log/v1", wantErr: true},
		{name: "line_feed_at_the_end", identifier: "version/v1\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FileName(tt.identifier)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("FileName(%q): got %q and the error %v, want %q and an error: %t", tt.identifier, got, err, tt.want, tt.wantErr)
			}
		})
	}
}
