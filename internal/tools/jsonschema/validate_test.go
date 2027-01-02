package jsonschema

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDecode(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		want    any
		wantErr string
	}{
		{name: "object", text: `{"a": 1, "b": [true, null, "x"]}`, want: map[string]any{"a": json.Number("1"), "b": []any{true, nil, "x"}}},
		{name: "empty_object", text: `{}`, want: map[string]any{}},
		{name: "empty_list", text: `[]`, want: []any{}},
		{name: "string", text: `"x"`, want: "x"},
		{name: "number_as_written", text: `1.50`, want: json.Number("1.50")},
		{name: "null", text: `null`, want: nil},
		{name: "line_feed_at_the_end", text: "{}\n", want: map[string]any{}},
		{name: "same_name_in_two_objects", text: `[{"a": 1}, {"a": 2}]`, want: []any{map[string]any{"a": json.Number("1")}, map[string]any{"a": json.Number("2")}}},
		{name: "empty", text: ``, wantErr: "not one valid JSON value"},
		{name: "not_json", text: `{"a": }`, wantErr: "not one valid JSON value"},
		{name: "two_values", text: "{}\n{}\n", wantErr: "not one valid JSON value"},
		{name: "text_after_the_value", text: `{} x`, wantErr: "not one valid JSON value"},
		{name: "name_twice", text: `{"a": 1, "a": 2}`, wantErr: `$: the member name "a" occurs twice`},
		{name: "name_twice_in_an_inner_object", text: `{"a": [{"b": 1, "c": 2, "b": 1}]}`, wantErr: `$.a[0]: the member name "b" occurs twice`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode([]byte(tt.text))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Decode(%q): got %v and the error %v, want an error that contains %q", tt.text, got, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Decode(%q): got error %v, want none", tt.text, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Decode(%q): got %#v, want %#v", tt.text, got, tt.want)
			}
		})
	}
}

func TestNewValidator_Refuses(t *testing.T) {
	tests := []struct {
		name   string
		schema string
		want   string
	}{
		{name: "not_json", schema: `{`, want: "not one valid JSON value"},
		{name: "no_object", schema: `true`, want: "want a schema as an object"},
		{name: "keyword_twice", schema: `{"type": "string", "type": "integer"}`, want: "occurs twice"},
		{name: "unknown_keyword", schema: `{"oneOf": []}`, want: "$.oneOf: the keyword is not supported"},
		{name: "unknown_keyword_of_a_member", schema: `{"properties": {"a": {"multipleOf": 1}}}`, want: "$.properties.a.multipleOf: the keyword is not supported"},
		{name: "unknown_keyword_of_an_element", schema: `{"items": {"$ref": "#/a"}}`, want: "$.items.$ref: the keyword is not supported"},
		{name: "unknown_type", schema: `{"type": "text"}`, want: `"text" is no JSON type`},
		{name: "unknown_type_in_a_list", schema: `{"type": ["string", "nil"]}`, want: `"nil" is no JSON type`},
		{name: "type_that_is_no_name", schema: `{"type": 1}`, want: "want the name of a type"},
		{name: "empty_list_of_types", schema: `{"type": []}`, want: "want the name of a type"},
		{name: "unknown_format", schema: `{"format": "email"}`, want: `the format "email" is not supported`},
		{name: "empty_enumeration", schema: `{"enum": []}`, want: "want a list of one or more values"},
		{name: "enumeration_of_objects", schema: `{"enum": [{}]}`, want: "want a string, a number"},
		{name: "properties_that_are_no_object", schema: `{"properties": []}`, want: "want an object of schemas"},
		{name: "member_that_is_no_schema", schema: `{"properties": {"a": "string"}}`, want: "$.properties.a: got a string, want a schema"},
		{name: "required_that_is_no_list", schema: `{"required": "a"}`, want: "want a list of strings"},
		{name: "required_name_that_is_no_string", schema: `{"required": [1]}`, want: "want a string"},
		{name: "additional_properties_that_are_no_schema", schema: `{"additionalProperties": "no"}`, want: "want a schema as an object"},
		{name: "pattern_that_is_no_expression", schema: `{"pattern": "("}`, want: "$.pattern: error parsing regexp"},
		{name: "pattern_that_is_no_string", schema: `{"pattern": 1}`, want: "want a string"},
		{name: "pattern_of_names_that_is_no_expression", schema: `{"patternProperties": {"(": {}}}`, want: "error parsing regexp"},
		{name: "limit_that_is_no_number", schema: `{"minimum": "1"}`, want: "$.minimum: got a string, want a number"},
		{name: "alternatives_that_are_no_list", schema: `{"anyOf": {}}`, want: "want a list of one or more schemas"},
		{name: "no_alternative", schema: `{"anyOf": []}`, want: "want a list of one or more schemas"},
		{name: "alternative_that_is_no_schema", schema: `{"anyOf": [{}, 1]}`, want: "$.anyOf[1]: got an integer, want a schema"},
		{name: "identifier_of_a_member", schema: `{"items": {"$id": "https://example.com/a"}}`, want: "$.items.$id: want it once"},
		{name: "title_that_is_no_string", schema: `{"title": 1}`, want: "want a string"},
		{name: "another_dialect", schema: `{"$schema": "http://json-schema.org/draft-07/schema#"}`, want: "$.$schema: want"},
		{name: "dialect_of_a_member", schema: `{"properties": {"a": {"$schema": "https://json-schema.org/draft/2020-12/schema"}}}`, want: "$.properties.a.$schema: want"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator, err := NewValidator([]byte(tt.schema))
			if err == nil {
				t.Fatalf("NewValidator(%s): got the validator %+v, want an error", tt.schema, validator)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("NewValidator(%s): got error %q, want it to contain %q", tt.schema, err, tt.want)
			}
		})
	}
}

