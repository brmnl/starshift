package config

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// parseValid reads a text that is within the accepted subset.
func parseValid(t *testing.T, text string) *Node {
	t.Helper()
	root, diags := Parse(testFile, []byte(text))
	if root == nil || len(diags) != 0 {
		t.Fatalf("Parse: got document %t and diagnostics %v, want a document and no diagnostics", root != nil, diags)
	}
	return root
}

// valueAt returns the value at a path below the top-level map. A step of
// the path is a key, or the index of a list item in decimal digits.
func valueAt(t *testing.T, root *Node, steps ...string) value {
	t.Helper()
	v := top(root)
	for _, s := range steps {
		if v.node.Kind == KindList {
			index, err := strconv.Atoi(s)
			if err != nil || index < 0 || index >= len(v.node.Items) {
				t.Fatalf("step %q of path %v: got no item, want one", s, steps)
			}
			v = v.item(index)
			continue
		}
		e, ok := v.node.Entry(s)
		if !ok {
			t.Fatalf("step %q of path %v: got no entry, want one", s, steps)
		}
		v = v.member(e)
	}
	return v
}

// field reads the text "key: <written>" and returns the value of the key.
func field(t *testing.T, written string) value {
	t.Helper()
	return valueAt(t, parseValid(t, "key: "+written+"\n"), "key")
}

// wantFault checks that a reader reported exactly one error with the given
// code for the key, and that its message and hint hold the given parts.
func wantFault(t *testing.T, r *report, code string, parts ...string) {
	t.Helper()
	if len(r.diags) != 1 {
		t.Fatalf("diagnostics: got %d (%v), want 1", len(r.diags), r.diags)
	}
	d := r.diags[0]
	if d.Severity != SeverityError || d.Code != code || d.File != testFile || d.Line < 1 || d.Column < 1 {
		t.Errorf("diagnostic: got %+v, want an error %s with file, line and column", d, code)
	}
	for _, part := range parts {
		if !strings.Contains(d.Message+" ("+d.Hint+")", part) {
			t.Errorf("diagnostic: got message %q and hint %q, want them to contain %q", d.Message, d.Hint, part)
		}
	}
}

