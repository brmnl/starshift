package secret

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// distinct returns the forms as sorted texts, each once.
func distinct(forms [][]byte) []string {
	var texts []string
	for _, form := range forms {
		texts = append(texts, string(form))
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// Spec: SCT-028
func TestFormsOf(t *testing.T) {
	tests := []struct {
		name  string
		value string
		// want holds the forms, each once.
		want  []string
		short bool
	}{
		{
			name:  "text_of_unreserved_characters",
			value: "made-up-value",
			want:  []string{"made-up-value", "bWFkZS11cC12YWx1ZQ==", "bWFkZS11cC12YWx1ZQ"},
		},
		{
			name:  "shortest_value_that_is_filtered",
			value: "sample",
			want:  []string{"sample", "c2FtcGxl"},
		},
		{name: "one_byte_too_short", value: "sampl", short: true},
		{name: "case_of_the_specification", value: "1234", short: true},
		{name: "one_byte", value: "x", short: true},
		{name: "no_value", value: ""},
		{
			name:  "alphabets_of_base64_differ",
			value: "a?b>c~d/e f",
			want: []string{
				"a?b>c~d/e f",
				"YT9iPmN+ZC9lIGY=", "YT9iPmN+ZC9lIGY", "YT9iPmN-ZC9lIGY=", "YT9iPmN-ZC9lIGY",
				"a%3Fb%3Ec~d%2Fe%20f",
			},
		},
		{
			name:  "bytes_that_are_no_text",
			value: "\xff\xfe\x00made-up",
			want: []string{
				"\xff\xfe\x00made-up",
				"//4AbWFkZS11cA==", "//4AbWFkZS11cA", "__4AbWFkZS11cA==", "__4AbWFkZS11cA",
				"%FF%FE%00made-up",
			},
		},
		{
			name:  "characters_that_json_escapes",
			value: "päss \"w\\rd\"\t\x01",
			want: []string{
				"päss \"w\\rd\"\t\x01",
				"cMOkc3MgIndccmQiCQE=", "cMOkc3MgIndccmQiCQE",
				"p%C3%A4ss%20%22w%5Crd%22%09%01",
				`p` + "ä" + `ss \"w\\rd\"\t\u0001`,
			},
		},
		{
			name:  "several_lines",
			value: "first-line\nsecond-line\nxy\n\nlast-line-of-it\n",
			want: []string{
				"first-line\nsecond-line\nxy\n\nlast-line-of-it\n",
				"Zmlyc3QtbGluZQpzZWNvbmQtbGluZQp4eQoKbGFzdC1saW5lLW9mLWl0Cg==",
				"Zmlyc3QtbGluZQpzZWNvbmQtbGluZQp4eQoKbGFzdC1saW5lLW9mLWl0Cg",
				"first-line%0Asecond-line%0Axy%0A%0Alast-line-of-it%0A",
				`first-line\nsecond-line\nxy\n\nlast-line-of-it\n`,
				"first-line", "second-line", "last-line-of-it",
			},
			// The line "xy" is too short; the empty lines are no lines.
			short: true,
		},
		{
			name:  "lines_that_end_with_a_carriage_return",
			value: "line-one-a\r\nline-two-b\r\n",
			want: []string{
				"line-one-a\r\nline-two-b\r\n",
				"bGluZS1vbmUtYQ0KbGluZS10d28tYg0K",
				"line-one-a%0D%0Aline-two-b%0D%0A",
				`line-one-a\r\nline-two-b\r\n`,
				"line-one-a", "line-two-b",
			},
		},
		{
			name:  "one_line_and_a_line_feed",
			value: "made-up\n",
			want:  []string{"made-up\n", "bWFkZS11cAo=", "bWFkZS11cAo", "made-up%0A", `made-up\n`, "made-up"},
		},
		{
			name:  "short_lines_only",
			value: "ab\ncd\nef",
			want:  []string{"ab\ncd\nef", "YWIKY2QKZWY=", "YWIKY2QKZWY", "ab%0Acd%0Aef", `ab\ncd\nef`},
			short: true,
		},
		{
			name:  "carriage_return_alone_ends_no_line",
			value: "made\rup-value",
			want:  []string{"made\rup-value", "bWFkZQ11cC12YWx1ZQ==", "bWFkZQ11cC12YWx1ZQ", "made%0Dup-value", `made\rup-value`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forms, short := formsOf([]byte(tt.value))
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if got := distinct(forms); !slices.Equal(got, want) {
				t.Errorf("forms of %q: got %q, want %q", tt.value, got, want)
			}
			if short != tt.short {
				t.Errorf("too short to be filtered, for %q: got %t, want %t", tt.value, short, tt.short)
			}
			for _, form := range forms {
				if len(form) < MinLength {
					t.Errorf("form %q of %q: got %d bytes, want at least %d", form, tt.value, len(form), MinLength)
				}
			}
		})
	}
}

// Spec: SCT-028
func TestPercentEncode(t *testing.T) {
	// The rule of RFC 3986, stated independently of the encoder.
	syntax := regexp.MustCompile(`^([A-Za-z0-9._~-]|%[0-9A-F]{2})*$`)
	every := make([]byte, 256)
	for i := range every {
		every[i] = byte(i)
	}
	tests := []struct {
		name  string
		value []byte
		want  string
	}{
		{name: "unreserved_characters", value: []byte("AZaz09-._~"), want: "AZaz09-._~"},
		{name: "reserved_characters", value: []byte(":/?#[]@!$&'()*+,;="), want: "%3A%2F%3F%23%5B%5D%40%21%24%26%27%28%29%2A%2B%2C%3B%3D"},
		{name: "space_and_percent", value: []byte("a b%c"), want: "a%20b%25c"},
		{name: "text_outside_ascii", value: []byte("grüße"), want: "gr%C3%BC%C3%9Fe"},
		{name: "control_characters", value: []byte{0x00, 0x0a, 0x7f, 0xff}, want: "%00%0A%7F%FF"},
		{name: "empty", value: nil, want: ""},
		{name: "every_byte", value: every},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(percentEncode(tt.value))
			if tt.want != "" && got != tt.want {
				t.Errorf("percentEncode(%q): got %q, want %q", tt.value, got, tt.want)
			}
			if !syntax.MatchString(got) {
				t.Errorf("percentEncode(%q): got %q, want unreserved characters and escapes with upper-case digits only", tt.value, got)
			}
			decoded, err := url.PathUnescape(got)
			if err != nil {
				t.Fatalf("PathUnescape(%q): got error %v, want none", got, err)
			}
			if decoded != string(tt.value) {
				t.Errorf("percentEncode(%q): got %q, which decodes to %q", tt.value, got, decoded)
			}
		})
	}
}