func TestValidator(t *testing.T) {
	const schema = `{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"title": "sample/v1",
		"description": "A sample.",
		"type": "object",
		"properties": {
			"schema": {"type": "string", "enum": ["sample/v1"]},
			"name": {"type": "string"},
			"note": {"type": ["string", "null"]},
			"count": {"type": "integer"},
			"ratio": {"type": "number"},
			"enabled": {"type": "boolean"},
			"at": {"type": "string", "format": "date-time"},
			"tags": {"type": "array", "items": {"type": "string"}},
			"scope": {
				"type": "object",
				"properties": {"server": {"type": ["string", "null"]}},
				"required": ["server"],
				"additionalProperties": true
			},
			"sealed": {"type": ["object", "null"], "properties": {}, "additionalProperties": false},
			"anything": {}
		},
		"required": ["schema", "name", "note", "count", "ratio", "enabled", "at", "tags", "scope", "sealed"],
		"additionalProperties": true
	}`
	// valid returns a valid document in which the text of one member is
	// replaced. An empty name replaces nothing.
	valid := func(member, text string) string {
		members := []struct{ name, text string }{
			{"schema", `"sample/v1"`},
			{"name", `"web"`},
			{"note", `null`},
			{"count", `3`},
			{"ratio", `0.5`},
			{"enabled", `true`},
			{"at", `"2026-12-29T10:15:02Z"`},
			{"tags", `["a", "b"]`},
			{"scope", `{"server": null}`},
			{"sealed", `{}`},
		}
		var parts []string
		for _, m := range members {
			if m.name == member {
				m.text = text
			}
			if m.text != "" {
				parts = append(parts, `"`+m.name+`": `+m.text)
			}
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	tests := []struct {
		name     string
		document string
		closed   bool
		// want holds a part of each problem, in order. A valid document
		// has none.
		want []string
	}{
		{name: "valid", document: valid("", "")},
		{name: "valid_when_closed", document: valid("", ""), closed: true},
		{name: "string_that_can_be_null", document: valid("note", `"a note"`)},
		{name: "integer_written_with_a_fraction_of_zero", document: valid("count", `3.0`)},
		{name: "integer_written_with_an_exponent", document: valid("count", `3e2`)},
		{name: "integer_as_a_number", document: valid("ratio", `2`)},
		{name: "timestamp_with_an_offset", document: valid("at", `"2026-12-29T11:15:02+01:00"`)},
		{name: "empty_list", document: valid("tags", `[]`)},
		{name: "object_that_can_be_null", document: valid("sealed", `null`)},
		{name: "member_without_a_rule", document: valid("scope", `{"server": "web-1"}, "anything": [1, {"a": null}]`)},
		{name: "member_that_the_schema_does_not_declare", document: valid("scope", `{"server": null, "zone": "a"}, "later": 1`)},
		{name: "members_of_a_value_without_a_rule_when_closed", document: valid("scope", `{"server": null}, "anything": {"a": {"b": [1, {"c": null}]}}`), closed: true},

		{name: "not_json", document: `{"schema": `, want: []string{"not one valid JSON value"}},
		{name: "two_documents", document: valid("", "") + "\n" + valid("", ""), want: []string{"not one valid JSON value"}},
		{name: "name_twice", document: valid("name", `"web", "name": "web"`), want: []string{`the member name "name" occurs twice`}},
		{name: "no_object", document: `[]`, want: []string{"$: got a list, want object"}},
		{name: "missing_member", document: valid("name", ""), want: []string{`$: got no member "name", want it`}},
		{name: "two_missing_members", document: `{"schema": "sample/v1", "name": "web", "note": null, "count": 3, "ratio": 0.5, "enabled": true, "at": "2026-12-29T10:15:02Z", "tags": []}`, want: []string{`got no member "scope"`, `got no member "sealed"`}},
		{name: "another_schema", document: valid("schema", `"sample/v2"`), want: []string{"$.schema: got sample/v2, want one of [sample/v1]"}},
		{name: "null_for_a_string", document: valid("name", `null`), want: []string{"$.name: got null, want string"}},
		{name: "number_for_a_string_that_can_be_null", document: valid("note", `1`), want: []string{"$.note: got an integer, want string or null"}},
		{name: "fraction_for_an_integer", document: valid("count", `3.5`), want: []string{"$.count: got a number, want integer"}},
		{name: "string_for_an_integer", document: valid("count", `"3"`), want: []string{"$.count: got a string, want integer"}},
		{name: "string_for_a_boolean", document: valid("enabled", `"true"`), want: []string{"$.enabled: got a string, want boolean"}},
		{name: "date_without_a_time", document: valid("at", `"2026-12-29"`), want: []string{`$.at: got "2026-12-29", want a timestamp`}},
		{name: "timestamp_without_an_offset", document: valid("at", `"2026-12-29T10:15:02"`), want: []string{"$.at: got"}},
		{name: "null_for_a_list", document: valid("tags", `null`), want: []string{"$.tags: got null, want array"}},
		{name: "wrong_element", document: valid("tags", `["a", 2, null]`), want: []string{"$.tags[1]: got an integer, want string", "$.tags[2]: got null, want string"}},
		{name: "missing_member_of_an_inner_object", document: valid("scope", `{}`), want: []string{`$.scope: got no member "server", want it`}},
		{name: "wrong_member_of_an_inner_object", document: valid("scope", `{"server": 1}`), want: []string{"$.scope.server: got an integer, want string or null"}},
		{name: "member_of_an_object_that_allows_none", document: valid("sealed", `{"a": 1}`), want: []string{`$.sealed: got the member "a", which the schema does not declare`}},
		{
			name: "undeclared_members_when_closed", document: valid("scope", `{"server": null, "zone": "a"}, "later": 1`), closed: true,
			want: []string{`$: got the member "later", which the schema does not declare`, `$.scope: got the member "zone", which the schema does not declare`},
		},
	}
	validator, err := NewValidator([]byte(schema))
	if err != nil {
		t.Fatalf("NewValidator: got error %v, want none", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := validator.Validate([]byte(tt.document))
			if tt.closed {
				got = validator.ValidateClosed([]byte(tt.document))
			}
			if len(got) != len(tt.want) {
				t.Fatalf("problems of %s: got %d (%q), want %d (%q)", tt.document, len(got), got, len(tt.want), tt.want)
			}
			for i, want := range tt.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("problem %d of %s: got %q, want it to contain %q", i+1, tt.document, got[i], want)
				}
			}
		})
	}
}