// Spec: CFG-007
func TestTyping_String(t *testing.T) {
	accepted := []struct {
		name    string
		written string
		want    string
	}{
		{name: "plain", written: "bin/server", want: "bin/server"},
		{name: "double_quoted", written: `"a b"`, want: "a b"},
		{name: "single_quoted", written: `'a b'`, want: "a b"},
		{name: "literal_block", written: "|\n  one\n  two", want: "one\ntwo\n"},
		{name: "folded_block", written: ">\n  one\n  two", want: "one two\n"},
		{name: "plain_number_with_a_trailing_zero", written: "1.10", want: "1.10"},
		{name: "plain_number_with_a_leading_zero", written: "0777", want: "0777"},
		{name: "plain_integer", written: "4", want: "4"},
		{name: "plain_hexadecimal_number", written: "0x1F", want: "0x1F"},
		{name: "plain_exponent", written: "1e3", want: "1e3"},
		{name: "quoted_boolean_word", written: `"no"`, want: "no"},
		{name: "quoted_null", written: `'null'`, want: "null"},
		{name: "quoted_tilde", written: `"~"`, want: "~"},
		{name: "empty_quoted", written: `""`, want: ""},
		{name: "word_that_starts_like_a_boolean", written: "nothing", want: "nothing"},
		{name: "file_mode_in_quotes", written: `"0640"`, want: "0640"},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			got, ok := r.text(field(t, tt.written), "")
			if !ok || len(r.diags) != 0 {
				t.Fatalf("text: got ok %t and diagnostics %v, want a string and no diagnostics", ok, r.diags)
			}
			if got != tt.want {
				t.Errorf("text: got %q, want %q", got, tt.want)
			}
		})
	}

	words := []string{
		"true", "false", "yes", "no", "on", "off", "y", "n",
		"True", "FALSE", "Yes", "NO", "On", "OFF", "Y", "N",
	}
	for _, word := range words {
		t.Run("plain_"+word, func(t *testing.T) {
			r := &report{file: testFile}
			if got, ok := r.text(field(t, word), ""); ok || got != "" {
				t.Errorf("text: got %q and ok %t, want an error", got, ok)
			}
			wantFault(t, r, codeValueType, "quote this value", `write "`+word+`"`)
		})
	}

	rejected := []struct {
		name    string
		written string
		parts   []string
	}{
		{name: "no_value", written: "", parts: []string{"the key has no value", "required is a string", `(remove the key, or write "")`}},
		// A plain null is a null value for a string key as for every other
		// key. The hint also says how the word itself is written.
		{name: "null", written: "null", parts: []string{"the key has no value", "required is a string", `or "null" for that word`}},
		{name: "null_with_a_capital", written: "Null", parts: []string{"the key has no value", `or "Null" for that word`}},
		{name: "null_in_upper_case", written: "NULL", parts: []string{"the key has no value", `or "NULL" for that word`}},
		{name: "tilde", written: "~", parts: []string{"the key has no value", `write "" for an empty string, or "~" for that word`}},
		{name: "map", written: "{a: b}", parts: []string{"a map is not accepted", "required is a string"}},
		{name: "list", written: "[a]", parts: []string{"a list is not accepted", "required is a string"}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.text(field(t, tt.written), ""); ok {
				t.Errorf("text: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.parts...)
		})
	}

	t.Run("the_message_states_what_the_key_requires", func(t *testing.T) {
		r := &report{file: testFile}
		if _, ok := r.text(field(t, "off"), "the name of a log driver"); ok {
			t.Errorf("text: got ok, want an error")
		}
		wantFault(t, r, codeValueType, "quote this value", "required is the name of a log driver")
	})
}

// Spec: CFG-007
func TestTyping_Boolean(t *testing.T) {
	accepted := []struct {
		written string
		want    bool
	}{
		{written: "true", want: true},
		{written: "false", want: false},
		// The type follows from the key and never from quoting.
		{written: `"true"`, want: true},
		{written: `'false'`, want: false},
	}
	for _, tt := range accepted {
		t.Run(tt.written, func(t *testing.T) {
			r := &report{file: testFile}
			got, ok := r.boolean(field(t, tt.written), "")
			if !ok || got != tt.want || len(r.diags) != 0 {
				t.Errorf("boolean: got %t, ok %t and diagnostics %v, want %t and no diagnostics", got, ok, r.diags, tt.want)
			}
		})
	}

	for _, written := range []string{"yes", "no", "on", "off", "True", "FALSE", "1", "0", "y", "n", `"yes"`, "enabled", "truee"} {
		t.Run(written, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.boolean(field(t, written), ""); ok {
				t.Errorf("boolean: got ok, want an error")
			}
			wantFault(t, r, codeValueType, "the value is no boolean", "use true or false")
		})
	}

	rejected := []struct {
		name    string
		written string
		parts   []string
	}{
		{name: "no_value", written: "", parts: []string{"the key has no value", "required is true or false", "remove the key, or give it a value"}},
		{name: "null", written: "null", parts: []string{"the key has no value"}},
		{name: "tilde", written: "~", parts: []string{"the key has no value"}},
		{name: "map", written: "{a: b}", parts: []string{"a map is not accepted", "required is true or false"}},
		{name: "list", written: "[true]", parts: []string{"a list is not accepted"}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.boolean(field(t, tt.written), ""); ok {
				t.Errorf("boolean: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.parts...)
		})
	}
}

