package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// marker is the content of the secret values of the tests. It is made up
// here and is the credential of nothing.
const marker = "artificial-Zq7#kW9!xP2@"

// The YAML library finds the method by this interface.
var _ yaml.Marshaler = Value{}

// shown returns the way in which a text shows a part of a value, and the
// empty string when the text shows none. It looks for every four bytes in
// a row of the value, as they are and as the package fmt prints bytes as
// numbers and characters, and for the encodings of the whole value.
func shown(text string, value []byte) string {
	const window = 4
	for i := 0; i+window <= len(value); i++ {
		part := value[i : i+window]
		renderings := map[string]string{"the bytes": string(part)}
		for _, format := range []string{"%x", "%X", "% x", "% X", "%d", "%b", "%o", "%c", "%U", "%#v"} {
			rendering := fmt.Sprintf(format, part)
			rendering = strings.TrimPrefix(rendering, "[]byte{")
			rendering = strings.Trim(rendering, "[]}")
			renderings["the bytes printed with "+format] = rendering
		}
		for name, rendering := range renderings {
			if strings.Contains(text, rendering) {
				return fmt.Sprintf("%s of %q: %q", name, part, rendering)
			}
		}
	}
	whole := map[string]string{
		"base64":          base64.RawStdEncoding.EncodeToString(value),
		"URL-safe base64": base64.RawURLEncoding.EncodeToString(value),
		"percent-encoded": string(percentEncode(value)),
	}
	for name, rendering := range whole {
		if strings.Contains(text, rendering) {
			return fmt.Sprintf("the value as %s: %q", name, rendering)
		}
	}
	return ""
}

func TestShown(t *testing.T) {
	value := []byte(marker)
	tests := []struct {
		name string
		text string
		want bool
	}{
		{name: "nothing", text: "the output of a program, with " + Redacted, want: false},
		{name: "whole_value", text: "token=" + marker, want: true},
		{name: "part_of_the_value", text: "token=" + marker[5:11] + "...", want: true},
		{name: "lower_case_hexadecimal", text: fmt.Sprintf("%x", value), want: true},
		{name: "upper_case_hexadecimal", text: fmt.Sprintf("%X", value[3:9]), want: true},
		{name: "spaced_hexadecimal", text: fmt.Sprintf("% x", value), want: true},
		{name: "decimal_bytes", text: fmt.Sprintf("%d", value), want: true},
		{name: "binary_bytes", text: fmt.Sprintf("%b", value), want: true},
		{name: "octal_bytes", text: fmt.Sprintf("%o", value), want: true},
		{name: "characters", text: fmt.Sprintf("%c", value), want: true},
		{name: "code_points", text: fmt.Sprintf("%U", value), want: true},
		{name: "go_syntax", text: fmt.Sprintf("%#v", value), want: true},
		{name: "base64", text: base64.StdEncoding.EncodeToString(value), want: true},
		{name: "url_safe_base64", text: base64.URLEncoding.EncodeToString(value), want: true},
		{name: "percent_encoded", text: string(percentEncode(value)), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shown(tt.text, value); (got != "") != tt.want {
				t.Errorf("shown(%q): got %q, want a finding: %t", tt.text, got, tt.want)
			}
		})
	}
}

// exported holds secret values in fields that other packages can read.
type exported struct {
	Name    string
	Token   Value
	Pointer *Value
	List    []Value
	Table   map[string]Value
	Any     any
}

// hidden holds secret values in fields that are not exported. The package
// fmt prints such a field by reflection and calls no method of it.
type hidden struct {
	name    string
	token   Value
	pointer *Value
	list    []Value
	table   map[string]Value
	any     any
	inner   exported
}

// embedded takes over the methods of the value it embeds.
type embedded struct {
	Value
	Name string
}

// carrierError is an error that holds a secret value.
type carrierError struct {
	Token Value
	token Value
}

func (e *carrierError) Error() string {
	return fmt.Sprintf("refused with the token %v and the token %s", e.Token, e.token)
}

// operand is one thing that holds the secret value of the tests.
type operand struct {
	name  string
	value any
}

