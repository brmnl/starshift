package config

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testFile = "starshift.yaml"

// dump writes a value in a compact form: a plain scalar as its text, a
// quoted scalar in double quotes, a block scalar with a leading "|", a map
// in braces and a list in brackets.
func dump(n *Node) string {
	switch n.Kind {
	case KindScalar:
		switch n.Style {
		case StyleQuoted:
			return strconv.Quote(n.Text)
		case StyleBlock:
			return "|" + strconv.Quote(n.Text)
		default:
			return n.Text
		}
	case KindMap:
		parts := make([]string, 0, len(n.Entries))
		for _, e := range n.Entries {
			parts = append(parts, e.Key+": "+dump(e.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case KindList:
		parts := make([]string, 0, len(n.Items))
		for _, item := range n.Items {
			parts = append(parts, dump(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return "<kind " + strconv.Itoa(int(n.Kind)) + ">"
	}
}

// lookup returns the value at a path of keys below the top-level map.
func lookup(t *testing.T, root *Node, keys ...string) *Node {
	t.Helper()
	n := root
	for _, key := range keys {
		e, ok := n.Entry(key)
		if !ok {
			t.Fatalf("key %q of path %v: got no entry, want one", key, keys)
		}
		n = e.Value
	}
	return n
}

// measure returns the number of values of a document and its nesting depth,
// counted on the expanded document.
func measure(n *Node) (values, depth int) {
	values = 1
	for _, e := range n.Entries {
		v, d := measure(e.Value)
		values += v
		depth = max(depth, d)
	}
	for _, item := range n.Items {
		v, d := measure(item)
		values += v
		depth = max(depth, d)
	}
	if n.Kind != KindScalar {
		depth++
	}
	return values, depth
}

// Spec: CFG-005
func TestParse_AcceptedStyles(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "block_style",
			text: "version: 1\nservices:\n  web:\n    command:\n      - bin/web\n      - --port\n",
			want: "{version: 1, services: {web: {command: [bin/web, --port]}}}",
		},
		{
			name: "flow_style",
			text: "services: {web: {command: [bin/web, --port], labels: {}}}\nempty: []\n",
			want: "{services: {web: {command: [bin/web, --port], labels: {}}}, empty: []}",
		},
		{
			name: "quoted_scalars",
			text: "a: 'single'\nb: \"double\\tquoted\"\nc: plain text\n",
			want: `{a: "single", b: "double\tquoted", c: plain text}`,
		},
		{
			name: "literal_and_folded_block_scalars",
			text: "a: |\n  one\n  two\nb: >\n  one\n  two\n",
			want: `{a: |"one\ntwo\n", b: |"one two\n"}`,
		},
		{
			name: "comments",
			text: "# head\nversion: 1 # at the end of a line\n# foot\n",
			want: "{version: 1}",
		},
		{
			name: "document_markers",
			text: "---\nversion: 1\n...\n",
			want: "{version: 1}",
		},
		{
			name: "keys_are_strings_as_written",
			text: "1: a\ntrue: b\nnull: c\n1.10: d\n0777: e\n~: f\n\"quoted key\": g\n",
			want: "{1: a, true: b, null: c, 1.10: d, 0777: e, ~: f, quoted key: g}",
		},
		{
			name: "scalars_are_text_as_written",
			text: "a: 1.10\nb: 0777\nc: yes\nd: 2026-12-30\ne: ~\nf:\ng: 0x1F\n",
			want: "{a: 1.10, b: 0777, c: yes, d: 2026-12-30, e: ~, f: , g: 0x1F}",
		},
		{
			name: "utf8_text_and_byte_order_mark",
			text: "\xef\xbb\xbfname: Zürich\n",
			want: "{name: Zürich}",
		},
		{
			name: "windows_line_ends",
			text: "version: 1\r\nproject: app\r\n",
			want: "{version: 1, project: app}",
		},
		{
			name: "quoted_merge_key_is_an_ordinary_key",
			text: "a: {\"<<\": b}\n",
			want: "{a: {<<: b}}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if len(diags) != 0 {
				t.Fatalf("diagnostics: got %v, want none", diags)
			}
			if root == nil {
				t.Fatalf("document: got nil, want a map")
			}
			if got := dump(root); got != tt.want {
				t.Errorf("document:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Spec: CFG-005
func TestParse_Positions(t *testing.T) {
	text := "version: 1\nservices:\n  web:\n    command: [bin/web, \"--port\"]\n"
	root, diags := Parse(testFile, []byte(text))
	if root == nil || len(diags) != 0 {
		t.Fatalf("Parse: got document %v and diagnostics %v, want a document and no diagnostics", root, diags)
	}
	command := lookup(t, root, "services", "web", "command")
	web, _ := lookup(t, root, "services").Entry("web")
	tests := []struct {
		name string
		got  Position
		want Position
	}{
		{name: "top_level_map", got: root.Pos, want: Position{Line: 1, Column: 1}},
		{name: "key", got: web.KeyPos, want: Position{Line: 3, Column: 3}},
		{name: "scalar", got: lookup(t, root, "version").Pos, want: Position{Line: 1, Column: 10}},
		{name: "list", got: command.Pos, want: Position{Line: 4, Column: 14}},
		{name: "item", got: command.Items[1].Pos, want: Position{Line: 4, Column: 24}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("position: got %+v, want %+v", tt.got, tt.want)
			}
		})
	}
}

// Spec: CFG-005
func TestParse_OutsideTheSubset(t *testing.T) {
	tests := []struct {
		name string
		text string
		// The first diagnostic.
		code     string
		line     int
		column   int
		path     string
		contains []string
		// stops is true when the problem leaves no document.
		stops bool
		// count is the number of diagnostics.
		count int
	}{
		{
			name: "duplicate_key_names_both_lines",
			text: "version: 1\nproject: app\nimage: a\nservers: {}\nservices: {}\ntasks: {}\nhooks: {}\ndeploy: {}\nproject: other\n",
			code: codeDuplicateKey, line: 9, column: 1, path: "project",
			contains: []string{`"project"`, "line 2", "line 9"}, count: 1,
		},
		{
			name: "duplicate_key_in_a_nested_map",
			text: "services:\n  web:\n    port: 80\n    port: 81\n",
			code: codeDuplicateKey, line: 4, column: 5, path: "services.web.port",
			contains: []string{"line 3", "line 4"}, count: 1,
		},
		{
			name: "duplicate_key_in_a_flow_map",
			text: "a: {b: 1, b: 2}\n",
			code: codeDuplicateKey, line: 1, column: 11, path: "a.b", count: 1,
		},
		{
			name: "duplicate_key_written_in_two_styles",
			text: "a: 1\n\"a\": 2\n",
			code: codeDuplicateKey, line: 2, column: 1, path: "a", count: 1,
		},
		{
			name: "binary_tag",
			text: "version: 1\nproject: app\ndata: !!binary aGVsbG8=\n",
			code: codeTag, line: 3, column: 7, path: "data", contains: []string{"!!binary"}, count: 1,
		},
		{
			name: "string_tag",
			text: "version: !!str 1\n",
			code: codeTag, line: 1, column: 10, path: "version", contains: []string{"!!str"}, count: 1,
		},
		{
			name: "application_tag",
			text: "a:\n  b: !secret name\n",
			code: codeTag, line: 2, column: 6, path: "a.b", contains: []string{"!secret"}, count: 1,
		},
		{
			name: "non_specific_tag",
			text: "a: ! 2\n",
			code: codeTag, line: 1, column: 4, path: "a", count: 1,
		},
		{
			name: "verbatim_tag",
			text: "a: !<tag:yaml.org,2002:str> x\n",
			code: codeTag, line: 1, column: 4, path: "a", count: 1,
		},
		{
			name: "tag_on_a_map_and_on_a_list_item",
			text: "a: !!map {b: c}\nd: [!!int 1]\n",
			code: codeTag, line: 1, column: 4, path: "a", count: 2,
		},
		{
			name: "tag_on_a_key",
			text: "!!str a: 1\n",
			code: codeTag, line: 1, column: 1, path: "a", count: 1,
		},
		{
			name: "tag_on_the_top_level_map",
			text: "--- !!map\na: 1\n",
			code: codeTag, line: 1, column: 5, count: 1,
		},
		{
			name: "second_document",
			text: "version: 1\nproject: app\n---\nversion: 1\n",
			code: codeSecondDocument, line: 3, column: 1, stops: true, count: 1,
		},
		{
			name: "second_document_after_an_end_marker",
			text: "version: 1\n...\nproject: app\n",
			code: codeSecondDocument, line: 3, column: 1, stops: true, count: 1,
		},
		{name: "empty_file", text: "", code: codeNoDocument, stops: true, count: 1},
		{name: "white_space_only", text: " \n\n", code: codeNoDocument, stops: true, count: 1},
		{name: "comments_only", text: "# nothing\n", code: codeNoDocument, stops: true, count: 1},
		{name: "empty_document", text: "---\n", code: codeTopLevel, line: 2, column: 1, stops: true, count: 1},
		{name: "top_level_list", text: "- a\n- b\n", code: codeTopLevel, line: 1, column: 1, stops: true, count: 1},
		{name: "top_level_scalar", text: "\nstarshift\n", code: codeTopLevel, line: 2, column: 1, stops: true, count: 1},
		{
			name: "map_as_key",
			text: "a: 1\n? {b: c}\n: 2\n",
			code: codeKey, line: 2, column: 3, contains: []string{"map or a list"}, count: 1,
		},
		{
			name: "list_as_key",
			text: "a:\n  ? [b, c]\n  : 2\n",
			code: codeKey, line: 2, column: 5, path: "a", contains: []string{"map or a list"}, count: 1,
		},
		{
			name: "yaml_directive",
			text: "%YAML 1.2\n---\nversion: 1\n",
			code: codeDirective, line: 1, column: 1, stops: true, count: 1,
		},
		{
			name: "yaml_directive_of_version_1_1",
			text: "%YAML 1.1\n---\nversion: 1\n",
			code: codeDirective, line: 1, column: 1, stops: true, count: 1,
		},
		{
			name: "tag_directive_after_comments",
			text: "# a comment\n\n%TAG !e! tag:example.com,2000:\n---\nversion: 1\n",
			code: codeDirective, line: 3, column: 1, stops: true, count: 1,
		},
		{
			name: "directive_after_a_byte_order_mark",
			text: "\xef\xbb\xbf%YAML 1.2\n---\nversion: 1\n",
			code: codeDirective, line: 1, column: 1, stops: true, count: 1,
		},
		{
			name: "invalid_utf8",
			text: "version: 1\nproject: \xc3\x28\n",
			code: codeEncoding, line: 2, column: 10, contains: []string{"UTF-8"}, stops: true, count: 1,
		},
		{
			name: "utf16",
			text: "\xff\xfev\x00:\x00 \x001\x00",
			code: codeEncoding, line: 1, column: 1, contains: []string{"UTF-8"}, stops: true, count: 1,
		},
		{
			name: "syntax_error",
			text: "version: 1\ncommand: [a, b\n",
			code: codeSyntax, line: 3, column: 1, contains: []string{"YAML syntax error"}, stops: true, count: 1,
		},
		{
			name: "tab_as_indentation",
			text: "a:\n\tb: 1\n",
			code: codeSyntax, line: 2, column: 1, stops: true, count: 1,
		},
		{
			name: "a_docker_compose_merge_of_two_documents_is_no_configuration",
			text: "services: {}\n---\nservices: {}\n",
			code: codeSecondDocument, line: 2, column: 1, stops: true, count: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if len(diags) != tt.count {
				t.Fatalf("diagnostics: got %d (%v), want %d", len(diags), diags, tt.count)
			}
			if got := root == nil; got != tt.stops {
				t.Errorf("document is nil: got %t, want %t", got, tt.stops)
			}
			d := diags[0]
			if d.Severity != SeverityError || d.File != testFile {
				t.Errorf("severity and file: got %v and %q, want error and %q", d.Severity, d.File, testFile)
			}
			if d.Code != tt.code {
				t.Errorf("code: got %q, want %q", d.Code, tt.code)
			}
			if d.Line != tt.line || d.Column != tt.column {
				t.Errorf("position: got %d:%d, want %d:%d", d.Line, d.Column, tt.line, tt.column)
			}
			if d.Path != tt.path {
				t.Errorf("key path: got %q, want %q", d.Path, tt.path)
			}
			for _, part := range tt.contains {
				if !strings.Contains(d.Message, part) {
					t.Errorf("message: got %q, want it to contain %q", d.Message, part)
				}
			}
		})
	}
}

// Spec: CFG-005
func TestParse_ProblemsAreCollected(t *testing.T) {
	text := "version: 1\nversion: 2\nimage: !!str app\nservices:\n  web:\n    port: 80\n    port: 81\n? [a]\n: b\n"
	root, diags := Parse(testFile, []byte(text))
	if root == nil {
		t.Fatalf("document: got nil, want a map")
	}
	want := []struct {
		code string
		line int
	}{
		{codeDuplicateKey, 2},
		{codeTag, 3},
		{codeDuplicateKey, 7},
		{codeKey, 8},
	}
	if len(diags) != len(want) {
		t.Fatalf("diagnostics: got %d (%v), want %d", len(diags), diags, len(want))
	}
	for i, w := range want {
		if diags[i].Code != w.code || diags[i].Line != w.line {
			t.Errorf("diagnostic %d: got %s on line %d, want %s on line %d", i, diags[i].Code, diags[i].Line, w.code, w.line)
		}
	}
	// A duplicate key keeps its first entry, and a tag is ignored.
	if got, want := dump(root), "{version: 1, image: app, services: {web: {port: 80}}}"; got != want {
		t.Errorf("document:\n got %s\nwant %s", got, want)
	}
}

// Spec: CFG-009
func TestParse_AliasesAndMergeKeys(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "alias_to_a_scalar_a_map_and_a_list",
			text: "s: &s text\nm: &m {a: 1}\nl: &l [1, 2]\nuse: [*s, *m, *l]\n",
			want: "{s: text, m: {a: 1}, l: [1, 2], use: [text, {a: 1}, [1, 2]]}",
		},
		{
			name: "example_of_the_specification",
			text: "x-worker: &worker\n" +
				"  command: [\"bin/worker\"]\n" +
				"  environment: {QUEUE: default}\n" +
				"services:\n" +
				"  mailer:\n" +
				"    <<: *worker\n" +
				"    environment: {QUEUE: mail}\n",
			want: `{x-worker: {command: ["bin/worker"], environment: {QUEUE: default}}, ` +
				`services: {mailer: {environment: {QUEUE: mail}, command: ["bin/worker"]}}}`,
		},
		{
			name: "a_written_key_takes_precedence_whatever_the_order",
			text: "a: &a {k: merged, other: 1}\nb:\n  k: written\n  <<: *a\n",
			want: "{a: {k: merged, other: 1}, b: {k: written, other: 1}}",
		},
		{
			name: "an_earlier_entry_of_a_list_takes_precedence",
			text: "a: &a {k: first, x: 1}\nb: &b {k: second, y: 2}\nc:\n  <<: [*a, *b]\n",
			want: "{a: {k: first, x: 1}, b: {k: second, y: 2}, c: {k: first, x: 1, y: 2}}",
		},
		{
			name: "the_merge_is_not_recursive",
			text: "a: &a {m: {x: 1, y: 2}}\nb:\n  <<: *a\n  m: {x: 9}\n",
			want: "{a: {m: {x: 1, y: 2}}, b: {m: {x: 9}}}",
		},
		{
			name: "a_merged_map_has_its_own_merge_expanded",
			text: "a: &a {x: 1}\nb: &b\n  <<: *a\n  y: 2\nc:\n  <<: *b\n",
			want: "{a: {x: 1}, b: {y: 2, x: 1}, c: {y: 2, x: 1}}",
		},
		{
			name: "an_empty_list_merges_nothing",
			text: "a:\n  <<: []\n  x: 1\n",
			want: "{a: {x: 1}}",
		},
		{
			name: "alias_to_an_anchor_on_a_key",
			text: "&k name: 1\nuse: *k\n",
			want: "{name: 1, use: name}",
		},
		{
			name: "a_later_anchor_of_the_same_name_replaces_the_earlier_one",
			text: "a: &x 1\nb: &x 2\nc: *x\n",
			want: "{a: 1, b: 2, c: 2}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if len(diags) != 0 || root == nil {
				t.Fatalf("Parse: got document %v and diagnostics %v, want a document and no diagnostics", root, diags)
			}
			if got := dump(root); got != tt.want {
				t.Errorf("document:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Spec: CFG-009
func TestParse_OriginOfExpandedValues(t *testing.T) {
	text := "base: &base\n  interval: 30\nweb:\n  health: *base\nworker:\n  <<: *base\n"
	root, diags := Parse(testFile, []byte(text))
	if len(diags) != 0 || root == nil {
		t.Fatalf("Parse: got document %v and diagnostics %v, want a document and no diagnostics", root, diags)
	}
	health := lookup(t, root, "web", "health")
	merged, _ := lookup(t, root, "worker").Entry("interval")
	written, _ := lookup(t, root, "base").Entry("interval")
	tests := []struct {
		name string
		got  Position
		want Position
	}{
		{name: "alias_position", got: health.Pos, want: Position{Line: 4, Column: 11}},
		{name: "anchor_position", got: health.Anchor, want: Position{Line: 1, Column: 7}},
		{name: "content_keeps_the_position_of_the_anchored_value", got: lookup(t, root, "web", "health", "interval").Pos, want: Position{Line: 2, Column: 13}},
		{name: "merged_entry_names_the_alias", got: merged.Merge, want: Position{Line: 6, Column: 7}},
		{name: "merged_entry_names_the_anchor", got: merged.Anchor, want: Position{Line: 1, Column: 7}},
		{name: "merged_entry_keeps_the_position_of_its_key", got: merged.KeyPos, want: Position{Line: 2, Column: 3}},
		{name: "written_entry_has_no_alias", got: written.Merge, want: Position{}},
		{name: "written_entry_has_no_anchor", got: written.Anchor, want: Position{}},
		{name: "written_value_has_no_anchor", got: lookup(t, root, "base", "interval").Anchor, want: Position{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("position: got %+v, want %+v", tt.got, tt.want)
			}
		})
	}
}

// Spec: CFG-009
func TestParse_AliasAndMergeKeyErrors(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		code   string
		line   int
		column int
		path   string
		stops  bool
	}{
		{
			name: "merge_key_with_an_undefined_anchor",
			text: "services:\n  web:\n    <<: *missing\n",
			code: codeSyntax, line: 3, column: 9, stops: true,
		},
		{
			name: "alias_before_its_anchor",
			text: "a: *later\nb: &later 1\n",
			code: codeSyntax, line: 1, column: 4, stops: true,
		},
		{
			name: "alias_inside_its_own_anchor",
			text: "a: &a\n  b:\n    - *a\n",
			code: codeAlias, line: 3, column: 7, path: "a.b[0]", stops: true,
		},
		{
			name: "alias_as_key",
			text: "a: &a name\n*a : 1\n",
			code: codeKey, line: 2, column: 1,
		},
		{
			name: "merge_key_with_a_scalar",
			text: "a:\n  <<: text\n",
			code: codeMergeKey, line: 2, column: 7, path: "a.<<",
		},
		{
			name: "merge_key_with_a_map",
			text: "a:\n  <<: {b: c}\n",
			code: codeMergeKey, line: 2, column: 7, path: "a.<<",
		},
		{
			name: "merge_key_with_an_alias_to_a_list",
			text: "l: &l [1]\na:\n  <<: *l\n",
			code: codeMergeKey, line: 3, column: 7, path: "a.<<",
		},
		{
			name: "merge_key_with_a_list_that_holds_a_map",
			text: "m: &m {x: 1}\na:\n  <<: [*m, {y: 2}]\n",
			code: codeMergeKey, line: 3, column: 12, path: "a.<<",
		},
		{
			name: "two_merge_keys_in_a_map",
			text: "m: &m {x: 1}\na:\n  <<: *m\n  <<: *m\n",
			code: codeMergeKey, line: 4, column: 3, path: "a.<<",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if len(diags) != 1 {
				t.Fatalf("diagnostics: got %d (%v), want 1", len(diags), diags)
			}
			if got := root == nil; got != tt.stops {
				t.Errorf("document is nil: got %t, want %t", got, tt.stops)
			}
			d := diags[0]
			if d.Code != tt.code {
				t.Errorf("code: got %q, want %q", d.Code, tt.code)
			}
			if d.Line != tt.line || d.Column != tt.column {
				t.Errorf("position: got %d:%d, want %d:%d", d.Line, d.Column, tt.line, tt.column)
			}
			if d.Path != tt.path {
				t.Errorf("key path: got %q, want %q", d.Path, tt.path)
			}
		})
	}
}

// padded returns a valid document of exactly size bytes.
func padded(size int) string {
	head := "version: 1\nproject: app\n#"
	return head + strings.Repeat("x", size-len(head)-1) + "\n"
}

// nestedFlow returns a map that holds lists nested in flow style, so that
// the document has the given number of levels.
func nestedFlow(levels int) string {
	return "a: " + strings.Repeat("[", levels-1) + strings.Repeat("]", levels-1) + "\n"
}

// nestedBlock returns a map that holds lists nested in block style, one
// list on each line from line 2, so that the document has the given number
// of levels.
func nestedBlock(levels int) string {
	var b strings.Builder
	b.WriteString("a:\n")
	for i := 1; i < levels; i++ {
		b.WriteString(strings.Repeat("  ", i) + "-\n")
	}
	b.WriteString(strings.Repeat("  ", levels) + "x\n")
	return b.String()
}

// nestedMixed returns maps and lists that alternate without added
// indentation for the lists. Each pair adds two levels to the two of the
// top-level map and the innermost list.
func nestedMixed(pairs int) string {
	var b strings.Builder
	b.WriteString("k:\n")
	for i := range pairs {
		b.WriteString(strings.Repeat("  ", i) + "- k:\n")
	}
	b.WriteString(strings.Repeat("  ", pairs) + "- x\n")
	return b.String()
}

// aliasAtDepth returns a document in which an alias to a value that spans
// four levels stands inside the given number of lists.
func aliasAtDepth(lists int) string {
	return "x: &x [[[[x]]]]\ny: " + strings.Repeat("[", lists) + "*x" + strings.Repeat("]", lists) + "\n"
}

// mergeAtDepth returns a document in which a map inside the given number
// of lists merges a map whose values span three levels.
func mergeAtDepth(lists int) string {
	return "x: &x {k: [[[x]]]}\ny: " + strings.Repeat("[", lists) + "{<<: *x}" + strings.Repeat("]", lists) + "\n"
}

// withAnchors returns a document with the given number of anchors, one on
// each line.
func withAnchors(count int) string {
	var b strings.Builder
	for i := range count {
		fmt.Fprintf(&b, "k%d: &a%d v\n", i, i)
	}
	return b.String()
}

// withAliases returns a document with one anchor on line 1 and the given
// number of alias references, one on each line from line 2.
func withAliases(count int) string {
	var b strings.Builder
	b.WriteString("k: &a v\n")
	for i := range count {
		fmt.Fprintf(&b, "k%d: *a\n", i)
	}
	return b.String()
}

// withValues returns a document that has exactly the given number of
// values after expansion: the top-level map, one anchored list with its
// items, eight aliases to that list on the lines 2 to 9, and single
// scalars for the rest.
func withValues(count int) string {
	const items = 11110
	var b strings.Builder
	b.WriteString("l: &l [" + strings.TrimSuffix(strings.Repeat("x,", items), ",") + "]\n")
	for i := range 8 {
		fmt.Fprintf(&b, "a%d: *l\n", i)
	}
	for i := range count - 1 - 9*(items+1) {
		fmt.Fprintf(&b, "s%d: x\n", i)
	}
	return b.String()
}

// aliasBomb returns ten anchors that each refer ten times to the previous
// one. Its expansion would hold more than ten thousand million values.
func aliasBomb() string {
	var b strings.Builder
	b.WriteString("a0: &a0 [x, x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i <= 10; i++ {
		ref := fmt.Sprintf("*a%d", i-1)
		fmt.Fprintf(&b, "a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(ref+", ", 10), ", "))
	}
	return b.String()
}

// mergeBomb returns a map with the given number of entries, one on each
// line from line 2, that the given number of maps merge, each with its
// merge key on a line of its own.
func mergeBomb(entries, maps int) string {
	var b strings.Builder
	b.WriteString("base: &base\n")
	for i := range entries {
		fmt.Fprintf(&b, "  k%d: v\n", i)
	}
	for i := range maps {
		fmt.Fprintf(&b, "m%d:\n  <<: *base\n", i)
	}
	return b.String()
}

// Spec: CFG-006
func TestParse_Limits(t *testing.T) {
	tests := []struct {
		name string
		text string
		// code is empty when the text is within the limits.
		code     string
		line     int
		contains string
	}{
		{name: "size_of_2_MiB", text: padded(2 << 20), code: codeLimitSize, contains: "1 MiB"},
		{name: "size_of_1_MiB_and_one_byte", text: padded(1<<20 + 1), code: codeLimitSize, contains: "1 MiB"},
		{name: "size_of_exactly_1_MiB", text: padded(1 << 20)},

		{name: "flow_lists_to_level_32", text: nestedFlow(32)},
		{name: "flow_lists_to_level_33", text: nestedFlow(33), code: codeLimitDepth, line: 1, contains: "32 levels"},
		{name: "flow_lists_far_beyond_the_limit", text: nestedFlow(5000), code: codeLimitDepth, line: 1, contains: "32 levels"},
		{name: "block_lists_to_level_32", text: nestedBlock(32)},
		{name: "block_lists_to_level_33", text: nestedBlock(33), code: codeLimitDepth, line: 33, contains: "32 levels"},
		{name: "list_nested_33_levels_deep", text: nestedBlock(34), code: codeLimitDepth, line: 33, contains: "32 levels"},
		{name: "maps_and_lists_to_level_32", text: nestedMixed(15)},
		{name: "maps_and_lists_to_level_34", text: nestedMixed(16), code: codeLimitDepth, line: 17, contains: "32 levels"},
		{name: "alias_that_reaches_level_32", text: aliasAtDepth(27)},
		{name: "alias_that_reaches_level_33", text: aliasAtDepth(28), code: codeLimitDepth, line: 2, contains: "32 levels"},
		{name: "merge_that_reaches_level_32", text: mergeAtDepth(27)},
		{name: "merge_that_reaches_level_33", text: mergeAtDepth(28), code: codeLimitDepth, line: 2, contains: "32 levels"},

		{name: "100_anchors", text: withAnchors(100)},
		{name: "101_anchors", text: withAnchors(101), code: codeLimitAnchors, line: 101, contains: "limit of 100"},

		{name: "1000_aliases", text: withAliases(1000)},
		{name: "1001_aliases", text: withAliases(1001), code: codeLimitAliases, line: 1002, contains: "limit of 1,000"},
		{
			name: "aliases_of_merge_keys_count",
			text: "m: &a {x: 1}\n" + strings.TrimPrefix(withAliases(999), "k: &a v\n") + "last:\n  <<: [*a, *a]\n",
			code: codeLimitAliases, line: 1002, contains: "limit of 1,000",
		},

		{name: "100000_values", text: withValues(100000)},
		{name: "100001_values", text: withValues(100001), code: codeLimitValues, line: 10, contains: "limit of 100,000"},
		{name: "alias_expansion_beyond_the_limit_on_values", text: aliasBomb(), code: codeLimitValues, line: 5, contains: "limit of 100,000"},
		{name: "merge_expansion_beyond_the_limit_on_values", text: mergeBomb(5000, 20), code: codeLimitValues, line: 5039, contains: "limit of 100,000"},
		{
			name: "values_of_entries_that_are_left_out_count",
			text: "l: &l [" + strings.TrimSuffix(strings.Repeat("x,", 11110), ",") + "]\n" + strings.Repeat("a: *l\n", 9),
			code: codeLimitValues, line: 10, contains: "limit of 100,000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if tt.code == "" {
				if len(diags) != 0 || root == nil {
					t.Fatalf("Parse: got document %t and diagnostics %v, want a document and no diagnostics", root != nil, diags)
				}
				values, depth := measure(root)
				if values > maxValues || depth > maxDepth {
					t.Errorf("document: got %d values and %d levels, want at most %d and %d", values, depth, maxValues, maxDepth)
				}
				return
			}
			// No part of the file is used, and the limit is the only problem
			// that is reported.
			if root != nil {
				t.Errorf("document: got one, want nil")
			}
			if len(diags) != 1 {
				t.Fatalf("diagnostics: got %d (%v), want 1", len(diags), diags)
			}
			d := diags[0]
			if d.Code != tt.code || d.Severity != SeverityError {
				t.Errorf("code and severity: got %q and %v, want %q and error", d.Code, d.Severity, tt.code)
			}
			if d.Line != tt.line {
				t.Errorf("line: got %d, want %d", d.Line, tt.line)
			}
			if !strings.Contains(d.Message, tt.contains) {
				t.Errorf("message: got %q, want it to contain %q", d.Message, tt.contains)
			}
		})
	}
}

// Spec: CFG-006
func TestParse_CountsExpandedValues(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantValues int
		wantDepth  int
	}{
		{name: "keys_are_no_values", text: "a: 1\nb: {c: 2}\n", wantValues: 4, wantDepth: 2},
		{name: "alias_counts_what_it_stands_for", text: "a: &a [1, 2]\nb: *a\n", wantValues: 7, wantDepth: 2},
		{name: "merged_entries_count", text: "a: &a {x: 1, y: [2]}\nb: {<<: *a}\n", wantValues: 9, wantDepth: 3},
		{name: "replaced_merged_entries_do_not_count", text: "a: &a {x: 1, y: [2]}\nb: {<<: *a, y: 3}\n", wantValues: 8, wantDepth: 3},
		{name: "full_document", text: withValues(100000), wantValues: 100000, wantDepth: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if len(diags) != 0 || root == nil {
				t.Fatalf("Parse: got document %t and diagnostics %v, want a document and no diagnostics", root != nil, diags)
			}
			values, depth := measure(root)
			if values != tt.wantValues || depth != tt.wantDepth {
				t.Errorf("walk of the document: got %d values and %d levels, want %d and %d", values, depth, tt.wantValues, tt.wantDepth)
			}
			if root.size != tt.wantValues || root.height != tt.wantDepth {
				t.Errorf("count of the loader: got %d values and %d levels, want %d and %d", root.size, root.height, tt.wantValues, tt.wantDepth)
			}
		})
	}
}

// processorTime returns the processor time that the process has used so
// far, in user mode and in the kernel.
func processorTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatalf("read the processor time of the process: got error %v, want none", err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// The bound is one of processor time, so that other work on the machine
// does not fail the test. Parsing runs on one thread: it needs at most the
// time that passed, and at most the processor time that the whole process
// used meanwhile, which also holds the work of the garbage collector on
// other threads. The smaller of the two is compared with the bound.
//
// Other work on the machine still adds processor time: on a loaded
// machine the processors run slower and share their caches, and the race
// detector multiplies the cost of every access. Each text is therefore
// parsed three times, each after a collection, so that no garbage of an
// earlier parse is collected on its account, and the least of the three
// measurements is compared with the bound. Other work only adds to a
// measurement, so the least one is the closest to the work of the
// parser, and a parser that needs more than the bound exceeds it in
// every attempt.
//
// Spec: CFG-006
func TestParse_EndsWithinOneSecond(t *testing.T) {
	const size = 1 << 20
	repeatedMerge := "a: &a {k: v}\nb:\n  <<: [" + strings.TrimSuffix(strings.Repeat("*a, ", 999), ", ") + "]\n"
	tests := []struct {
		name string
		text string
	}{
		{name: "alias_expansion", text: aliasBomb()},
		{name: "merge_expansion", text: mergeBomb(500, 250)},
		{name: "one_map_merged_999_times", text: repeatedMerge},
		{name: "open_flow_lists", text: strings.Repeat("[", size)},
		{name: "open_flow_maps", text: strings.Repeat("{a: ", size/4)},
		{name: "open_block_lists", text: strings.Repeat("- ", size/2)},
		{name: "size", text: padded(4 * size)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var needed, passed, used time.Duration
			for attempt := range 3 {
				runtime.GC()
				start, usedBefore := time.Now(), processorTime(t)
				Parse(testFile, []byte(tt.text))
				p, u := time.Since(start), processorTime(t)-usedBefore
				if attempt == 0 || min(p, u) < needed {
					needed, passed, used = min(p, u), p, u
				}
			}
			if needed > time.Second {
				t.Errorf("processor time: got at most %v in the least of 3 attempts (%v passed, the process used %v), want at most 1s", needed, passed, used)
			}
		})
	}
}

// Spec: CFG-034
func TestParse_OnlyTheFirstFatalProblemIsReported(t *testing.T) {
	tests := []struct {
		name string
		text string
		code string
		line int
	}{
		{
			name: "syntax_error_after_a_duplicate_key",
			text: "a: 1\na: 2\nb: 3\nc: 4\nd: 5\ne: 6\nf: 7\ng: [\n",
			code: codeSyntax, line: 9,
		},
		{
			name: "exceeded_limit_after_a_duplicate_key",
			text: "a: 1\na: 2\nb: " + strings.Repeat("[", 40) + strings.Repeat("]", 40) + "\n",
			code: codeLimitDepth, line: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, diags := Parse(testFile, []byte(tt.text))
			if root != nil || len(diags) != 1 {
				t.Fatalf("Parse: got document %t and %d diagnostics (%v), want no document and 1 diagnostic", root != nil, len(diags), diags)
			}
			if diags[0].Code != tt.code || diags[0].Line != tt.line {
				t.Errorf("diagnostic: got %s on line %d, want %s on line %d", diags[0].Code, diags[0].Line, tt.code, tt.line)
			}
		})
	}
}