// Spec: CFG-007
func TestTyping_Integer(t *testing.T) {
	accepted := []struct {
		written string
		want    int64
	}{
		{written: "0", want: 0},
		{written: "8080", want: 8080},
		{written: "-1", want: -1},
		{written: "-0", want: 0},
		{written: `"5"`, want: 5},
		{written: "9223372036854775807", want: 9223372036854775807},
		{written: "-9223372036854775808", want: -9223372036854775808},
	}
	for _, tt := range accepted {
		t.Run(tt.written, func(t *testing.T) {
			r := &report{file: testFile}
			got, ok := r.integer(field(t, tt.written), "")
			if !ok || got != tt.want || len(r.diags) != 0 {
				t.Errorf("integer: got %d, ok %t and diagnostics %v, want %d and no diagnostics", got, ok, r.diags, tt.want)
			}
		})
	}

	rejected := []struct {
		written string
		parts   []string
	}{
		{written: "0777", parts: []string{"a leading zero is not accepted", "octal forms are not supported"}},
		{written: "007", parts: []string{"a leading zero is not accepted"}},
		{written: "-01", parts: []string{"a leading zero is not accepted"}},
		{written: "0o17", parts: []string{"octal forms are not supported"}},
		{written: "0x1F", parts: []string{"hexadecimal forms are not supported"}},
		{written: "0X1f", parts: []string{"hexadecimal forms are not supported"}},
		{written: "0b101", parts: []string{"binary forms are not supported"}},
		{written: "1_000", parts: []string{"digit separators are not accepted"}},
		{written: "1e3", parts: []string{"exponents are not accepted"}},
		{written: "1E3", parts: []string{"exponents are not accepted"}},
		{written: "1.5e3", parts: []string{"exponents are not accepted"}},
		{written: "1.5", parts: []string{"fractions are not accepted"}},
		{written: "1.0", parts: []string{"fractions are not accepted"}},
		{written: "+5", parts: []string{"a leading + is not accepted"}},
		{written: "'-'", parts: []string{"the value holds no digit"}},
		{written: `""`, parts: []string{"the value holds no digit"}},
		{written: "eighty", parts: []string{"an integer is written in decimal digits"}},
		{written: "true", parts: []string{"an integer is written in decimal digits"}},
		{written: "12a", parts: []string{"an integer is written in decimal digits"}},
		{written: "٣", parts: []string{"an integer is written in decimal digits"}},
		{written: "9223372036854775808", parts: []string{"outside the range of integers"}},
		{written: "-9223372036854775809", parts: []string{"outside the range of integers"}},
	}
	for _, tt := range rejected {
		t.Run(tt.written, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.integer(field(t, tt.written), "a port from 1 to 65535"); ok {
				t.Errorf("integer: got ok, want an error")
			}
			wantFault(t, r, codeValueType, append(tt.parts, "the value is no integer", "required is a port from 1 to 65535")...)
		})
	}

	other := []struct {
		name    string
		written string
		parts   []string
	}{
		{name: "no_value", written: "", parts: []string{"the key has no value", "required is an integer"}},
		{name: "map", written: "{a: 1}", parts: []string{"a map is not accepted", "required is an integer"}},
		{name: "list", written: "[1]", parts: []string{"a list is not accepted", "required is an integer"}},
	}
	for _, tt := range other {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.integer(field(t, tt.written), ""); ok {
				t.Errorf("integer: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.parts...)
		})
	}
}