func TestValidator_SchemaWithoutRules(t *testing.T) {
	validator, err := NewValidator([]byte(`{}`))
	if err != nil {
		t.Fatalf("NewValidator: got error %v, want none", err)
	}
	tests := []struct {
		name     string
		document string
	}{
		{name: "null", document: `null`},
		{name: "number", document: `1`},
		{name: "string", document: `"x"`},
		{name: "list", document: `[1, "a"]`},
		{name: "object", document: `{"a": {"b": []}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if problems := validator.Validate([]byte(tt.document)); len(problems) != 0 {
				t.Errorf("problems of %s: got %q, want none", tt.document, problems)
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	for _, seed := range []string{
		``, `{}`, `[]`, `null`, `1`, `-0.5e3`, `"x"`, `{"a": 1, "a": 2}`, `{"a": {"b": [1, {"c": null}]}}`,
		`{"a"`, `[1,]`, `{} {}`, "{}\n", `{"schema": "sample/v1", "count": 3, "tags": ["a"]}`, `[[[[[[]]]]]]`, "\x00", `"\ud800"`,
	} {
		f.Add(seed)
	}
	validator, err := NewValidator([]byte(`{"type": "object", "properties": {"schema": {"type": "string", "enum": ["sample/v1"]}, "count": {"type": "integer"}, "tags": {"type": "array", "items": {"type": "string"}}}, "required": ["schema"]}`))
	if err != nil {
		f.Fatalf("NewValidator: got error %v, want none", err)
	}
	f.Fuzz(func(t *testing.T, text string) {
		value, err := Decode([]byte(text))
		// Every text is checked without a failure of the program.
		problems := validator.ValidateClosed([]byte(text))
		if err != nil {
			if len(problems) != 1 || problems[0] != err.Error() {
				t.Errorf("problems of %q: got %q, want the one error of Decode, %q", text, problems, err)
			}
			return
		}
		if !json.Valid([]byte(text)) {
			t.Fatalf("Decode(%q): got the value %v, want an error for a text that is not valid JSON", text, value)
		}
		// A value that was read is written and read again as the same value.
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("json.Marshal of the value of %q: got error %v, want none", text, err)
		}
		again, err := Decode(encoded)
		if err != nil {
			t.Fatalf("Decode of the value of %q, written again as %q: got error %v, want none", text, encoded, err)
		}
		if !reflect.DeepEqual(again, value) {
			t.Errorf("value of %q, written and read again: got %#v, want %#v", text, again, value)
		}
	})
}

func TestValidator_KeywordsOfTheConfigurationSchema(t *testing.T) {
	tests := []struct {
		name     string
		schema   string
		document string
		// want is a part of the one problem, or empty for a valid document.
		want string
	}{
		{name: "one_alternative_matches", schema: `{"anyOf": [{"type": "integer"}, {"type": "null"}]}`, document: `null`},
		{name: "no_alternative_matches", schema: `{"anyOf": [{"type": "integer"}, {"type": "null"}]}`, document: `"a"`, want: "$: got a string, which matches none of the 2 schemas"},
		{name: "text_that_matches", schema: `{"pattern": "^a+$"}`, document: `"aa"`},
		{name: "text_that_does_not_match", schema: `{"pattern": "^a+$"}`, document: `"ab"`, want: `$: got "ab", want a text that matches ^a+$`},
		{name: "pattern_of_a_number", schema: `{"pattern": "^a+$"}`, document: `1`},
		{name: "ends_of_a_range", schema: `{"items": {"minimum": 1, "maximum": 2}}`, document: `[1, 2, 1.5]`},
		{name: "below_the_range", schema: `{"minimum": 1}`, document: `0`, want: "$: got the number 0, want 1 or more"},
		{name: "above_the_range", schema: `{"maximum": 2}`, document: `2.5`, want: "$: got the number 5/2, want 2 or less"},
		{name: "too_few_elements", schema: `{"minItems": 1}`, document: `[]`, want: "$: got the number of elements 0, want 1 or more"},
		{name: "too_many_elements", schema: `{"maxItems": 1}`, document: `[1, 2]`, want: "$: got the number of elements 2, want 1 or less"},
		{name: "too_few_members", schema: `{"minProperties": 1}`, document: `{}`, want: "$: got the number of members 0, want 1 or more"},
		{name: "too_many_members", schema: `{"maxProperties": 1}`, document: `{"a": 1, "b": 2}`, want: "$: got the number of members 2, want 1 or less"},
		{name: "name_that_is_allowed", schema: `{"propertyNames": {"enum": ["a"]}}`, document: `{"a": 1}`},
		{name: "name_that_is_not_allowed", schema: `{"propertyNames": {"enum": ["a"]}}`, document: `{"b": 1}`, want: "$.b (the name): got b, want one of [a]"},
		{name: "schema_of_further_members", schema: `{"properties": {"a": {}}, "additionalProperties": {"type": "string"}}`, document: `{"a": 1, "b": "x"}`},
		{name: "further_member_against_its_schema", schema: `{"properties": {"a": {}}, "additionalProperties": {"type": "string"}}`, document: `{"a": 1, "b": 1}`, want: "$.b: got an integer, want string"},
		{name: "member_whose_name_matches", schema: `{"patternProperties": {"^x-": {"type": "string"}}, "additionalProperties": false}`, document: `{"x-a": "b"}`},
		{name: "member_against_the_schema_of_its_pattern", schema: `{"patternProperties": {"^x-": {"type": "string"}}}`, document: `{"x-a": 1}`, want: "$.x-a: got an integer, want string"},
		{name: "member_whose_name_does_not_match", schema: `{"patternProperties": {"^x-": {}}, "additionalProperties": false}`, document: `{"y": 1}`, want: `got the member "y", which the schema does not declare`},
		{name: "default_is_no_rule", schema: `{"default": 1}`, document: `"a"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator, err := NewValidator([]byte(tt.schema))
			if err != nil {
				t.Fatalf("NewValidator(%s): got error %v, want none", tt.schema, err)
			}
			problems := validator.Validate([]byte(tt.document))
			if tt.want == "" && len(problems) > 0 || tt.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], tt.want)) {
				t.Errorf("Validate(%s) against %s: got %q, want the problem %q", tt.document, tt.schema, problems, tt.want)
			}
		})
	}
}