// operands returns the secret value of the tests alone and nested in
// structs, slices, arrays, maps, pointers and interfaces.
func operands() []operand {
	v := New([]byte(marker))
	pointer := &v
	open := exported{
		Name: "open", Token: v, Pointer: &v, List: []Value{v, v},
		Table: map[string]Value{"token": v}, Any: v,
	}
	closed := hidden{
		name: "closed", token: v, pointer: &v, list: []Value{v, v},
		table: map[string]Value{"token": v}, any: &v, inner: open,
	}
	return []operand{
		{name: "value", value: v},
		{name: "pointer", value: &v},
		{name: "pointer_to_pointer", value: &pointer},
		{name: "struct_with_exported_fields", value: open},
		{name: "pointer_to_struct_with_exported_fields", value: &open},
		{name: "struct_with_hidden_fields", value: closed},
		{name: "pointer_to_struct_with_hidden_fields", value: &closed},
		{name: "struct_that_embeds", value: embedded{Value: v, Name: "embedded"}},
		{name: "pointer_to_struct_that_embeds", value: &embedded{Value: v, Name: "embedded"}},
		{name: "anonymous_struct", value: struct{ Token Value }{v}},
		{name: "slice", value: []Value{v, v}},
		{name: "slice_of_pointers", value: []*Value{&v, &v}},
		{name: "slice_of_slices", value: [][]Value{{v}, {v, v}}},
		{name: "slice_of_any", value: []any{v, &v, "text"}},
		{name: "array", value: [2]Value{v, v}},
		{name: "map", value: map[string]Value{"token": v}},
		{name: "map_of_pointers", value: map[string]*Value{"token": &v}},
		{name: "map_of_any", value: map[string]any{"token": v, "list": []Value{v}}},
		{name: "map_of_structs", value: map[string]exported{"open": open}},
		{name: "slice_of_structs_with_hidden_fields", value: []hidden{closed}},
		{name: "error_that_holds_a_value", value: &carrierError{Token: v, token: v}},
	}
}

// formats returns every verb of the package fmt, and verbs with flags, a
// width and a precision.
func formats() []string {
	return []string{
		"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%c", "%b", "%o", "%O", "%U",
		"%e", "%E", "%f", "%F", "%g", "%G", "%t", "%T", "%p", "%w", "%z", "%!",
		"%10v", "%-10v", "%.3v", "%10.3s", "%-12s", "%.5q", "%+q", "%#q", "% x", "% X", "%#x", "%010d", "%+d", "%#o",
	}
}

// Spec: SCT-027
func TestValue_Format(t *testing.T) {
	v := New([]byte(marker))
	// The verbs that the package fmt answers itself, or refuses, without
	// a call of Format.
	own := map[string]bool{"%T": true, "%p": true, "%w": true, "%!": true}
	for _, format := range formats() {
		t.Run(format, func(t *testing.T) {
			for _, tt := range []operand{{"value", v}, {"pointer", &v}, {"zero_value", Value{}}} {
				got := fmt.Sprintf(format, tt.value)
				if found := shown(got, []byte(marker)); found != "" {
					t.Errorf("Sprintf(%q, %s): got %q, which shows %s; want no part of the value", format, tt.name, got, found)
				}
				if !own[format] && got != Redacted {
					t.Errorf("Sprintf(%q, %s): got %q, want %q", format, tt.name, got, Redacted)
				}
			}
		})
	}
}

// Spec: SCT-027
func TestValue_Format_Nested(t *testing.T) {
	for _, tt := range operands() {
		t.Run(tt.name, func(t *testing.T) {
			for _, format := range formats() {
				got := fmt.Sprintf(format, tt.value)
				if found := shown(got, []byte(marker)); found != "" {
					t.Errorf("Sprintf(%q): got %q, which shows %s; want no part of the value", format, got, found)
				}
			}
		})
	}
}

// Spec: SCT-027
func TestValue_PrintFunctions(t *testing.T) {
	v := New([]byte(marker))
	open := exported{Name: "open", Token: v, Pointer: &v}
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "Sprint", got: fmt.Sprint(v), want: Redacted},
		{name: "Sprint_of_several", got: fmt.Sprint("token", v, &v, 7), want: "token" + Redacted + " " + Redacted + " 7"},
		{name: "Sprintln", got: fmt.Sprintln("token", v), want: "token " + Redacted + "\n"},
		{name: "Sprintf", got: fmt.Sprintf("token=%s user=%s", v, "admin"), want: "token=" + Redacted + " user=admin"},
		{name: "Appendf", got: string(fmt.Appendf(nil, "%v", v)), want: Redacted},
		{name: "Fprint", got: func() string {
			var out bytes.Buffer
			if _, err := fmt.Fprint(&out, v, "\n", &v); err != nil {
				t.Fatalf("Fprint: got error %v, want none", err)
			}
			return out.String()
		}(), want: Redacted + "\n" + Redacted},
		{name: "String", got: v.String(), want: Redacted},
		{name: "GoString", got: v.GoString(), want: Redacted},
		{name: "String_of_the_zero_value", got: Value{}.String(), want: Redacted},
		{name: "struct", got: fmt.Sprintf("%v", open), want: "{open " + Redacted + " " + Redacted + " [] map[] <nil>}"},
		{name: "struct_with_field_names", got: fmt.Sprintf("%+v", exported{Token: v}), want: "{Name: Token:" + Redacted + " Pointer:<nil> List:[] Table:map[] Any:<nil>}"},
		{name: "slice", got: fmt.Sprint([]Value{v, v}), want: "[" + Redacted + " " + Redacted + "]"},
		{name: "map", got: fmt.Sprint(map[string]Value{"token": v}), want: "map[token:" + Redacted + "]"},
		{name: "struct_that_embeds", got: fmt.Sprint(embedded{Value: v, Name: "embedded"}), want: Redacted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
}