// Spec: CFG-007
func TestTyping_Decimal(t *testing.T) {
	for _, written := range []string{"1", "0", "1.5", "0.25", "-1.5", "1.50", "10.000", `"0.5"`, "-0.0"} {
		t.Run(written, func(t *testing.T) {
			r := &report{file: testFile}
			v := field(t, written)
			got, ok := r.decimal(v, "")
			if !ok || got != v.node.Text || len(r.diags) != 0 {
				t.Errorf("decimal: got %q, ok %t and diagnostics %v, want %q and no diagnostics", got, ok, r.diags, v.node.Text)
			}
		})
	}

	rejected := []struct {
		written string
		parts   []string
	}{
		{written: "1e3", parts: []string{"exponents are not accepted"}},
		{written: "1.5E-3", parts: []string{"exponents are not accepted"}},
		{written: ".inf", parts: []string{"infinity and values that are no number are not accepted"}},
		{written: "-.inf", parts: []string{"infinity and values that are no number are not accepted"}},
		{written: ".NaN", parts: []string{"infinity and values that are no number are not accepted"}},
		{written: "0x1F", parts: []string{"hexadecimal, octal and binary forms are not supported"}},
		{written: "1_000.5", parts: []string{"digit separators are not accepted"}},
		{written: "1.", parts: []string{"optionally followed by . and decimal digits"}},
		{written: ".5", parts: []string{"optionally followed by . and decimal digits"}},
		{written: "01.5", parts: []string{"without leading zeros"}},
		{written: "1.2.3", parts: []string{"optionally followed by . and decimal digits"}},
		{written: "+1.5", parts: []string{"optionally followed by . and decimal digits"}},
		{written: "half", parts: []string{"optionally followed by . and decimal digits"}},
	}
	for _, tt := range rejected {
		t.Run(tt.written, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.decimal(field(t, tt.written), "a number of processors above 0"); ok {
				t.Errorf("decimal: got ok, want an error")
			}
			wantFault(t, r, codeValueType, append(tt.parts, "the value is no decimal number", "required is a number of processors above 0")...)
		})
	}

	t.Run("no_value", func(t *testing.T) {
		r := &report{file: testFile}
		if _, ok := r.decimal(field(t, ""), ""); ok {
			t.Errorf("decimal: got ok, want an error")
		}
		wantFault(t, r, codeValueType, "the key has no value", "required is a decimal number such as 1.5")
	})
}

