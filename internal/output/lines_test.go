package output

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// linesOf writes parts to a Lines and returns the lines that it hands
// on, the last one after the end of the output.
func linesOf(parts ...string) []string {
	got := []string{}
	l := NewLines(func(line string) { got = append(got, line) })
	for _, part := range parts {
		if n, err := l.Write([]byte(part)); n != len(part) || err != nil {
			got = append(got, "Write: got "+strconv.Itoa(n)+" and an error")
		}
	}
	l.Flush()
	return got
}

// Spec: HKS-022
func TestLines(t *testing.T) {
	long := strings.Repeat("x", MaxLine)
	tests := []struct {
		name  string
		parts []string
		want  []string
	}{
		{name: "nothing", want: []string{}},
		{name: "one_line", parts: []string{"3 findings\n"}, want: []string{"3 findings"}},
		{name: "no_final_line_break", parts: []string{"one\ntwo"}, want: []string{"one", "two"}},
		{name: "only_a_line_break", parts: []string{"\n"}, want: []string{""}},
		{name: "empty_lines_are_lines", parts: []string{"\n\nx\n\n"}, want: []string{"", "", "x", ""}},
		{name: "carriage_return_of_a_line_break", parts: []string{"a\r\nb\rc\r\n\r\n"}, want: []string{"a", "b\rc", ""}},
		{name: "carriage_return_at_the_end_of_the_output", parts: []string{"a\r"}, want: []string{"a\r"}},
		{name: "divided_inside_a_line", parts: []string{"fi", "rst\nsec", "", "ond", "\nthird"}, want: []string{"first", "second", "third"}},
		{name: "divided_inside_a_line_break", parts: []string{"a\r", "\nb"}, want: []string{"a", "b"}},
		{name: "divided_inside_a_character", parts: []string{"Z\xc3", "\xbcrich\n\xe2\x9c", "\x93\n"}, want: []string{"Zürich", "✓"}},
		{name: "bytes_that_are_no_text", parts: []string{"a\xff\xfeb\n\xc3\n\x00\n"}, want: []string{"a�b", "�", "\x00"}},
		{name: "line_of_the_largest_length", parts: []string{long + "\nnext\n"}, want: []string{long, "next"}},
		{name: "line_above_the_largest_length", parts: []string{long + "yz\nnext\n"}, want: []string{long, "yz", "next"}},
		{name: "no_line_break_at_all", parts: []string{long, long, "rest"}, want: []string{long, long, "rest"}},
		{
			name:  "part_ends_before_a_character_that_the_limit_would_divide",
			parts: []string{strings.Repeat("x", MaxLine-1) + "ärest\n"},
			want:  []string{strings.Repeat("x", MaxLine-1), "ärest"},
		},
		{
			name:  "bytes_that_are_no_text_at_the_limit",
			parts: []string{strings.Repeat("x", MaxLine-2) + "\xbc\xbc\xbc\xbc\xbc\xbc\n"},
			want:  []string{strings.Repeat("x", MaxLine-2) + "�", "�"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := linesOf(tt.parts...)
			if !slices.Equal(got, tt.want) {
				t.Errorf("lines: got %d lines %.80q, want %d lines %.80q", len(got), got, len(tt.want), tt.want)
			}
			for _, line := range got {
				if len(line) > MaxLine+len("�") || !utf8.ValidString(line) || strings.Contains(line, "\n") {
					t.Errorf("line of %d bytes: want valid text without a line feed and of at most %d bytes", len(line), MaxLine)
				}
			}
		})
	}
}

// The lines do not depend on how the output is divided into parts.
//
// Spec: HKS-022
func TestLines_EveryDivision(t *testing.T) {
	const text = "first\r\n\nZürich ✓\rsame line\nbytes \xff\xfe here\nno end"
	want := linesOf(text)
	for at := range len(text) + 1 {
		if got := linesOf(text[:at], text[at:]); !slices.Equal(got, want) {
			t.Errorf("lines of the output divided at byte %d: got %q, want %q", at, got, want)
		}
	}
	var single []string
	for i := range len(text) {
		single = append(single, text[i:i+1])
	}
	if got := linesOf(single...); !slices.Equal(got, want) {
		t.Errorf("lines of the output written byte by byte: got %q, want %q", got, want)
	}
}