// FuzzParse checks that Parse never panics, that it reports what it
// rejects, and that a document that it returns is within the limits.
func FuzzParse(f *testing.F) {
	seeds := []string{
		"",
		"version: 1\nproject: app\nservers:\n  web-1: {host: 192.0.2.10}\nservices:\n  web: {}\n",
		"x-worker: &worker\n  command: [\"bin/worker\"]\nservices:\n  mailer:\n    <<: *worker\n",
		"a: &a [*a]\n",
		"a: 1\na: 2\n",
		"a: !!binary aGVsbG8=\n",
		"%YAML 1.2\n---\na: 1\n",
		"a: 1\n---\nb: 2\n",
		"? [a, b]\n: c\n",
		"a: |\n  text\nb: >\n  text\n",
		"a: \xc3\x28\n",
		"\xff\xfea\x00",
		"a:\n\tb: 1\n",
		"<<: {a: 1}\n",
		"a: &a {b: 1}\nc: {<<: [*a, *a]}\n",
		nestedFlow(33),
		nestedBlock(8),
		nestedMixed(3),
		aliasAtDepth(28),
		mergeAtDepth(28),
		mergeBomb(3, 4),
		withAnchors(101),
		withAliases(20),
		aliasBomb(),
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		root, diags := Parse(testFile, data)
		if root == nil && !diags.HasErrors() {
			t.Fatalf("Parse: got no document and no error, want one of them")
		}
		if len(data) > maxSize && (root != nil || len(diags) != 1 || diags[0].Code != codeLimitSize) {
			t.Fatalf("text of %d bytes: got document %t and diagnostics %v, want only %s", len(data), root != nil, diags, codeLimitSize)
		}
		for i, d := range diags {
			if d.Severity != SeverityError || d.Code == "" || d.Message == "" || d.File != testFile || d.Line < 0 || d.Column < 0 {
				t.Fatalf("diagnostic %d: got %+v, want an error with code, message, file and position", i, d)
			}
			if i > 0 && (d.Line < diags[i-1].Line || d.Line == diags[i-1].Line && d.Column < diags[i-1].Column) {
				t.Fatalf("diagnostic %d: got line %d before line %d, want the order of the file", i, d.Line, diags[i-1].Line)
			}
		}
		if root == nil {
			return
		}
		if root.Kind != KindMap {
			t.Fatalf("top level: got kind %d, want a map", root.Kind)
		}
		values, depth := measure(root)
		if values > maxValues || depth > maxDepth {
			t.Fatalf("document: got %d values and %d levels, want at most %d and %d", values, depth, maxValues, maxDepth)
		}
		if values != root.size || depth != root.height {
			t.Fatalf("count of the loader: got %d values and %d levels, want %d and %d", root.size, root.height, values, depth)
		}
	})
}