// Spec: CFG-007
func TestTyping_MapsAndLists(t *testing.T) {
	t.Run("map", func(t *testing.T) {
		r := &report{file: testFile}
		members, ok := r.members(field(t, "{a: 1, b: [2], c: {d: 3}}"), "")
		if !ok || len(r.diags) != 0 || len(members) != 3 {
			t.Fatalf("members: got %d, ok %t and diagnostics %v, want 3 and no diagnostics", len(members), ok, r.diags)
		}
		for i, want := range []string{"key.a", "key.b", "key.c"} {
			if got := members[i].keyPath(); got != want {
				t.Errorf("member %d: got the key path %q, want %q", i, got, want)
			}
		}
	})
	t.Run("list", func(t *testing.T) {
		r := &report{file: testFile}
		items, ok := r.items(field(t, "[a, {b: 1}, [c]]"), "")
		if !ok || len(r.diags) != 0 || len(items) != 3 {
			t.Fatalf("items: got %d, ok %t and diagnostics %v, want 3 and no diagnostics", len(items), ok, r.diags)
		}
		for i, want := range []string{"key[0]", "key[1]", "key[2]"} {
			if got := items[i].keyPath(); got != want {
				t.Errorf("item %d: got the key path %q, want %q", i, got, want)
			}
		}
	})
	t.Run("empty_map_and_empty_list", func(t *testing.T) {
		r := &report{file: testFile}
		members, isMap := r.members(field(t, "{}"), "")
		items, isList := r.items(field(t, "[]"), "")
		if !isMap || !isList || len(members) != 0 || len(items) != 0 || len(r.diags) != 0 {
			t.Errorf("empty values: got map %t with %d members, list %t with %d items and diagnostics %v, want both empty",
				isMap, len(members), isList, len(items), r.diags)
		}
	})

	rejected := []struct {
		name    string
		written string
		list    bool
		parts   []string
	}{
		{name: "scalar_where_a_map_is_required", written: "text", parts: []string{"a scalar is not accepted", "required is a map"}},
		{name: "list_where_a_map_is_required", written: "[a]", parts: []string{"a list is not accepted", "required is a map"}},
		{name: "scalar_where_a_list_is_required", written: "text", list: true, parts: []string{"a scalar is not accepted", "required is a list"}},
		{name: "map_where_a_list_is_required", written: "{a: b}", list: true, parts: []string{"a map is not accepted", "required is a list"}},
		{name: "no_value_where_a_map_is_required", written: "", parts: []string{"the key has no value", "required is a map", `remove the key, or write "key: {}"`}},
		{name: "null_where_a_map_is_required", written: "null", parts: []string{"the key has no value", `write "key: {}"`}},
		{name: "tilde_where_a_list_is_required", written: "~", list: true, parts: []string{"the key has no value", "required is a list", `remove the key, or write "key: []"`}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			ok := false
			if tt.list {
				_, ok = r.items(field(t, tt.written), "")
			} else {
				_, ok = r.members(field(t, tt.written), "")
			}
			if ok {
				t.Errorf("reader: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.parts...)
		})
	}

	t.Run("the_message_states_what_the_key_requires", func(t *testing.T) {
		r := &report{file: testFile}
		_, isMap := r.members(field(t, "text"), "a map from server name to server")
		_, isList := r.items(field(t, "text"), "a list of host names")
		if isMap || isList || len(r.diags) != 2 {
			t.Fatalf("readers: got map %t, list %t and diagnostics %v, want two errors", isMap, isList, r.diags)
		}
		for i, want := range []string{"required is a map from server name to server", "required is a list of host names"} {
			if !strings.Contains(r.diags[i].Message, want) {
				t.Errorf("diagnostic %d: got message %q, want it to contain %q", i, r.diags[i].Message, want)
			}
		}
	})
}

// Spec: CFG-007
func TestTyping_NullValueInTheBase(t *testing.T) {
	text := "services:\n  web:\n  api: ~\ncommand:\n  - bin/server\n  -\n  - null\n"
	root := parseValid(t, text)
	tests := []struct {
		name  string
		path  []string
		line  int
		parts []string
	}{
		{
			name: "service_without_a_value", path: []string{"services", "web"}, line: 2,
			parts: []string{"the key has no value", "required is a map", `remove the key, or write "web: {}"`},
		},
		{
			name: "service_with_a_tilde", path: []string{"services", "api"}, line: 3,
			parts: []string{"the key has no value", `remove the key, or write "api: {}"`},
		},
		{
			name: "list_entry_without_a_value", path: []string{"command", "1"}, line: 6,
			parts: []string{"the list entry has no value", "remove the entry, or write {}"},
		},
		{
			name: "list_entry_with_null", path: []string{"command", "2"}, line: 7,
			parts: []string{"the list entry has no value"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			v := valueAt(t, root, tt.path...)
			if _, ok := r.members(v, ""); ok {
				t.Errorf("members: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.parts...)
			if r.diags[0].Line != tt.line || r.diags[0].Path != v.keyPath() {
				t.Errorf("diagnostic: got line %d and key path %q, want line %d and %q", r.diags[0].Line, r.diags[0].Path, tt.line, v.keyPath())
			}
		})
	}
}

// Spec: CFG-008
func TestTyping_Duration(t *testing.T) {
	accepted := []struct {
		name    string
		written string
		limits  span
		want    time.Duration
	}{
		{name: "seconds", written: "30s", limits: defaultSpan(), want: 30 * time.Second},
		{name: "two_pairs", written: "1m30s", limits: defaultSpan(), want: 90 * time.Second},
		{name: "quoted", written: `"10m"`, limits: defaultSpan(), want: 10 * time.Minute},
		{name: "lower_end_of_the_default_range", written: "1s", limits: defaultSpan(), want: time.Second},
		{name: "lower_end_in_milliseconds", written: "1000ms", limits: defaultSpan(), want: time.Second},
		{name: "upper_end_of_the_default_range", written: "24h", limits: defaultSpan(), want: 24 * time.Hour},
		{name: "zero_where_the_key_gives_it_a_meaning", written: "0s", limits: span{min: time.Second, max: 24 * time.Hour, zero: true}, want: 0},
		{name: "range_of_the_key", written: "5m", limits: span{min: time.Second, max: 5 * time.Minute}, want: 5 * time.Minute},
		{name: "milliseconds_where_the_key_allows_them", written: "250ms", limits: span{min: time.Millisecond, max: time.Minute}, want: 250 * time.Millisecond},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			got, ok := r.duration(field(t, tt.written), tt.limits, "")
			if !ok || got != tt.want || len(r.diags) != 0 {
				t.Errorf("duration: got %s, ok %t and diagnostics %v, want %s and no diagnostics", got, ok, r.diags, tt.want)
			}
		})
	}

	rejected := []struct {
		name    string
		written string
		limits  span
		code    string
		parts   []string
	}{
		{
			name: "number_without_a_unit", written: "30", limits: defaultSpan(), code: codeValueType,
			parts: []string{"the value is no duration", "the number 30 has no unit", "write 30s, for example"},
		},
		{
			name: "units_in_ascending_order", written: "30s1m", limits: defaultSpan(), code: codeValueType,
			parts: []string{"the value is no duration", "the units are not in descending order"},
		},
		{name: "unit_twice", written: "1m2m", limits: defaultSpan(), code: codeValueType, parts: []string{"given more than once"}},
		{name: "negative", written: "-5s", limits: defaultSpan(), code: codeValueType, parts: []string{`the character "-" is not allowed`}},
		{name: "space", written: "30 s", limits: defaultSpan(), code: codeValueType, parts: []string{"is not allowed"}},
		{name: "word", written: "soon", limits: defaultSpan(), code: codeValueType, parts: []string{"the value is no duration"}},
		{name: "empty_string", written: `""`, limits: defaultSpan(), code: codeValueType, parts: []string{"the value is empty"}},
		{name: "no_value", written: "", limits: defaultSpan(), code: codeValueType, parts: []string{"the key has no value", "required is a duration such as 30s or 1m30s"}},
		{name: "map", written: "{seconds: 30}", limits: defaultSpan(), code: codeValueType, parts: []string{"a map is not accepted"}},
		{
			name: "zero_in_the_default_range", written: "0s", limits: defaultSpan(), code: codeValueInvalid,
			parts: []string{"outside the range of its key", "accepted is 1s to 24h"},
		},
		{name: "below_the_default_range", written: "999ms", limits: defaultSpan(), code: codeValueInvalid, parts: []string{"accepted is 1s to 24h"}},
		{name: "above_the_default_range", written: "24h1ms", limits: defaultSpan(), code: codeValueInvalid, parts: []string{"accepted is 1s to 24h"}},
		{name: "above_the_default_range_in_hours", written: "25h", limits: defaultSpan(), code: codeValueInvalid, parts: []string{"accepted is 1s to 24h"}},
		{
			name: "above_the_range_of_the_key", written: "10m", limits: span{min: time.Second, max: 5 * time.Minute}, code: codeValueInvalid,
			parts: []string{"accepted is 1s to 5m"},
		},
		{
			name: "between_zero_and_the_range", written: "500ms", limits: span{min: time.Second, max: time.Hour, zero: true}, code: codeValueInvalid,
			parts: []string{"accepted is 1s to 1h, or 0s"},
		},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if got, ok := r.duration(field(t, tt.written), tt.limits, ""); ok || got != 0 {
				t.Errorf("duration: got %s and ok %t, want an error", got, ok)
			}
			wantFault(t, r, tt.code, tt.parts...)
		})
	}

	t.Run("the_message_states_what_the_key_requires", func(t *testing.T) {
		r := &report{file: testFile}
		if _, ok := r.duration(field(t, "30"), defaultSpan(), "the time that a readiness check may take"); ok {
			t.Errorf("duration: got ok, want an error")
		}
		wantFault(t, r, codeValueType, "the number 30 has no unit", "required is the time that a readiness check may take")
	})
}

