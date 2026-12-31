package config

import (
	"strings"
	"testing"
	"time"
)

// Texts whose braces balance as Caddy reads them, and texts that hold a
// construct that the scan does not read with certainty. None is refused
// for its braces.
//
// Spec: ING-013
func TestUnbalancedBrace_Accepted(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "empty", text: ""},
		{name: "no_brace", text: "order example_filter first\n"},
		{name: "block", text: "example_filter {\n\tmode block\n}\n"},
		{name: "nested_blocks", text: "route {\n\theader {\n\t\tX-A 1\n\t}\n}\n"},
		{name: "block_without_a_final_line_break", text: "a {\n}"},
		{name: "carriage_returns", text: "a {\r\n\tb\r\n}\r\n"},
		{name: "placeholders", text: "respond {http.request.host} {\n\tclose\n}\nheader X-Host {host}\n"},
		{name: "braces_inside_words", text: "a{ }b {}\nc}{\n"},
		{name: "brace_inside_double_quotes", text: "respond \"{ not a block\"\n"},
		{name: "escaped_quote_inside_double_quotes", text: "respond \"a \\\" { b\"\n"},
		{name: "backslash_before_the_end_of_double_quotes", text: "respond \"a\\\\\" {\n}\n"},
		{name: "quoted_text_over_lines", text: "respond \"line {\nline }\" {\n}\n"},
		{name: "brace_inside_backticks", text: "respond `{\"a\": \"}\"}`\n"},
		{name: "backslash_inside_backticks", text: "respond `a\\` {\n}\n"},
		{name: "brace_after_a_closing_quote", text: "respond \"a\"{\n}\n"},
		{name: "comment_line", text: "# a block: }\na {\n}\n"},
		{name: "comment_after_a_word", text: "a { # }\n}\n"},
		{name: "hash_inside_a_word", text: "a#b {\n}\n"},
		{name: "escaped_character_inside_a_word", text: "path_regexp static \\.css$ {\n}\n"},
		{name: "escaped_brace_inside_a_word", text: "a\\{ {\n}\n"},
		{name: "heredoc", text: "respond <<END\n\t}\n\tEND\n"},
		{name: "heredoc_marker_followed_by_a_space", text: "a <<B }\n"},
		{name: "backslash_at_the_start_of_a_word", text: "respond \\{ }\n"},
		{name: "line_continuation", text: "a b \\\n\tc {\n}\n"},
		{name: "backslash_before_a_line_break", text: "a {\\\n"},
		{name: "backslash_at_the_end", text: "a {\nb\\"},
		{name: "quote_that_does_not_end", text: "respond \"{\n"},
		{name: "backtick_that_does_not_end", text: "respond `}\n"},
		{name: "quoted_brace", text: "a \"{\"\n"},
		{name: "unicode_space_between_words", text: "a {\n}\n"},
		{name: "invalid_utf8", text: "a \xff {\n}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if fault, found := unbalancedBrace(tt.text); found {
				t.Errorf("unbalancedBrace(%q): got %v, want no fault", tt.text, fault)
			}
			if !caddyTexts().accepts(tt.text) {
				t.Errorf("caddyTexts().accepts(%q): got false, want true", tt.text)
			}
		})
	}
}

// Texts whose braces do not balance are refused, and the fault names the
// line of the brace.
//
// Spec: ING-013
func TestUnbalancedBrace_Refused(t *testing.T) {
	tests := []struct {
		name string
		text string
		want braceFault
	}{
		{name: "block_that_does_not_end", text: "example_filter {\n\tmode block\n", want: braceFault{line: 1, opening: true}},
		{name: "first_of_two_blocks_that_do_not_end", text: "a {\nb {\n", want: braceFault{line: 1, opening: true}},
		{name: "inner_block_that_does_not_end", text: "a {\n\tb {\n}\n", want: braceFault{line: 1, opening: true}},
		{name: "closing_brace_alone", text: "}\n", want: braceFault{line: 1}},
		{name: "closing_brace_that_ends_the_surrounding_block", text: "respond 200\n}\nexample.com {\n\trespond 1\n", want: braceFault{line: 2}},
		{name: "extra_closing_brace", text: "a {\n}\n}\n", want: braceFault{line: 3}},
		{name: "closing_brace_before_an_opening_brace", text: "}\n{\n", want: braceFault{line: 1}},
		{name: "closing_brace_before_a_heredoc", text: "}\nrespond <<END\n\tEND\n", want: braceFault{line: 1}},
		{name: "after_a_comment", text: "# {\n}\n", want: braceFault{line: 2}},
		{name: "after_quoted_text_over_lines", text: "respond \"a\nb\" {\n", want: braceFault{line: 2, opening: true}},
		{name: "after_carriage_returns", text: "a\r\n\r\n}\r\n", want: braceFault{line: 3}},
		{name: "brace_at_the_end", text: "a {", want: braceFault{line: 1, opening: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := unbalancedBrace(tt.text)
			if !found || got != tt.want {
				t.Errorf("unbalancedBrace(%q): got %v and %t, want %v", tt.text, got, found, tt.want)
			}
			if caddyTexts().accepts(tt.text) {
				t.Errorf("caddyTexts().accepts(%q): got true, want false", tt.text)
			}
		})
	}
}

// config validate refuses a snippet and global options whose braces do not
// balance, naming the key and the line of the brace.
//
// Spec: ING-013, CFG-031
func TestStructure_BracesOfCaddyfileText(t *testing.T) {
	text := "version: 1\nproject: myapp\nservers:\n  web-1:\n    host: 192.0.2.10\nservices:\n  web:\n    image: web:1.4\n" +
		"ingress:\n" +
		"  global_options: |\n" +
		"    order example_filter first\n" +
		"    }\n" +
		"  snippets:\n" +
		"    filter: |\n" +
		"      example_filter {\n" +
		"        mode block\n" +
		"    other: |\n" +
		"      example_filter {\n" +
		"        mode {http.request.host}\n" +
		"      }\n"
	_, diagnostics := decodeText(t, text, "1.4.0")
	compare(t, diagnostics, []expected{
		fault(codeValueInvalid, "ingress.global_options", 10, "the brace } on line 2 of the text ends no open block", "whose braces balance"),
		fault(codeValueInvalid, "ingress.snippets.filter", 14, "the brace { on line 1 of the text opens a block that does not end in the text", "whose braces balance"),
	})
}

// FuzzUnbalancedBrace checks that the scan of any text ends without a
// panic, in time that a text of the greatest allowed size cannot exceed,
// and with a fault on a line of the text.
func FuzzUnbalancedBrace(f *testing.F) {
	for _, seed := range []string{
		"", "a {\n}\n", "}", "{", "\"{\"", "`}`", "# {\n}", "a\\{", "\\", "<<END\n}\nEND", "a \"b\\\"", "\r\n}\r\n", "\xff{\xfe}",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 2*maxCaddyText {
			text = text[:2*maxCaddyText]
		}
		start := time.Now()
		fault, found := unbalancedBrace(text)
		if passed := time.Since(start); passed > time.Second {
			t.Errorf("unbalancedBrace: took %v for %d bytes, want at most 1s", passed, len(text))
		}
		if !found {
			if fault != (braceFault{}) {
				t.Errorf("unbalancedBrace(%q): got the fault %v without found, want none", text, fault)
			}
			return
		}
		if lines := strings.Count(text, "\n") + 1; fault.line < 1 || fault.line > lines {
			t.Errorf("unbalancedBrace(%q): got line %d, want a line from 1 to %d", text, fault.line, lines)
		}
	})
}