// Spec: SCT-027
func TestValue_Errors(t *testing.T) {
	v := New([]byte(marker))
	cause := errors.New("the source is missing")
	carrier := &carrierError{Token: v, token: v}
	tests := []struct {
		name string
		err  error
		// want is the message, and empty where the message holds an
		// address.
		want string
	}{
		{name: "formatted_into_the_message", err: fmt.Errorf("resolve the secret %s: got %v", "api_key", v), want: "resolve the secret api_key: got " + Redacted},
		{name: "beside_a_wrapped_error", err: fmt.Errorf("resolve %s: %w", v, cause), want: "resolve " + Redacted + ": the source is missing"},
		{name: "pointer_beside_a_wrapped_error", err: fmt.Errorf("resolve %v: %w", &v, cause), want: "resolve " + Redacted + ": the source is missing"},
		{name: "struct_formatted_into_the_message", err: fmt.Errorf("refused: %+v", struct{ Token Value }{v}), want: "refused: {Token:" + Redacted + "}"},
		{name: "struct_with_hidden_fields_formatted_into_the_message", err: fmt.Errorf("refused: %+v", hidden{token: v, pointer: &v})},
		{name: "error_that_holds_a_value", err: carrier, want: "refused with the token " + Redacted + " and the token " + Redacted},
		{name: "wrapped_error_that_holds_a_value", err: fmt.Errorf("deliver: %w", carrier), want: "deliver: refused with the token " + Redacted + " and the token " + Redacted},
		{name: "joined_errors", err: errors.Join(cause, carrier, fmt.Errorf("got %q", v)), want: "the source is missing\nrefused with the token " + Redacted + " and the token " + Redacted + "\ngot " + Redacted},
	}
	// The verb %w takes an error only: with a value it is refused, and
	// the package fmt prints the operand by reflection.
	for _, format := range []string{"%w", "resolve: %w", "%w and %w"} {
		tests = append(tests, struct {
			name string
			err  error
			want string
		}{name: "value_as_the_wrapped_error_" + format, err: fmt.Errorf(format, v, &v)})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.want != "" && tt.err.Error() != tt.want {
				t.Errorf("Error(): got %q, want %q", tt.err.Error(), tt.want)
			}
			for _, format := range formats() {
				got := fmt.Sprintf(format, tt.err)
				if found := shown(got, []byte(marker)); found != "" {
					t.Errorf("Sprintf(%q) of the error: got %q, which shows %s; want no part of the value", format, got, found)
				}
			}
		})
	}
}