// Spec: CFG-008
func TestTyping_Size(t *testing.T) {
	accepted := []struct {
		written string
		want    int64
	}{
		{written: "512MiB", want: 512 << 20},
		{written: "512m", want: 512 << 20},
		{written: "16KiB", want: 16 << 10},
		{written: "1g", want: 1 << 30},
		{written: `"64mb"`, want: 64 << 20},
		{written: "0B", want: 0},
	}
	for _, tt := range accepted {
		t.Run(tt.written, func(t *testing.T) {
			r := &report{file: testFile}
			got, ok := r.size(field(t, tt.written), "")
			if !ok || got != tt.want || len(r.diags) != 0 {
				t.Errorf("size: got %d, ok %t and diagnostics %v, want %d and no diagnostics", got, ok, r.diags, tt.want)
			}
		})
	}

	rejected := []struct {
		name    string
		written string
		parts   []string
	}{
		{name: "number_without_a_unit", written: "512", parts: []string{"the value is no size", "the number 512 has no unit", "write 512MiB, for example"}},
		{name: "unknown_unit", written: "512MB", parts: []string{"the value is no size", `"MB" is not a unit`}},
		{name: "fraction", written: "1.5GiB", parts: []string{`the character "." is not allowed`}},
		{name: "space", written: "16 KiB", parts: []string{`the character " " is not allowed`}},
		{name: "negative", written: "-1MiB", parts: []string{`the character "-" is not allowed`}},
		{name: "too_large", written: "8388608TiB", parts: []string{"the size is too large"}},
		{name: "no_value", written: "", parts: []string{"the key has no value", "required is a size such as 512MiB"}},
		{name: "list", written: "[512MiB]", parts: []string{"a list is not accepted", "required is a size such as 512MiB"}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if got, ok := r.size(field(t, tt.written), ""); ok || got != 0 {
				t.Errorf("size: got %d and ok %t, want an error", got, ok)
			}
			wantFault(t, r, codeValueType, tt.parts...)
		})
	}

	t.Run("the_message_states_what_the_key_requires", func(t *testing.T) {
		r := &report{file: testFile}
		if _, ok := r.size(field(t, "512"), "a memory limit of at least 6MiB"); ok {
			t.Errorf("size: got ok, want an error")
		}
		wantFault(t, r, codeValueType, "the number 512 has no unit", "required is a memory limit of at least 6MiB")
	})
}

