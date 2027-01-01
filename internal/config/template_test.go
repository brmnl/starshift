package config

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// rendered renders a template with the given variables.
func rendered(t *testing.T, text string, set map[string]string) (string, *Diagnostic) {
	t.Helper()
	output, _, problem, err := render(t.Context(), "starshift.yaml.tmpl", text, variables(set), renderTime)
	if err != nil {
		t.Fatalf("render %.200q: got error %v, want an output or a diagnostic", text, err)
	}
	return output, problem
}

// Spec: CFG-019, CFG-020
func TestRender(t *testing.T) {
	set := map[string]string{"REGION": "eu", "FEATURES": "search,export", "EMPTY": "", "MOTTO": `say "hi": now`}
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "plain_text", text: "a: 1\r\n# ä\n", want: "a: 1\r\n# ä\n"},
		{name: "empty_file", text: "", want: ""},
		{name: "definitions_alone", text: `{{ define "a" }}x{{ end }}`, want: ""},
		{
			name: "variables_and_a_loop",
			text: "REGION: {{ quote (env \"REGION\") }}\n{{- range $name := split \",\" (envOr \"FEATURES\" \"\") }}\nFEATURE_{{ upper $name }}: \"1\"\n{{- end }}\n",
			want: "REGION: \"eu\"\nFEATURE_SEARCH: \"1\"\nFEATURE_EXPORT: \"1\"\n",
		},
		{name: "literal_delimiter", text: `{{ "{{" }} x }}`, want: "{{ x }}"},
		{name: "actions", text: `{{/* c */}}{{ with $x := "a" }}{{ $x }}{{ else }}b{{ end }}{{ if and true (not false) }}c{{ else if true }}d{{ end }}{{ block "e" "f" }}{{ . }}{{ end }}{{ template "e" "g" }}`, want: "acfg"},
		{name: "break_and_continue", text: `{{ range list 1 2 3 4 }}{{ if eq . 2 }}{{ continue }}{{ end }}{{ if eq . 4 }}{{ break }}{{ end }}{{ . }}{{ end }}`, want: "13"},
		{name: "env_or", text: `{{ envOr "MISSING" "eu" }}|{{ envOr "EMPTY" "eu" }}|{{ envOr "REGION" "us" }}`, want: "eu||eu"},
		{name: "has_env", text: `{{ hasEnv "MISSING" }} {{ hasEnv "EMPTY" }}`, want: "false true"},
		{name: "default", text: `{{ default "x" "" }}{{ default "x" "y" }}{{ default "x" (list) }}{{ default "x" 0 }}{{ default "x" false }}`, want: "xyx0false"},
		{name: "required", text: `{{ required "no" "y" }}{{ required "no" 0 }}`, want: "y0"},
		{name: "case_and_space", text: `{{ lower "ÄB" }}{{ upper "äb" }}{{ trim " \ta " }}`, want: "äbÄBa"},
		{name: "prefix_and_suffix", text: `{{ trimPrefix "v" "v1" }}{{ trimPrefix "x" "v1" }}{{ trimSuffix ".a" "b.a" }} {{ hasPrefix "a" "ab" }} {{ hasSuffix "a" "ab" }} {{ contains "b" "abc" }}`, want: "1v1b true false true"},
		{name: "replace", text: `{{ replace "a" "b" "aXa" }}`, want: "bXb"},
		{name: "split_and_join", text: `{{ join "-" (split "," "a,,b") }} {{ len (split "," "") }} {{ join "," (list 1 true "a") }}`, want: "a--b 0 1,true,a"},
		{name: "quote", text: `{{ quote (env "MOTTO") }}`, want: `"say \"hi\": now"`},
		{name: "to_json", text: `{{ toJson (list "a\n<" 1 1.5 true (list)) }}`, want: `["a\n<",1,1.5,true,[]]`},
		{name: "first_and_last", text: `{{ first (list 1 2) }}{{ last (list 1 2) }}`, want: "12"},
		{name: "has", text: `{{ has "a" (list "b" "a") }} {{ has "1" (list 1) }} {{ has (list 1) (list (list 1)) }}`, want: "true false true"},
		{name: "uniq_and_sort", text: `{{ toJson (uniq (list "b" "a" "b" (list) (list))) }}{{ toJson (sort (list "b" "a" "B")) }}`, want: `["b","a",[]]["B","a","b"]`},
		{name: "built_in_functions", text: `{{ printf "%05d %s %% %q" 7 "a" "b" }} {{ index (list "a" "b") 1 }} {{ len "abc" }} {{ or "" "x" }} {{ ne 1 2 }}{{ lt 1 2 }}{{ le 1 2 }}{{ gt 1 2 }}{{ ge 1 2 }}`, want: `00007 a % "b" b 3 x truetruetruefalsefalse`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, problem := rendered(t, tt.text, set)
			if problem != nil {
				t.Fatalf("render: got the error %v, want an output", problem)
			}
			if got != tt.want {
				t.Errorf("output:\n got %q\nwant %q", got, tt.want)
			}
			if again, _ := rendered(t, tt.text, set); again != got {
				t.Errorf("output of a second run: got %q, want %q again", again, got)
			}
		})
	}
}

