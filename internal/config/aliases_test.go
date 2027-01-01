package config

import (
	"slices"
	"strings"
	"testing"
)

// Spec: HKS-026
func TestSplitWords(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
		open bool
	}{
		{name: "spaces_and_tabs", text: "  logs \t--tail  5 ", want: []string{"logs", "--tail", "5"}},
		{name: "no_word", text: " \t", want: []string{}},
		{name: "single_quotes", text: `echo 'hello world' 'a\b"'`, want: []string{"echo", "hello world", `a\b"`}},
		{name: "double_quotes", text: `echo "hello 'world'" "a\"b\\"`, want: []string{"echo", "hello 'world'", `a"b\`}},
		{name: "quotes_inside_a_word", text: `a'b c'"d e"f`, want: []string{"ab cd ef"}},
		{name: "empty_word", text: `a '' ""`, want: []string{"a", "", ""}},
		{name: "backslash", text: `a\ b \'c \\`, want: []string{"a b", "'c", `\`}},
		{name: "backslash_at_the_end", text: `a\`, want: []string{`a\`}},
		{name: "nothing_else_is_interpreted", text: "$HOME ${SVC} $(id) `id` *.go ~ a;b && c > d # e", want: []string{"$HOME", "${SVC}", "$(id)", "`id`", "*.go", "~", "a;b", "&&", "c", ">", "d", "#", "e"}},
		{name: "line_feed_is_no_separator", text: "a\nb", want: []string{"a\nb"}},
		{name: "open_single_quote", text: "a 'b", open: true},
		{name: "open_double_quote", text: `a "b\"`, open: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, balanced := splitWords(tt.text)
			if balanced == tt.open {
				t.Fatalf("quotes of %q: got closed %t, want %t", tt.text, balanced, !tt.open)
			}
			if balanced && (got == nil || !slices.Equal(got, tt.want)) {
				t.Errorf("words of %q: got %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// A word in which every byte is escaped is read back as it is.
//
// Spec: HKS-026
func FuzzSplitWords(f *testing.F) {
	for _, seed := range []string{"logs --tail 5", `echo 'hello world'`, `a "b c" \d`, "'", `\`, " ", "ä\x00\xff"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		words, balanced := splitWords(text)
		if words == nil {
			t.Fatalf("words of %q: got nil, want a list", text)
		}
		if !balanced {
			return
		}
		var written []string
		for _, word := range words {
			escaped := `""`
			for i := range len(word) {
				escaped += `\` + word[i:i+1]
			}
			written = append(written, escaped)
		}
		again, balanced := splitWords(strings.Join(written, "\t"))
		if !balanced || !slices.Equal(again, words) {
			t.Errorf("words of %q written with escapes: got %q and closed quotes %t, want %q", text, again, balanced, words)
		}
	})
}