// Spec: CFG-007
func TestTyping_BooleanStatesWhatTheKeyRequires(t *testing.T) {
	r := &report{file: testFile}
	if _, ok := r.boolean(field(t, "yes"), "true to start an init process"); ok {
		t.Errorf("boolean: got ok, want an error")
	}
	wantFault(t, r, codeValueType, "use true or false", "required is true to start an init process")
}

// anchoredInterval returns a document in which an anchored map holds
// "interval: 30" on line 3, and in which line 40 refers to the anchor of
// line 2 through an alias and line 43 through a merge key.
func anchoredInterval() string {
	var b strings.Builder
	b.WriteString("x-checks:\n")              // line 1
	b.WriteString("  default: &check\n")      // line 2
	b.WriteString("    interval: 30\n")       // line 3
	b.WriteString("    path: /up\n")          // line 4
	b.WriteString("services:\n")              // line 5
	b.WriteString("  web:\n")                 // line 6
	b.WriteString("    health:\n")            // line 7
	b.WriteString("      interval: 30\n")     // line 8
	b.WriteString(strings.Repeat("#\n", 29))  // lines 9 to 37
	b.WriteString("  api:\n")                 // line 38
	b.WriteString("    image: example/api\n") // line 39
	b.WriteString("    health: *check\n")     // line 40
	b.WriteString("  worker:\n")              // line 41
	b.WriteString("    health:\n")            // line 42
	b.WriteString("      <<: *check\n")       // line 43
	b.WriteString("      path: /ready\n")     // line 44
	b.WriteString("  cron:\n")                // line 45
	b.WriteString("    timeout: &limit 30\n") // line 46
	b.WriteString("    stop_timeout: *limit\n")
	return b.String()
}

