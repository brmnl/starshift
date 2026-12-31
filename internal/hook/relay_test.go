package hook

import (
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/output"
)

// linesOf writes parts to a line writer and returns the lines that it
// hands on, the last one after the end of the output.
func linesOf(parts ...string) []string {
	got := []string{}
	l := &lines{emit: func(line string) { got = append(got, line) }}
	for _, part := range parts {
		if n, err := l.Write([]byte(part)); n != len(part) || err != nil {
			got = append(got, "Write: got "+strconv.Itoa(n)+" and an error")
		}
	}
	l.flush()
	return got
}

// Spec: HKS-022
func TestLines(t *testing.T) {
	long := strings.Repeat("x", maxLine)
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
			parts: []string{strings.Repeat("x", maxLine-1) + "ärest\n"},
			want:  []string{strings.Repeat("x", maxLine-1), "ärest"},
		},
		{
			name:  "bytes_that_are_no_text_at_the_limit",
			parts: []string{strings.Repeat("x", maxLine-2) + "\xbc\xbc\xbc\xbc\xbc\xbc\n"},
			want:  []string{strings.Repeat("x", maxLine-2) + "�", "�"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := linesOf(tt.parts...)
			if !slices.Equal(got, tt.want) {
				t.Errorf("lines: got %d lines %.80q, want %d lines %.80q", len(got), got, len(tt.want), tt.want)
			}
			for _, line := range got {
				if len(line) > maxLine+len("�") || !utf8.ValidString(line) || strings.Contains(line, "\n") {
					t.Errorf("line of %d bytes: want valid text without a line feed and of at most %d bytes", len(line), maxLine)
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

// Output that does not end with a line break, empty lines and the two
// forms of a line break, as an entry writes them.
//
// Spec: HKS-022
func TestRunEntry_LineBreaks(t *testing.T) {
	tests := []struct {
		name string
		run  string
		want []string
	}{
		{name: "no_final_line_break", run: `printf 'one\ntwo'`, want: []string{"one", "two"}},
		{name: "no_line_break_at_all", run: `printf 'prompt: '`, want: []string{"prompt: "}},
		{name: "empty_lines", run: `printf '\n\nx\n'`, want: []string{"", "", "x"}},
		{name: "carriage_returns", run: `printf 'a\r\nb\rc\n'`, want: []string{"a", "b\rc"}},
		{name: "no_output", run: "true", want: nil},
		{name: "both_streams_without_a_final_line_break", run: `printf 'out'; printf 'err' >&2`, want: []string{"outerr"}},
		{name: "written_in_parts", run: `printf 'fir'; printf 'st\nsec' >&2; printf 'ond\n'`, want: []string{"first", "second"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			wantStatus(t, runOne(t, p, local("prints", tt.run)), StatusSucceeded)
			if got := p.lines(); !slices.Equal(got, tt.want) {
				t.Errorf("lines: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Bytes that are no valid UTF-8 are replaced by the replacement
// character.
//
// Spec: HKS-022
func TestRunEntry_BytesThatAreNoText(t *testing.T) {
	p := newProject(t)
	wantStatus(t, runOne(t, p, local("prints", `printf 'caf\351 \377\376 Z\303\274rich\n\303\n'; printf 'nul \000 byte\n'`)), StatusSucceeded)
	want := []string{"caf� � Zürich", "�", "nul \x00 byte"}
	if got := p.lines(); !slices.Equal(got, want) {
		t.Errorf("lines: got %q, want %q", got, want)
	}
	for _, line := range p.lines() {
		if !utf8.ValidString(line) {
			t.Errorf("line %q: got bytes that are no valid UTF-8, want valid text", line)
		}
	}
}

// An entry that writes much output fast: every line arrives, once and
// in its order, on both streams.
//
// Spec: HKS-022
func TestRunEntry_MuchOutput(t *testing.T) {
	const count = 20000
	p := newProject(t)
	run := "i=0\nwhile [ $i -lt " + strconv.Itoa(count) + " ]; do\n  i=$((i+1))\n  if [ $((i % 2)) -eq 0 ]; then echo \"line $i\"; else echo \"line $i\" >&2; fi\ndone"
	wantStatus(t, runOne(t, p, local("verbose", run)), StatusSucceeded)
	got := p.lines()
	if len(got) != count {
		t.Fatalf("lines: got %d, want %d", len(got), count)
	}
	for i, line := range got {
		if want := "line " + strconv.Itoa(i+1); line != want {
			t.Fatalf("line %d: got %q, want %q", i+1, line, want)
		}
	}
	events := p.emitted()
	if _, first := events[0].(output.HookStarted); !first {
		t.Errorf("first event: got %+v, want the start of the entry", events[0])
	}
	if _, last := events[len(events)-1].(output.HookFinished); !last || len(events) != count+2 {
		t.Errorf("events: got %d with the last one %+v, want the end of the entry after its %d lines", len(events), events[len(events)-1], count)
	}
}

// An entry that writes much output without a line break: the output is
// handed on in parts of the largest length, and nothing is lost.
//
// Spec: HKS-022
func TestRunEntry_MuchOutputWithoutALineBreak(t *testing.T) {
	const size = 1 << 20
	p := newProject(t)
	wantStatus(t, runOne(t, p, local("stream", "head -c "+strconv.Itoa(size)+" /dev/zero | tr '\\000' 'x'\necho\necho\necho tail")), StatusSucceeded)
	got := p.lines()
	if len(got) != size/maxLine+2 {
		t.Fatalf("lines: got %d, want one line in %d parts of %d bytes, an empty line and the last line", len(got), size/maxLine, maxLine)
	}
	total := 0
	for _, part := range got[:size/maxLine] {
		if len(part) != maxLine || strings.Trim(part, "x") != "" {
			t.Fatalf("part of the output: got %d bytes, want %d bytes of the output", len(part), maxLine)
		}
		total += len(part)
	}
	if total != size || got[len(got)-2] != "" || got[len(got)-1] != "tail" {
		t.Errorf("output: got %d bytes and the last lines %q, want %d bytes, an empty line and the line tail", total, got[len(got)-2:], size)
	}
}

// failing is a writer that fails from its second write on.
type failing struct {
	writes int
	taken  []byte
}

func (f *failing) Write(p []byte) (int, error) {
	f.writes++
	if f.writes > 1 {
		return 0, errors.New("the writer of the test has failed")
	}
	f.taken = append(f.taken, p...)
	return len(p), nil
}

// The output of an entry is read to its end also when the writer that
// stands before the lines fails, so that the entry is never blocked by
// it.
//
// Spec: HKS-022
func TestRelay_WriterThatFails(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: got error %v, want none", err)
	}
	defer func() { _ = reader.Close() }()
	out := &failing{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay(reader, out)
	}()
	// More than a pipe holds: the writes below return only when the
	// output is read.
	part := strings.Repeat("x", readSize)
	for range 8 {
		if _, err := io.WriteString(writer, part); err != nil {
			t.Fatalf("write to the pipe: got error %v, want none", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the pipe: got error %v, want none", err)
	}
	<-done
	if out.writes != 2 || len(out.taken) == 0 {
		t.Errorf("writes to the writer that fails: got %d, want 2: nothing is written after the failure", out.writes)
	}
}

// When the wait for further output is ended, what the pipe holds at
// that moment is taken, and the relay returns although the pipe is
// still open.
//
// Spec: HKS-022, HKS-014
func TestRelay_Interrupted(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: got error %v, want none", err)
	}
	defer func() { _ = reader.Close() }()
	defer func() { _ = writer.Close() }()
	var got []string
	sink := &lines{emit: func(line string) { got = append(got, line) }}
	// The output is in the pipe before the wait is ended, and the pipe
	// stays open, as a process outside the group of an entry holds it.
	if _, err := io.WriteString(writer, "written before the end\nand not ended by a line break"); err != nil {
		t.Fatalf("write to the pipe: got error %v, want none", err)
	}
	interrupt(reader)
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay(reader, sink)
		sink.flush()
	}()
	<-done
	if want := []string{"written before the end", "and not ended by a line break"}; !slices.Equal(got, want) {
		t.Errorf("lines: got %q, want %q", got, want)
	}
}