// Spec: CFG-020, CFG-022
func TestRender_Errors(t *testing.T) {
	set := map[string]string{"BINARY": "a\xff", "API_TOKEN": "tok-9f3a71c2"} //nolint:gosec // This is a made-up value that the test looks for.
	type want struct {
		line, column int
		message      string
	}
	tests := []struct {
		name string
		text string
		want want
	}{
		{name: "variable_that_is_not_set", text: "a: 1\nb: {{ env \"REGION\" }}\n", want: want{2, 7, "the variable REGION is not set"}},
		{name: "variable_that_is_no_text", text: `{{ envOr "BINARY" "" }}`, want: want{1, 4, "the value of the variable BINARY is not valid UTF-8"}},
		{name: "required", text: strings.Repeat("\n", 6) + `{{ required "set it" "" }}`, want: want{7, 4, "set it"}},
		{name: "unclosed_condition", text: strings.Repeat("\n", 11) + "{{ if true }}\na\n", want: want{14, 0, "unexpected EOF"}},
		{name: "unclosed_action", text: "a\n{{ env\n", want: want{3, 0, "unclosed action started at line 2"}},
		{name: "first_of_an_empty_list", text: `{{ first (list) }}`, want: want{1, 4, "the list is empty"}},
		{name: "last_of_an_empty_list", text: `{{ last (list) }}`, want: want{1, 4, "the list is empty"}},
		{name: "sort_of_numbers", text: `{{ sort (list 1) }}`, want: want{1, 4, "sort takes a list of strings"}},
		{name: "join_of_lists", text: `{{ join "," (list (list)) }}`, want: want{1, 4, "join takes a list"}},
		{name: "address_of_a_list", text: `{{ printf "%[1]p" (list) }}`, want: want{1, 4, "does not take the verb %p"}},
		{name: "index_out_of_range", text: `{{ index (list) 3 }}`, want: want{1, 4, "index out of range"}},
		{name: "wrong_type", text: `{{ upper 1 }}`, want: want{1, 10, "expected string"}},
		{name: "template_that_is_not_defined", text: `{{ template "x" }}`, want: want{1, 13, `"x" not defined`}},
	}
	for _, name := range []string{"exec", "call", "html", "js", "urlquery", "print", "println", "slice", "now", "readFile", enterFunction, leaveFunction} {
		tests = append(tests, struct {
			name string
			text string
			want want
		}{name: "function_" + name, text: "a\n{{ if false }}{{ " + name + " \"id\" }}{{ end }}", want: want{2, 0, `function "` + name + `" not defined`}})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, problem := rendered(t, tt.text, set)
			if problem == nil {
				t.Fatalf("render: got an output, want an error")
			}
			if problem.File != "starshift.yaml.tmpl" || problem.Line != tt.want.line || problem.Column != tt.want.column || !strings.Contains(problem.Message, tt.want.message) || problem.Code != codeTemplate {
				t.Errorf("diagnostic: got %q with the code %s, want %d:%d and %q", problem, problem.Code, tt.want.line, tt.want.column, tt.want.message)
			}
		})
	}
}