// Spec: CFG-009
func TestTyping_ValueThatCameFromAnAnchor(t *testing.T) {
	root := parseValid(t, anchoredInterval())
	tests := []struct {
		name string
		path []string
		// line and column are the position of the diagnostic.
		line   int
		column int
		// origin ends the message of a value that came from an anchor.
		origin string
	}{
		{
			name: "written_in_place", path: []string{"services", "web", "health", "interval"},
			line: 8, column: 17,
		},
		{
			name: "below_an_alias", path: []string{"services", "api", "health", "interval"},
			line: 40, column: 13,
			origin: "; the alias on line 40 refers to the anchor on line 2, and the value is written on line 3",
		},
		{
			name: "through_a_merge_key", path: []string{"services", "worker", "health", "interval"},
			line: 43, column: 11,
			origin: "; the alias on line 43 refers to the anchor on line 2, and the value is written on line 3",
		},
		{
			name: "alias_to_a_scalar", path: []string{"services", "cron", "stop_timeout"},
			line: 47, column: 19,
			origin: "; the alias on line 47 refers to the anchor on line 46",
		},
		{
			name: "anchored_value_itself", path: []string{"services", "cron", "timeout"},
			line: 46, column: 14,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			v := valueAt(t, root, tt.path...)
			if _, ok := r.duration(v, defaultSpan(), ""); ok {
				t.Fatalf("duration: got ok, want an error")
			}
			wantFault(t, r, codeValueType, "the number 30 has no unit")
			d := r.diags[0]
			if d.Line != tt.line || d.Column != tt.column {
				t.Errorf("position: got %d:%d, want %d:%d", d.Line, d.Column, tt.line, tt.column)
			}
			if d.Path != strings.Join(tt.path, ".") {
				t.Errorf("key path: got %q, want %q", d.Path, strings.Join(tt.path, "."))
			}
			const reason = "write 30s, for example"
			if got := d.Message[strings.Index(d.Message, reason)+len(reason):]; got != tt.origin {
				t.Errorf("end of the message: got %q, want %q", got, tt.origin)
			}
		})
	}
}

// Spec: CFG-009
func TestTyping_OutermostAliasIsNamed(t *testing.T) {
	text := "x-a: &inner\n  interval: 30\nx-b: &outer\n  health: *inner\nservices:\n  web: *outer\n  list:\n    - *inner\n"
	root := parseValid(t, text)
	tests := []struct {
		name   string
		path   []string
		line   int
		origin string
	}{
		{
			name: "alias_below_an_alias", path: []string{"services", "web", "health", "interval"}, line: 6,
			origin: "the alias on line 6 refers to the anchor on line 3, and the value is written on line 2",
		},
		{
			name: "alias_as_a_list_item", path: []string{"services", "list", "0", "interval"}, line: 8,
			origin: "the alias on line 8 refers to the anchor on line 1, and the value is written on line 2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			if _, ok := r.duration(valueAt(t, root, tt.path...), defaultSpan(), ""); ok {
				t.Fatalf("duration: got ok, want an error")
			}
			wantFault(t, r, codeValueType, tt.origin)
			if r.diags[0].Line != tt.line {
				t.Errorf("line: got %d, want %d", r.diags[0].Line, tt.line)
			}
		})
	}
}

// Spec: CFG-007
func TestTyping_KeyPathOfAListItem(t *testing.T) {
	root := parseValid(t, "services:\n  web:\n    routes:\n      - port: 080\n")
	r := &report{file: testFile}
	if _, ok := r.integer(valueAt(t, root, "services", "web", "routes", "0", "port"), ""); ok {
		t.Fatalf("integer: got ok, want an error")
	}
	wantFault(t, r, codeValueType, "a leading zero is not accepted")
	if got, want := r.diags[0].Path, "services.web.routes[0].port"; got != want {
		t.Errorf("key path: got %q, want %q", got, want)
	}
}
