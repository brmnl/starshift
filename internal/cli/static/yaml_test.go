package static

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/config"
)

// text returns a shown scalar of the type string.
func text(content string) config.Shown {
	return config.Shown{Kind: config.KindScalar, Type: config.TypeString, Text: content}
}

// scalar returns a shown scalar of a type other than string.
func scalar(typ config.ScalarType, content string) config.Shown {
	return config.Shown{Kind: config.KindScalar, Type: typ, Text: content}
}

// mapOf returns a shown map with the entries, given as keys and values in
// turn.
func mapOf(entries ...any) config.Shown {
	shown := config.Shown{Kind: config.KindMap}
	for i := 0; i+1 < len(entries); i += 2 {
		key, _ := entries[i].(string)
		value, _ := entries[i+1].(config.Shown)
		shown.Entries = append(shown.Entries, config.ShownEntry{Key: key, Value: value})
	}
	return shown
}

// listOf returns a shown list with the items.
func listOf(items ...config.Shown) config.Shown {
	return config.Shown{Kind: config.KindList, Items: items}
}

// yamlOf returns the YAML text of a shown value.
func yamlOf(t *testing.T, v config.Shown) string {
	t.Helper()
	var b bytes.Buffer
	p := &printer{w: &b}
	writeYAML(p, v)
	if p.err != nil {
		t.Fatalf("writeYAML: got error %v, want none", p.err)
	}
	return b.String()
}

// sameAsParsed reports what differs between a shown value and the value
// that the parser of the configuration reads from its YAML text, or the
// empty string when nothing does.
func sameAsParsed(shown config.Shown, n *config.Node, path string) string {
	if n == nil {
		return path + ": got no value, want one"
	}
	if shown.Kind != n.Kind {
		return path + ": got another kind of value"
	}
	switch shown.Kind {
	case config.KindMap:
		if len(shown.Entries) != len(n.Entries) {
			return path + ": got another number of entries"
		}
		for i, e := range shown.Entries {
			if n.Entries[i].Key != e.Key {
				return path + ": got the key " + n.Entries[i].Key + ", want " + e.Key
			}
			if difference := sameAsParsed(e.Value, n.Entries[i].Value, path+"."+e.Key); difference != "" {
				return difference
			}
		}
	case config.KindList:
		if len(shown.Items) != len(n.Items) {
			return path + ": got another number of items"
		}
		for i, item := range shown.Items {
			if difference := sameAsParsed(item, n.Items[i], path+"[]"); difference != "" {
				return difference
			}
		}
	case config.KindScalar:
		if n.Text != shown.Text {
			return path + ": got the text " + n.Text + ", want " + shown.Text
		}
		// A string that is written without quotes is one that no reader
		// takes for a boolean, a number or null; a value of another type
		// is written without quotes.
		if plain := n.Style == config.StylePlain; plain != (shown.Type != config.TypeString || isPlainYAML(shown.Text)) {
			return path + ": got the scalar " + n.Text + " written in another style than its type asks for"
		}
	}
	return ""
}

// Spec: CFG-043
func TestWriteYAML_Layout(t *testing.T) {
	tests := []struct {
		name  string
		value config.Shown
		want  string
	}{
		{name: "string", value: text("web"), want: "web\n"},
		{name: "string_that_needs_quotes", value: text("1.10"), want: "\"1.10\"\n"},
		{name: "integer", value: scalar(config.TypeInteger, "8080"), want: "8080\n"},
		{name: "negative_integer", value: scalar(config.TypeInteger, "-1"), want: "-1\n"},
		{name: "boolean", value: scalar(config.TypeBoolean, "false"), want: "false\n"},
		{name: "decimal", value: scalar(config.TypeDecimal, "0.50"), want: "0.50\n"},
		{name: "integer_whose_text_is_none", value: scalar(config.TypeInteger, "0x1F"), want: "\"0x1F\"\n"},
		{name: "boolean_whose_text_is_none", value: scalar(config.TypeBoolean, "yes"), want: "\"yes\"\n"},
		{name: "empty_map", value: mapOf(), want: "{}\n"},
		{name: "empty_list", value: listOf(), want: "[]\n"},
		{name: "map", value: mapOf("a", text("x"), "b", scalar(config.TypeInteger, "2")), want: "a: x\nb: 2\n"},
		{name: "list", value: listOf(text("a"), text("b")), want: "- a\n- b\n"},
		{
			name:  "map_in_a_map",
			value: mapOf("web", mapOf("port", scalar(config.TypeInteger, "80"), "environment", mapOf("A", text("1"))), "empty", mapOf(), "none", listOf()),
			want:  "web:\n  port: 80\n  environment:\n    A: \"1\"\nempty: {}\nnone: []\n",
		},
		{
			name:  "list_in_a_map",
			value: mapOf("command", listOf(text("bin/server"), text("--verbose")), "after", text("x")),
			want:  "command:\n  - bin/server\n  - \"--verbose\"\nafter: x\n",
		},
		{
			name:  "maps_in_a_list",
			value: listOf(mapOf("name", text("a"), "run", text("x"), "hosts", listOf(text("h"))), mapOf("name", text("b")), mapOf(), text("c")),
			want:  "- name: a\n  run: x\n  hosts:\n    - h\n- name: b\n- {}\n- c\n",
		},
		{
			name:  "lists_in_a_list",
			value: listOf(listOf(text("a"), text("b")), listOf(), listOf(listOf(text("c")))),
			want:  "- - a\n  - b\n- []\n- - - c\n",
		},
		{
			name:  "map_in_a_map_in_a_list",
			value: listOf(mapOf("tls", mapOf("mode", text("auto")), "port", scalar(config.TypeInteger, "443"))),
			want:  "- tls:\n    mode: auto\n  port: 443\n",
		},
		{
			name:  "keys_that_need_quotes",
			value: mapOf("on", text("x"), "8080", text("w"), "a b", text("z"), "", text(""), "key: with", mapOf("#", listOf())),
			want:  "\"on\": x\n\"8080\": w\na b: z\n\"\": \"\"\n\"key: with\":\n  \"#\": []\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := yamlOf(t, tt.value)
			if got != tt.want {
				t.Errorf("writeYAML:\n got %q\nwant %q", got, tt.want)
			}
			// A map is read back as the value that was written.
			if tt.value.Kind != config.KindMap || len(tt.value.Entries) == 0 {
				return
			}
			root, diags := config.Parse("written.yaml", []byte(got))
			if len(diags) != 0 {
				t.Fatalf("read the text again: got the diagnostics %v, want none", diags)
			}
			if difference := sameAsParsed(tt.value, root, "$"); difference != "" {
				t.Errorf("value read from %q: %s", got, difference)
			}
		})
	}
}