// Spec: SCT-027
func TestValue_JSON(t *testing.T) {
	v := New([]byte(marker))
	quoted := `"` + Redacted + `"`
	type tagged struct {
		Name     string `json:"name"`
		Token    Value  `json:"token"`
		Pointer  *Value `json:"pointer"`
		Absent   *Value `json:"absent"`
		Optional Value  `json:"optional,omitzero"`
		Empty    Value  `json:"empty,omitempty"`
	}
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "value", value: v, want: quoted},
		{name: "pointer", value: &v, want: quoted},
		{name: "zero_value", value: Value{}, want: quoted},
		{name: "nil_pointer", value: (*Value)(nil), want: "null"},
		{
			name:  "struct_with_tags",
			value: tagged{Name: "api_key", Token: v, Pointer: &v},
			want:  `{"name":"api_key","token":` + quoted + `,"pointer":` + quoted + `,"absent":null,"empty":` + quoted + `}`,
		},
		{
			name:  "struct_with_exported_fields",
			value: exported{Name: "open", Token: v, Pointer: &v, List: []Value{v}, Table: map[string]Value{"token": v}, Any: v},
			want:  `{"Name":"open","Token":` + quoted + `,"Pointer":` + quoted + `,"List":[` + quoted + `],"Table":{"token":` + quoted + `},"Any":` + quoted + `}`,
		},
		{name: "struct_with_hidden_fields", value: hidden{name: "closed", token: v, pointer: &v, list: []Value{v}}, want: `{}`},
		{name: "struct_that_embeds", value: embedded{Value: v, Name: "embedded"}, want: quoted},
		{name: "slice", value: []Value{v, {}}, want: `[` + quoted + `,` + quoted + `]`},
		{name: "slice_of_pointers", value: []*Value{&v, nil}, want: `[` + quoted + `,null]`},
		{name: "array", value: [1]Value{v}, want: `[` + quoted + `]`},
		{name: "map", value: map[string]Value{"token": v}, want: `{"token":` + quoted + `}`},
		{name: "map_of_any", value: map[string]any{"list": []any{v, &v}, "token": v}, want: `{"list":[` + quoted + `,` + quoted + `],"token":` + quoted + `}`},
		{name: "error_that_holds_a_value", value: &carrierError{Token: v, token: v}, want: `{"Token":` + quoted + `}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatalf("Marshal: got error %v, want none", err)
			}
			if string(encoded) != tt.want {
				t.Errorf("Marshal: got %s, want %s", encoded, tt.want)
			}
			indented, err := json.MarshalIndent(tt.value, "", "  ")
			if err != nil {
				t.Fatalf("MarshalIndent: got error %v, want none", err)
			}
			var stream bytes.Buffer
			encoder := json.NewEncoder(&stream)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(tt.value); err != nil {
				t.Fatalf("Encode: got error %v, want none", err)
			}
			for _, got := range []string{string(encoded), string(indented), stream.String()} {
				if found := shown(got, []byte(marker)); found != "" {
					t.Errorf("got %q, which shows %s; want no part of the value", got, found)
				}
			}
		})
	}
	for _, tt := range operands() {
		t.Run("nested_"+tt.name, func(t *testing.T) {
			encoded, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatalf("Marshal: got error %v, want none", err)
			}
			if found := shown(string(encoded), []byte(marker)); found != "" {
				t.Errorf("Marshal: got %s, which shows %s; want no part of the value", encoded, found)
			}
		})
	}
}

// Spec: SCT-027
func TestValue_Text(t *testing.T) {
	v := New([]byte(marker))
	for _, tt := range []operand{{"value", v}, {"zero_value", Value{}}} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.value.(Value).MarshalText()
			if err != nil {
				t.Fatalf("MarshalText: got error %v, want none", err)
			}
			if string(got) != Redacted {
				t.Errorf("MarshalText: got %q, want %q", got, Redacted)
			}
		})
	}
	// An encoder that takes the text form of a value.
	t.Run("xml", func(t *testing.T) {
		type document struct {
			Token     Value  `xml:"token"`
			Pointer   *Value `xml:"pointer"`
			Attribute Value  `xml:"attribute,attr"`
		}
		got, err := xml.Marshal(document{Token: v, Pointer: &v, Attribute: v})
		if err != nil {
			t.Fatalf("Marshal: got error %v, want none", err)
		}
		const want = `<document attribute="` + Redacted + `"><token>` + Redacted + `</token><pointer>` + Redacted + `</pointer></document>`
		if string(got) != want {
			t.Errorf("Marshal: got %s, want %s", got, want)
		}
	})
}

// Spec: SCT-027
func TestValue_YAML(t *testing.T) {
	v := New([]byte(marker))
	// The text is quoted, because it would otherwise read as a list.
	const quoted = "'" + Redacted + "'"
	type tagged struct {
		Name    string `yaml:"name"`
		Token   Value  `yaml:"token"`
		Pointer *Value `yaml:"pointer"`
		List    []Value
		Table   map[string]Value
	}
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "value", value: v, want: quoted + "\n"},
		{name: "pointer", value: &v, want: quoted + "\n"},
		{name: "zero_value", value: Value{}, want: quoted + "\n"},
		{
			name:  "struct_with_tags",
			value: tagged{Name: "api_key", Token: v, Pointer: &v, List: []Value{v}, Table: map[string]Value{"token": v}},
			want:  "name: api_key\ntoken: " + quoted + "\npointer: " + quoted + "\nlist:\n    - " + quoted + "\ntable:\n    token: " + quoted + "\n",
		},
		{name: "slice", value: []Value{v, v}, want: "- " + quoted + "\n- " + quoted + "\n"},
		{name: "map", value: map[string]Value{"token": v}, want: "token: " + quoted + "\n"},
		{name: "map_of_any", value: map[string]any{"token": v}, want: "token: " + quoted + "\n"},
		{name: "struct_with_hidden_fields", value: hidden{name: "closed", token: v, pointer: &v}, want: "{}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := yaml.Marshal(tt.value)
			if err != nil {
				t.Fatalf("Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("Marshal: got %q, want %q", got, tt.want)
			}
			if found := shown(string(got), []byte(marker)); found != "" {
				t.Errorf("Marshal: got %q, which shows %s; want no part of the value", got, found)
			}
		})
	}
}

// Spec: SCT-027
func TestValue_Slog(t *testing.T) {
	v := New([]byte(marker))
	open := exported{Name: "open", Token: v, Pointer: &v, List: []Value{v}, Table: map[string]Value{"token": v}, Any: v}
	closed := hidden{name: "closed", token: v, pointer: &v, list: []Value{v}, inner: open}
	tests := []struct {
		name string
		args []any
		// want is a part of the record in the text form, and empty
		// where the record holds an address.
		want string
	}{
		{name: "value", args: []any{"token", v}, want: "token=" + Redacted},
		{name: "pointer", args: []any{"token", &v}, want: "token=" + Redacted},
		{name: "attribute", args: []any{slog.Any("token", v)}, want: "token=" + Redacted},
		{name: "group", args: []any{slog.Group("registry", slog.String("user", "admin"), slog.Any("password", v))}, want: "registry.password=" + Redacted},
		{name: "struct_with_exported_fields", args: []any{"registry", open}, want: "Token:" + Redacted},
		{name: "struct_with_hidden_fields", args: []any{"registry", closed}},
		{name: "slice", args: []any{"tokens", []Value{v, v}}, want: `tokens="[` + Redacted + " " + Redacted + `]"`},
		{name: "map", args: []any{"tokens", map[string]Value{"token": v}}, want: "tokens=map[token:" + Redacted + "]"},
		{name: "error", args: []any{"error", fmt.Errorf("refused: %v", v)}, want: `error="refused: ` + Redacted + `"`},
		{name: "error_that_holds_a_value", args: []any{"error", &carrierError{Token: v, token: v}}, want: "refused with the token " + Redacted},
		{name: "formatted_text", args: []any{"text", fmt.Sprint(v)}, want: "text=" + Redacted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var text, document bytes.Buffer
			options := &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: true}
			slog.New(slog.NewTextHandler(&text, options)).Debug("resolved", tt.args...)
			slog.New(slog.NewJSONHandler(&document, options)).With(tt.args...).Info("resolved", tt.args...)
			if !strings.Contains(text.String(), tt.want) {
				t.Errorf("text record: got %q, want it to contain %q", text.String(), tt.want)
			}
			for _, got := range []string{text.String(), document.String()} {
				if found := shown(got, []byte(marker)); found != "" {
					t.Errorf("record: got %q, which shows %s; want no part of the value", got, found)
				}
			}
		})
	}
	t.Run("LogValue", func(t *testing.T) {
		if got := v.LogValue(); got.Kind() != slog.KindString || got.String() != Redacted {
			t.Errorf("LogValue(): got %v of the kind %v, want the string %q", got, got.Kind(), Redacted)
		}
	})
}

// Spec: SCT-027
func TestValue_HasNoOtherForm(t *testing.T) {
	kind := reflect.TypeFor[Value]()
	if kind.Kind() != reflect.Struct {
		t.Errorf("kind of Value: got %v, want a struct, which has no conversion to a text", kind.Kind())
	}
	for _, target := range []reflect.Type{reflect.TypeFor[string](), reflect.TypeFor[[]byte](), reflect.TypeFor[[]rune]()} {
		if kind.ConvertibleTo(target) {
			t.Errorf("Value converts to %v, want no conversion", target)
		}
	}
	if kind.Comparable() {
		t.Error("Value is comparable with ==, want Equal as the one comparison")
	}
	for i := range kind.NumField() {
		if field := kind.Field(i); field.IsExported() {
			t.Errorf("field %s of Value is exported, want no exported field", field.Name)
		}
	}
	// A decoder has nothing to fill, so that no value comes from a
	// serialised form.
	t.Run("not_decoded", func(t *testing.T) {
		for _, document := range []string{`{"Token":"` + marker + `"}`, `{"Token":{"content":"` + marker + `"}}`, `{"Token":["` + marker + `"]}`} {
			var holder struct{ Token Value }
			err := json.Unmarshal([]byte(document), &holder)
			if !holder.Token.IsZero() {
				t.Errorf("json.Unmarshal(%s): got a value, want the zero Value", document)
			}
			if err != nil {
				if found := shown(err.Error(), []byte(marker)); found != "" {
					t.Errorf("json.Unmarshal(%s): got the error %q, which shows %s", document, err, found)
				}
			}
		}
	})
}

func TestNew(t *testing.T) {
	tests := []struct {
		name    string
		content []byte
		zero    bool
	}{
		{name: "text", content: []byte(marker)},
		{name: "one_byte", content: []byte{'x'}},
		{name: "bytes_that_are_no_text", content: []byte{0x00, 0xff, 0xfe, 0x0a, 0x00}},
		{name: "nil", content: nil, zero: true},
		{name: "empty", content: []byte{}, zero: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := bytes.Clone(tt.content)
			v := New(content)
			if v.IsZero() != tt.zero {
				t.Errorf("IsZero(): got %t, want %t", v.IsZero(), tt.zero)
			}
			// The value keeps its bytes when the caller changes its own.
			for i := range content {
				content[i] ^= 0xff
			}
			first := v.Reveal()
			if !bytes.Equal(first, tt.content) {
				t.Errorf("Reveal(): got %d bytes that differ from the content, want the content", len(first))
			}
			if tt.zero && first != nil {
				t.Errorf("Reveal() of the zero Value: got a slice of %d bytes, want nil", len(first))
			}
			// And when the caller changes what Reveal returned.
			for i := range first {
				first[i] ^= 0xff
			}
			if second := v.Reveal(); !bytes.Equal(second, tt.content) {
				t.Errorf("second Reveal(): got %d bytes that differ from the content, want the content", len(second))
			}
		})
	}
	t.Run("zero_value", func(t *testing.T) {
		var v Value
		if !v.IsZero() {
			t.Error("IsZero() of the zero Value: got false, want true")
		}
		if got := v.Reveal(); got != nil {
			t.Errorf("Reveal() of the zero Value: got a slice of %d bytes, want nil", len(got))
		}
	})
}

func TestValue_Equal(t *testing.T) {
	tests := []struct {
		name string
		a, b Value
		want bool
	}{
		{name: "same_bytes", a: New([]byte(marker)), b: New([]byte(marker)), want: true},
		{name: "same_bytes_that_are_no_text", a: New([]byte{0, 1, 0xff}), b: New([]byte{0, 1, 0xff}), want: true},
		{name: "last_byte_differs", a: New([]byte(marker)), b: New([]byte(marker[:len(marker)-1] + "!")), want: false},
		{name: "first_byte_differs", a: New([]byte(marker)), b: New([]byte("!" + marker[1:])), want: false},
		{name: "beginning_of_the_other", a: New([]byte(marker)), b: New([]byte(marker[:8])), want: false},
		{name: "other_case", a: New([]byte(marker)), b: New([]byte(strings.ToUpper(marker))), want: false},
		{name: "both_zero", a: Value{}, b: Value{}, want: true},
		{name: "zero_and_empty_content", a: Value{}, b: New(nil), want: true},
		{name: "zero_and_a_value", a: Value{}, b: New([]byte(marker)), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.Equal(tt.b); got != tt.want {
				t.Errorf("a.Equal(b): got %t, want %t", got, tt.want)
			}
			if got := tt.b.Equal(tt.a); got != tt.want {
				t.Errorf("b.Equal(a): got %t, want %t", got, tt.want)
			}
		})
	}
	t.Run("copy", func(t *testing.T) {
		v := New([]byte(marker))
		duplicate := v
		if !v.Equal(duplicate) {
			t.Error("Equal of a value and its copy: got false, want true")
		}
	})
	// Equal is the one comparison: reflection does not reach the bytes
	// and finds only two zero values equal.
	t.Run("comparison_by_reflection", func(t *testing.T) {
		v := New([]byte(marker))
		if reflect.DeepEqual(v, New([]byte(marker))) {
			t.Error("DeepEqual of two values with the same bytes: got true, want false")
		}
		if !reflect.DeepEqual(Value{}, New(nil)) {
			t.Error("DeepEqual of two zero values: got false, want true")
		}
	})
}