// Spec: SCT-028
func TestJSONEscape(t *testing.T) {
	var controls strings.Builder
	for b := range byte(0x20) {
		controls.WriteByte(b)
	}
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "plain_text", value: "made-up-value", want: "made-up-value"},
		{name: "quotation_mark_and_reverse_solidus", value: `a"b\c`, want: `a\"b\\c`},
		{name: "short_escapes", value: "a\bb\fc\nd\re\tf", want: `a\bb\fc\nd\re\tf`},
		{name: "other_control_characters", value: "\x00\x01\x1f", want: `\u0000\u0001\u001f`},
		{name: "characters_that_stay", value: "a/b<c>d&e'f\x7f", want: "a/b<c>d&e'f\x7f"},
		{name: "text_outside_ascii", value: "grüße 日本", want: "grüße 日本"},
		{name: "every_control_character", value: controls.String()},
		{name: "empty", value: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(jsonEscape([]byte(tt.value)))
			if tt.want != "" && got != tt.want {
				t.Errorf("jsonEscape(%q): got %q, want %q", tt.value, got, tt.want)
			}
			// The encoder of the standard library writes the same
			// text when it does not escape for HTML.
			var reference bytes.Buffer
			encoder := json.NewEncoder(&reference)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(tt.value); err != nil {
				t.Fatalf("Encode(%q): got error %v, want none", tt.value, err)
			}
			if want := strings.TrimSuffix(reference.String(), "\n"); `"`+got+`"` != want {
				t.Errorf("jsonEscape(%q): got %q, want the content of %s", tt.value, got, want)
			}
			var decoded string
			if err := json.Unmarshal([]byte(`"`+got+`"`), &decoded); err != nil {
				t.Fatalf("Unmarshal of the form %q: got error %v, want none", got, err)
			}
			if decoded != tt.value {
				t.Errorf("jsonEscape(%q): got %q, which decodes to %q", tt.value, got, decoded)
			}
		})
	}
}