// Spec: CFG-043
func TestShownJSON(t *testing.T) {
	tests := []struct {
		name  string
		value config.Shown
		want  string
	}{
		{name: "string", value: text("web"), want: `"web"`},
		{name: "string_that_looks_like_a_number", value: text("1.10"), want: `"1.10"`},
		{name: "string_with_characters_to_escape", value: text("a\"b\\c\nd\x00"), want: `"a\"b\\c\nd\u0000"`},
		{name: "integer", value: scalar(config.TypeInteger, "8080"), want: `8080`},
		{name: "negative_integer", value: scalar(config.TypeInteger, "-1"), want: `-1`},
		{name: "boolean", value: scalar(config.TypeBoolean, "true"), want: `true`},
		{name: "decimal", value: scalar(config.TypeDecimal, "0.50"), want: `0.50`},
		{name: "integer_whose_text_is_none", value: scalar(config.TypeInteger, "0x1F"), want: `"0x1F"`},
		{name: "integer_whose_text_is_another_json_value", value: scalar(config.TypeInteger, "null"), want: `"null"`},
		{name: "boolean_whose_text_is_none", value: scalar(config.TypeBoolean, "1"), want: `"1"`},
		{name: "empty_map", value: mapOf(), want: `{}`},
		{name: "empty_list", value: listOf(), want: `[]`},
		{
			name:  "members_in_the_order_of_the_configuration",
			value: mapOf("web", mapOf("port", scalar(config.TypeInteger, "80")), "api", listOf(text("a"), mapOf("b", scalar(config.TypeBoolean, "false")))),
			want:  `{"web":{"port":80},"api":["a",{"b":false}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(ShownJSON{value: tt.value})
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("JSON form: got %s, want %s", got, tt.want)
			}
		})
	}
}

// FuzzYAMLString checks that a string is read back as it is, as a value
// and as a key, whatever it holds, and that it is written without quotes
// only where the narrow rule of the writer allows it.
//
// Spec: CFG-043
func FuzzYAMLString(f *testing.F) {
	for _, seed := range []string{
		"", "web", "1.10", "true", "null", "~", "a: b", "a #b", "- a", "[redacted]", "say \"hi\": now", "a\nb", "a\tb", "caf\u00e9",
		"postgres://app:[redacted]@db.internal/app", "echo ${HOME} $$", "'single'", "a\\b", " a ", "\x00", "\u2028", "\ufeff", "0x1F", "12:30",
		"2026-12-29", ".inf", "<<", "*a", "&a", "!a", "|", ">", "%", "@", "`", "?", ":", ",", "{", "}", "#", "a:", "a ", "30s", "512MiB", "\x7f", "\u0085",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		// The texts of a configuration are valid UTF-8.
		if !utf8.ValidString(content) {
			return
		}
		value := mapOf("key", text(content), "list", listOf(text(content)), "map", mapOf(content, text("value")))
		written := yamlOf(t, value)
		if strings.Count(written, "\n") != 5 {
			t.Fatalf("text of %q: got %q, want one line for each entry and item", content, written)
		}
		root, diags := config.Parse("written.yaml", []byte(written))
		if len(diags) != 0 {
			t.Fatalf("read %q again: got the diagnostics %v, want none", written, diags)
		}
		if difference := sameAsParsed(value, root, "$"); difference != "" {
			t.Errorf("value read from %q: %s", written, difference)
		}
	})
}