// Spec: CFG-021
func TestRender_Limits(t *testing.T) {
	const levels = 120000
	// loop never ends: each of the nested loops runs through a long list.
	loop := `{{ $l := split "," (replace "x" "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx," (replace "x" "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" "xxxxxxxx")) }}` +
		strings.Repeat("{{ range $l }}", 20) + strings.Repeat("{{ end }}", 20)
	tests := []struct {
		name string
		text string
		code string
		want string
	}{
		{name: "template_that_calls_itself", text: "a\n{{ define \"a\" }}{{ template \"a\" }}{{ end }}{{ template \"a\" }}", code: codeLimitRenderDepth, want: "starshift.yaml.tmpl:2"},
		{name: "template_with_deep_blocks_that_calls_itself", text: `{{ define "a" }}` + strings.Repeat("{{ if true }}", 5000) + `{{ template "a" }}` + strings.Repeat("{{ end }}", 5000) + `{{ end }}{{ template "a" }}`, code: codeLimitRenderDepth},
		{name: "deep_blocks", text: strings.Repeat("{{if 1}}", levels/2) + strings.Repeat("{{end}}", levels/2), code: codeLimitRenderDepth, want: "10,000 levels"},
		{name: "deep_blocks_without_an_end", text: strings.Repeat("{{if 1}}", levels), code: codeTemplate},
		{name: "deep_alternatives", text: "{{if 0}}" + strings.Repeat("{{else if 0}}", levels/2) + "{{end}}", code: codeLimitRenderDepth},
		{name: "deep_definitions", text: strings.Repeat(`{{block "a" 1}}`, levels/2), code: codeTemplate},
		{name: "deep_parentheses", text: "{{" + strings.Repeat("(", 9000) + "1" + strings.Repeat(")", 9000) + "}}"},
		{name: "loop_without_output", text: loop, code: codeLimitRenderTime, want: "the limit of"},
		{name: "output_of_3_mib", text: `{{ range split "," (printf "%0192d" 0 | replace "0" "a,") }}{{ printf "%016384d" 0 }}{{ end }}`, code: codeLimitSize, want: "the limit of 1 MiB"},
		{name: "output_in_one_piece", text: `{{ printf "%01048577d" 0 }}`, code: codeLimitSize},
		{name: "output_of_1_mib", text: `{{ printf "%01048576d" 0 }}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limit := time.Minute
			if tt.code == codeLimitRenderTime {
				limit = 50 * time.Millisecond
			}
			_, _, problem, err := render(t.Context(), "starshift.yaml.tmpl", tt.text, nil, limit)
			if err != nil {
				t.Fatalf("render: got error %v, want none", err)
			}
			if tt.code == "" {
				if problem != nil {
					t.Errorf("render: got %v, want an output", problem)
				}
				return
			}
			if problem == nil || problem.Code != tt.code || !strings.Contains(problem.String(), tt.want) {
				t.Errorf("render: got %v, want the code %s and %q", problem, tt.code, tt.want)
			}
		})
	}
	if renderTime != 5*time.Second {
		t.Errorf("limit on the time: got %s, want 5s", renderTime)
	}
}

// A rendering that was given up looks up no further variable.
//
// Spec: CFG-021
func TestRender_IsGivenUp(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	lookups := 0
	lookup := func(string) (string, bool) {
		lookups++
		cancel()
		return "a,b", true
	}
	text := `{{ range split "," (env "A") }}{{ range split "," (env "B") }}{{ end }}{{ end }}`
	r := &rendering{lookup: lookup}
	r.end(errors.New("given up"))
	if err := r.run(text); err == nil || lookups != 0 {
		t.Errorf("run after the end: got error %v and %d lookups, want an error and none", err, lookups)
	}
	if _, err := r.Write([]byte("a")); err == nil {
		t.Errorf("Write after the end: got no error, want one")
	}
	cancel()
	if _, _, _, err := render(ctx, "a", strings.Repeat(text, 1000), lookup, renderTime); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("render with a context that ended: got error %v, want its error or none", err)
	}
}

// Every string that quote writes is read back from YAML as it is.
//
// Spec: CFG-020, SEC-032
func FuzzQuote(f *testing.F) {
	for _, seed := range []string{"", `say "hi": now`, "a\nb\r\n\tc", `\`, "\x00\x1f\x7f\u0085\u00a0\u2028\ufeff\uffff", "😀", "- a: {b}", "'#"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		text = strings.ToValidUTF8(text, "?")
		root, diags := Parse(testFile, []byte("a: "+quoteJSON(text)+"\nb: "+"["+quoteJSON(text)+"]"))
		if root == nil || len(diags) > 0 {
			t.Fatalf("parse %s: got %v, want a document", quoteJSON(text), diags)
		}
		a, _ := root.Entry("a")
		b, _ := root.Entry("b")
		if a.Value.Text != text || b.Value.Items[0].Text != text {
			t.Errorf("text read back from %s: got %q and %q, want %q", quoteJSON(text), a.Value.Text, b.Value.Items[0].Text, text)
		}
	})
}

// Whatever a template holds, the rendering ends, and it gives an output
// within the limit or one diagnostic about the template.
//
// Spec: CFG-021, CFG-022, SEC-032
func FuzzRender(f *testing.F) {
	for _, seed := range []string{
		"a: 1", `{{ env "A" }}`, `{{ if`, `{{ define "a" }}{{ template "a" }}{{ end }}{{ template "a" }}`, `{{ range list 1 2 }}{{ . }}{{ end }}`,
		`{{ toJson (uniq (split "," (envOr "B" "x,x"))) }}`, `{{ block "a" . }}{{ end }}`, `{{ printf "%[2]*[1]d" 2 3 }}`, `{{ (index (list 1) 0) | printf "%v" }}`,
		`{{ $x := 1 }}{{ $x = "a" }}{{ with $x }}{{ else }}{{ end }}`, `{{ required (env "A") "" }}`, `{{ required "" "" }}`, `{{ and }}`, `{{ .A }}`, `{{ list.A }}`, `{{ sort (list nil) }}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		output, _, problem, err := render(t.Context(), "starshift.yaml.tmpl", text, variables(map[string]string{"A": "value", "B": "b,a"}), 500*time.Millisecond)
		if err != nil {
			t.Fatalf("render: got error %v, want none", err)
		}
		if problem != nil && (output != "" || problem.Severity != SeverityError || problem.Message == "" || problem.File != "starshift.yaml.tmpl") {
			t.Errorf("render: got the output %q and %+v, want a complete diagnostic alone", output, problem)
		}
		if len(output) > maxSize {
			t.Errorf("output: got %d bytes, want at most %d", len(output), maxSize)
		}
	})
}
