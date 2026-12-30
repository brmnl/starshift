package definition

import (
	"slices"
	"strings"
	"testing"
)

// A command that is written as a string is split at white space; single
// quotes, double quotes and the backslash keep white space inside one
// argument. No shell runs: an operator and a variable are arguments.
//
// Spec: SVC-004
func TestSplitCommand(t *testing.T) {
	tests := []struct {
		text string
		want []string
	}{
		{"bin/worker", []string{"bin/worker"}},
		// SVC-004-2.
		{"bin/worker --queue 'a b'", []string{"bin/worker", "--queue", "a b"}},
		{`bin/worker --queue "a b"`, []string{"bin/worker", "--queue", "a b"}},
		{`bin/worker --queue a\ b`, []string{"bin/worker", "--queue", "a b"}},
		{"  bin/worker \t --queue\n default\r\n", []string{"bin/worker", "--queue", "default"}},
		// Quotes inside an argument join its parts.
		{`--name='a b'"c d"e`, []string{"--name=a bc de"}},
		{`a "" b ''`, []string{"a", "", "b", ""}},
		// The other kind of quote stands for itself between quotes.
		{`say "it's" 'a "word"'`, []string{"say", "it's", `a "word"`}},
		// The backslash: between double quotes and outside quotes it makes
		// the next character stand for itself, between single quotes it
		// stands for itself.
		{`say "a \"quoted\" word" \"x\" 'a\b'`, []string{"say", `a "quoted" word`, `"x"`, `a\b`}},
		{`path C:\\dir "C:\\dir" 'C:\\dir'`, []string{"path", `C:\dir`, `C:\dir`, `C:\\dir`}},
		{`a\'b`, []string{"a'b"}},
		// SVC-004-3: no operator, variable or wildcard is interpreted.
		{"migrate && serve", []string{"migrate", "&&", "serve"}},
		{"echo $HOME ${HOME} $(id) `id` * ~ > out | cat ; true", []string{"echo", "$HOME", "${HOME}", "$(id)", "`id`", "*", "~", ">", "out", "|", "cat", ";", "true"}},
		// What the validation accepts although it is not closed.
		{`say "not closed`, []string{"say", "not closed"}},
		{`say 'not closed`, []string{"say", "not closed"}},
		{`end\`, []string{`end\`}},
		{`"end\`, []string{`end\`}},
		// No argument.
		{"", nil},
		{" \t\n", nil},
	}
	for _, test := range tests {
		if got := splitCommand(test.text); !slices.Equal(got, test.want) {
			t.Errorf("splitCommand(%q): got %q, want %q", test.text, got, test.want)
		}
	}
}

// FuzzSplitCommand checks the properties of the splitting for every text:
// a text without quotes and backslashes is split as at white space alone,
// no argument is longer than the text, and the arguments joined again are
// split into the same arguments when none of them needs quotes.
func FuzzSplitCommand(f *testing.F) {
	for _, seed := range []string{
		"", "bin/worker", "bin/worker --queue 'a b'", `a "b c" d\ e`, `say "it's" 'a "word"'`, "migrate && serve",
		`end\`, `"not closed`, "'", "\"\\", " \t\r\n", "a\x00b", "é ✓",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		arguments := splitCommand(text)
		total := 0
		for _, argument := range arguments {
			total += len(argument)
		}
		if total > len(text) {
			t.Errorf("splitCommand(%q): got arguments of %d bytes, want at most the %d bytes of the text", text, total, len(text))
		}
		if again := splitCommand(text); !slices.Equal(again, arguments) {
			t.Errorf("splitCommand(%q) a second time: got %q, want %q", text, again, arguments)
		}
		if !strings.ContainsAny(text, `'"\`) {
			want := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' })
			if !slices.Equal(arguments, want) {
				t.Errorf("splitCommand(%q) of a text without quotes: got %q, want %q", text, arguments, want)
			}
			if joined := splitCommand(strings.Join(arguments, " ")); !slices.Equal(joined, arguments) {
				t.Errorf("splitCommand of the joined arguments of %q: got %q, want %q", text, joined, arguments)
			}
		}
	})
}