// Spec: CFG-043
func TestYAMLString(t *testing.T) {
	tests := []struct {
		text string
		want string
	}{
		{text: "web", want: "web"},
		{text: "web-1", want: "web-1"},
		{text: "bin/server --port 8080", want: "bin/server --port 8080"},
		{text: "registry.example.com/myapp/web", want: "registry.example.com/myapp/web"},
		{text: "registry.example.com:5000/web", want: "registry.example.com:5000/web"},
		{text: "30s", want: "30s"},
		{text: "1m30s", want: "1m30s"},
		{text: "512MiB", want: "512MiB"},
		{text: "/var/lib/app", want: "/var/lib/app"},
		{text: ".env", want: ".env"},
		{text: "a,b", want: "a,b"},
		{text: "user@example.com", want: "user@example.com"},
		{text: "KEY=value", want: "KEY=value"},
		// A text that reads as another type without quotes.
		{text: "", want: `""`},
		{text: "true", want: `"true"`},
		{text: "False", want: `"False"`},
		{text: "yes", want: `"yes"`},
		{text: "NO", want: `"NO"`},
		{text: "on", want: `"on"`},
		{text: "off", want: `"off"`},
		{text: "y", want: `"y"`},
		{text: "n", want: `"n"`},
		{text: "null", want: `"null"`},
		{text: "Null", want: `"Null"`},
		{text: "~", want: `"~"`},
		{text: ".inf", want: `".inf"`},
		{text: ".NaN", want: `".NaN"`},
		{text: "1", want: `"1"`},
		{text: "8080", want: `"8080"`},
		{text: "1.10", want: `"1.10"`},
		{text: ".5", want: `".5"`},
		{text: "1e3", want: `"1e3"`},
		{text: "0x1F", want: `"0x1F"`},
		{text: "0o17", want: `"0o17"`},
		{text: "0777", want: `"0777"`},
		{text: "1_000", want: `"1_000"`},
		{text: "12:30:00", want: `"12:30:00"`},
		{text: "2026-12-29", want: `"2026-12-29"`},
		{text: "2026-12-29T10:15:02Z", want: `"2026-12-29T10:15:02Z"`},
		{text: "192.0.2.10", want: `"192.0.2.10"`},
		{text: "-1", want: `"-1"`},
		{text: "+1", want: `"+1"`},
		// A text with a character that has a meaning in YAML.
		{text: "a: b", want: `"a: b"`},
		{text: "a:", want: `"a:"`},
		{text: ":a", want: `":a"`},
		{text: "a #b", want: `"a #b"`},
		{text: "#a", want: `"#a"`},
		{text: "- a", want: `"- a"`},
		{text: "--verbose", want: `"--verbose"`},
		{text: "[redacted]", want: `"[redacted]"`},
		{text: "{a}", want: `"{a}"`},
		{text: "*alias", want: `"*alias"`},
		{text: "&anchor", want: `"&anchor"`},
		{text: "!tag", want: `"!tag"`},
		{text: "|", want: `"|"`},
		{text: ">", want: `">"`},
		{text: "%TAG", want: `"%TAG"`},
		{text: "@a", want: `"@a"`},
		{text: "`a`", want: "\"`a`\""},
		{text: "'a'", want: `"'a'"`},
		{text: `"a"`, want: `"\"a\""`},
		{text: `a\b`, want: `"a\\b"`},
		{text: "$HOME", want: `"$HOME"`},
		{text: "a?", want: `"a?"`},
		{text: " a", want: `" a"`},
		{text: "a ", want: `"a "`},
		{text: "a  b", want: `"a  b"`},
		{text: "a\nb", want: `"a\nb"`},
		{text: "a\tb", want: `"a\tb"`},
		{text: "a\x00b", want: `"a\x00b"`},
		{text: "a\x1bb", want: `"a\x1bb"`},
		{text: "caf\u00e9", want: "\"caf\u00e9\""},
		{text: "a\u2028b", want: `"a\u2028b"`},
		{text: "<<", want: `"<<"`},
		{text: "=", want: `"="`},
	}
	for _, tt := range tests {
		t.Run(label(tt.text), func(t *testing.T) {
			if got := yamlString(tt.text); got != tt.want {
				t.Errorf("yamlString(%q): got %s, want %s", tt.text, got, tt.want)
			}
		})
	}
}

// label returns a value as a part of the name of a subtest.
func label(value string) string {
	const maxLength = 32
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, value)
	if len(name) > maxLength {
		name = name[:maxLength]
	}
	if name == "" {
		return "empty"
	}
	return name
}
