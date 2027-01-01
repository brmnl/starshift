package secret

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// generator makes the same sequence of numbers on every run. The long
// texts and values of the tests come from it: none is read from the
// machine, and none is the credential of anything.
type generator struct{ state uint64 }

func (g *generator) next() uint64 {
	g.state ^= g.state >> 12
	g.state ^= g.state << 25
	g.state ^= g.state >> 27
	return g.state * 2685821657736338717
}

// text returns n characters of the alphabet of base64.
func (g *generator) text(n int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var text strings.Builder
	for range n {
		text.WriteByte(alphabet[g.next()%uint64(len(alphabet))])
	}
	return text.String()
}

// bytes returns n bytes of every kind.
func (g *generator) bytes(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(g.next() >> 56)
	}
	return out
}

// keyOfLines returns a value in the shape of a key in PEM form: a first
// line, lines of 64 characters, a last line, each ended by a line feed
// except the last. It is no key.
func keyOfLines(lines int) string {
	g := &generator{state: 27}
	rows := []string{"-----BEGIN MADE-UP TEST VALUE-----"}
	for range lines - 2 {
		rows = append(rows, g.text(64))
	}
	rows = append(rows, "-----END MADE-UP TEST VALUE-----")
	return strings.Join(rows, "\n")
}

// known returns a set that holds the values as the secrets "secret_0",
// "secret_1" and so on.
func known(values ...string) *Set {
	set := &Set{}
	for i, value := range values {
		set.Add("secret_"+strconv.Itoa(i), New([]byte(value)))
	}
	return set
}

// filtered writes the parts, one write each, through a new filter of the
// set, closes the filter and returns what arrived.
func filtered(t *testing.T, set *Set, parts ...string) string {
	t.Helper()
	var out bytes.Buffer
	filter := NewFilter(&out, set)
	for _, part := range parts {
		n, err := filter.Write([]byte(part))
		if err != nil || n != len(part) {
			t.Fatalf("Write of %d bytes: got %d and error %v, want %d and no error", len(part), n, err, len(part))
		}
	}
	if err := filter.Close(); err != nil {
		t.Fatalf("Close: got error %v, want none", err)
	}
	return out.String()
}

// chunks cuts a text into parts of size bytes.
func chunks(text string, size int) []string {
	var parts []string
	for len(text) > size {
		parts = append(parts, text[:size])
		text = text[size:]
	}
	return append(parts, text)
}

// checkSplits checks that the filter turns the input into want however
// the input is divided: in one write, in two writes at every position, in
// three writes at every pair of positions, and byte by byte.
func checkSplits(t *testing.T, set *Set, input, want string) {
	t.Helper()
	check := func(parts ...string) {
		t.Helper()
		if got := filtered(t, set, parts...); got != want {
			t.Fatalf("written as %q: got %q, want %q", parts, got, want)
		}
	}
	check(input)
	check(chunks(input, 1)...)
	for i := 0; i <= len(input); i++ {
		check(input[:i], input[i:])
		if len(input) > 96 {
			continue
		}
		for j := i; j <= len(input); j++ {
			check(input[:i], input[i:j], input[j:])
		}
	}
}

// Spec: SCT-028
func TestFilter(t *testing.T) {
	const (
		value = "made-up-value"
		other = "other-made-up"
	)
	tests := []struct {
		name   string
		values []string
		input  string
		want   string
	}{
		{name: "no_known_value", input: "step 3 of 7: image pulled\n", want: "step 3 of 7: image pulled\n"},
		{name: "text_without_a_value", values: []string{value}, input: "step 3 of 7: image pulled\n", want: "step 3 of 7: image pulled\n"},
		{name: "empty_stream", values: []string{value}, input: "", want: ""},
		{name: "value_in_a_line", values: []string{value}, input: "token=made-up-value sent\n", want: "token=" + Redacted + " sent\n"},
		{name: "value_at_the_start", values: []string{value}, input: "made-up-value sent\n", want: Redacted + " sent\n"},
		{name: "value_at_the_end", values: []string{value}, input: "token=made-up-value", want: "token=" + Redacted},
		{name: "value_alone", values: []string{value}, input: value, want: Redacted},
		{name: "value_three_times", values: []string{value}, input: "a made-up-value b made-up-value c made-up-value", want: "a " + Redacted + " b " + Redacted + " c " + Redacted},
		{name: "value_twice_without_a_gap", values: []string{value}, input: "made-up-valuemade-up-value", want: Redacted + Redacted},
		{name: "two_values", values: []string{value, other}, input: "a=made-up-value b=other-made-up\n", want: "a=" + Redacted + " b=" + Redacted + "\n"},
		{name: "two_values_without_a_gap", values: []string{value, other}, input: "made-up-valueother-made-up", want: Redacted + Redacted},
		{name: "value_that_overlaps_itself", values: []string{"aaaaaa"}, input: "x aaaaaaaaa y", want: "x " + Redacted + " y"},
		{name: "value_that_overlaps_itself_by_a_part", values: []string{"abcabcabc"}, input: "x abcabcabcabcabc y", want: "x " + Redacted + " y"},
		{name: "two_values_that_overlap", values: []string{"abcdefgh", "efghijkl"}, input: "x abcdefghijkl y", want: "x " + Redacted + " y"},
		{name: "three_values_that_overlap_in_a_chain", values: []string{"abcdefgh", "ghijklmn", "mnopqrst"}, input: "abcdefghijklmnopqrst", want: Redacted},
		{name: "beginning_of_another_value_whole", values: []string{"made-up", "made-up-value-long"}, input: "x made-up-value-long y", want: "x " + Redacted + " y"},
		{name: "beginning_of_another_value_alone", values: []string{"made-up", "made-up-value-long"}, input: "x made-up-value-lon y", want: "x " + Redacted + "-value-lon y"},
		{name: "beginning_of_another_value_at_the_end", values: []string{"made-up", "made-up-value-long"}, input: "x made-up-value-lon", want: "x " + Redacted + "-value-lon"},
		{name: "end_of_another_value_whole", values: []string{"up-value", "made-up-value"}, input: "x made-up-value y", want: "x " + Redacted + " y"},
		{name: "end_of_another_value_alone", values: []string{"up-value", "made-up-value"}, input: "x ade-up-value y", want: "x ade-" + Redacted + " y"},
		{name: "inside_another_value_whole", values: []string{"inner-part", "outer-inner-part-outer"}, input: "x outer-inner-part-outer y", want: "x " + Redacted + " y"},
		{name: "inside_another_value_alone", values: []string{"inner-part", "outer-inner-part-outer"}, input: "x outer-inner-part-oute y", want: "x outer-" + Redacted + "-oute y"},
		{name: "inside_another_value_twice", values: []string{"inner-part", "outer-inner-part-outer"}, input: "outer-inner-part-oute inner-part outer-inner-part-outer", want: "outer-" + Redacted + "-oute " + Redacted + " " + Redacted},
		{name: "found_values_inside_a_value_that_does_not_end", values: []string{"bcdefg", "hijklm", "abcdefgXYZhijklmnopq"}, input: "abcdefgXYZhijklmno!", want: "a" + Redacted + "XYZ" + Redacted + "no!"},
		{name: "found_values_inside_a_value_that_ends", values: []string{"bcdefg", "hijklm", "abcdefgXYZhijklmnopq"}, input: "abcdefgXYZhijklmnopq!", want: Redacted + "!"},
		{name: "beginning_of_a_value_at_the_end", values: []string{value}, input: "token=made-up-val", want: "token=made-up-val"},
		{name: "beginning_of_a_value_then_other_text", values: []string{value}, input: "made-up-valve made-up-valu made-up-", want: "made-up-valve made-up-valu made-up-"},
		{name: "beginning_twice_then_the_value", values: []string{value}, input: "made-made-up-made-up-value", want: "made-made-up-" + Redacted},
		{name: "one_byte_differs", values: []string{value}, input: "made-up-valuE Made-up-value made_up-value", want: "made-up-valuE Made-up-value made_up-value"},
		{name: "replacement_text_in_the_stream", values: []string{value}, input: "[redacted] made-up-value [redacted]", want: "[redacted] " + Redacted + " [redacted]"},
		{name: "value_shorter_than_six_bytes", values: []string{"1234"}, input: "port 1234, 12345 lines, MTIzNA==\n", want: "port 1234, 12345 lines, MTIzNA==\n"},
		{name: "value_of_six_bytes", values: []string{"123456"}, input: "port 1234, 123456 lines\n", want: "port 1234, " + Redacted + " lines\n"},
		{name: "bytes_that_are_no_text", values: []string{"\xff\xfe\x00made-up"}, input: "a\xff\xfe\x00made-up\x00b", want: "a" + Redacted + "\x00b"},
		{name: "base64", values: []string{value}, input: "Authorization: Basic bWFkZS11cC12YWx1ZQ==\n", want: "Authorization: Basic " + Redacted + "\n"},
		{name: "base64_without_padding", values: []string{value}, input: "token bWFkZS11cC12YWx1ZQ sent\n", want: "token " + Redacted + " sent\n"},
		{name: "base64_in_the_standard_alphabet", values: []string{"a?b>c~d/e f"}, input: "v=YT9iPmN+ZC9lIGY= w=YT9iPmN+ZC9lIGY.", want: "v=" + Redacted + " w=" + Redacted + "."},
		{name: "base64_in_the_url_safe_alphabet", values: []string{"a?b>c~d/e f"}, input: "v=YT9iPmN-ZC9lIGY= w=YT9iPmN-ZC9lIGY.", want: "v=" + Redacted + " w=" + Redacted + "."},
		{name: "percent_encoded", values: []string{"a?b>c~d/e f"}, input: "GET /login?password=a%3Fb%3Ec~d%2Fe%20f HTTP/1.1\n", want: "GET /login?password=" + Redacted + " HTTP/1.1\n"},
		{name: "escaped_json_string", values: []string{"päss \"w\\rd\"\t\x01"}, input: `{"password":"p` + "ä" + `ss \"w\\rd\"\t\u0001","user":"admin"}`, want: `{"password":"` + Redacted + `","user":"admin"}`},
		{name: "value_and_its_base64", values: []string{value}, input: "webhook made-up-value, encoded bWFkZS11cC12YWx1ZQ==\n", want: "webhook " + Redacted + ", encoded " + Redacted + "\n"},
		{name: "several_lines_whole", values: []string{"first-line\nsecond-line\nxy\n\nlast-line-of-it"}, input: "key:\nfirst-line\nsecond-line\nxy\n\nlast-line-of-it\nend\n", want: "key:\n" + Redacted + "\nend\n"},
		{name: "one_line_of_several", values: []string{"first-line\nsecond-line\nxy\n\nlast-line-of-it"}, input: "error near \"second-line\"\n", want: "error near \"" + Redacted + "\"\n"},
		{name: "lines_in_another_order", values: []string{"first-line\nsecond-line\nxy\n\nlast-line-of-it"}, input: "last-line-of-it\nxy\nfirst-line\n", want: Redacted + "\nxy\n" + Redacted + "\n"},
		{name: "lines_with_other_line_ends", values: []string{"first-line\nsecond-line\nxy\n\nlast-line-of-it"}, input: "first-line\r\nsecond-line\r\nxy\r\n", want: Redacted + "\r\n" + Redacted + "\r\nxy\r\n"},
		{name: "several_lines_as_escaped_json", values: []string{"first-line\nsecond-line"}, input: `{"key":"first-line\nsecond-line"}`, want: `{"key":"` + Redacted + `"}`},
		{name: "value_that_ends_with_a_line_feed", values: []string{"made-up\n"}, input: "a made-up b\nmade-up\nc\n", want: "a " + Redacted + " b\n" + Redacted + "c\n"},
		{name: "same_value_added_twice", values: []string{value, value}, input: "token=made-up-value\n", want: "token=" + Redacted + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkSplits(t, known(tt.values...), tt.input, tt.want)
		})
	}
}

// The cases of SCT-028 in docs/cases/12-secrets.md, at the level of the
// filter: what a program wrote is the stream, and what is shown is what
// the filter passes on.
//
// Spec: SCT-028
func TestFilter_CasesOfTheRequirement(t *testing.T) {
	// SCT-028-1: the value of a secret and its base64 encoding.
	t.Run("value_and_base64_encoding", func(t *testing.T) {
		const webhook = "https://hooks.example.test/services/made-up/Zq7kW9xP2"
		encoded := base64.StdEncoding.EncodeToString([]byte(webhook))
		checkSplits(t, known(webhook), "posting to "+webhook+"\nencoded: "+encoded+"\n", "posting to "+Redacted+"\nencoded: "+Redacted+"\n")
	})
	// SCT-028-2: the fifth line of a value of 27 lines, in the message
	// of another program.
	t.Run("fifth_line_of_27", func(t *testing.T) {
		key := keyOfLines(27)
		lines := strings.Split(key, "\n")
		if len(lines) != 27 {
			t.Fatalf("lines of the value: got %d, want 27", len(lines))
		}
		set := known(key)
		checkSplits(t, set, "error: cannot parse \""+lines[4]+"\" at line 5\n", "error: cannot parse \""+Redacted+"\" at line 5\n")
		whole := "key:\n" + key + "\n"
		for _, size := range []int{1, 64, 65, 1000, len(whole)} {
			if got, want := filtered(t, set, chunks(whole, size)...), "key:\n"+Redacted+"\n"; got != want {
				t.Errorf("the whole value in writes of %d bytes: got %q, want %q", size, got, want)
			}
		}
		for i, line := range lines {
			// The first and the last line frame the block of the key. They
			// stand in every such file and are no form of the value.
			want := "> " + Redacted + " <\n"
			if i == 0 || i == len(lines)-1 {
				want = "> " + line + " <\n"
			}
			if got := filtered(t, set, "> "+line+" <\n"); got != want {
				t.Errorf("line %d of the value: got %q, want %q", i+1, got, want)
			}
		}
	})
	// SCT-028-3: a value of four bytes is not filtered, and the warning
	// is due once.
	t.Run("value_too_short", func(t *testing.T) {
		set := &Set{}
		if !set.Add("pin", New([]byte("1234"))) {
			t.Error("first Add of a value of 4 bytes: got false, want true: the warning is due")
		}
		if set.Add("pin", New([]byte("1234"))) {
			t.Error("second Add of the same secret: got true, want false: the warning is due once")
		}
		checkSplits(t, set, "listening on port 1234\n", "listening on port 1234\n")
	})
	// SCT-028-4: a value in two writes that split it in the middle, on
	// one line.
	t.Run("two_writes_split_in_the_middle", func(t *testing.T) {
		const value = "made-up-value"
		got := filtered(t, known(value), "token is made-u", "p-value today\n")
		if want := "token is " + Redacted + " today\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// Spec: SCT-029
func TestFilter_Limits(t *testing.T) {
	const value = "made-up-Value"
	digest := sha256.Sum256([]byte(value))
	tests := []struct {
		name  string
		input string
	}{
		// SCT-029-1.
		{name: "digest", input: "sha256:" + hex.EncodeToString(digest[:]) + "\n"},
		{name: "another_encoding", input: hex.EncodeToString([]byte(value)) + " " + base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString([]byte(value)))) + "\n"},
		{name: "change_of_case", input: "MADE-UP-VALUE made-up-value Made-Up-Value\n"},
		// The encoding of a longer text holds the encoding of the value
		// only where the value begins at a multiple of three bytes.
		{name: "inside_a_longer_encoded_string", input: base64.StdEncoding.EncodeToString([]byte("key="+value)) + "\n"},
		{name: "split_across_lines", input: "made-up\n-Value made-up-\\\nValue\n"},
		{name: "truncated", input: "made-up-Valu... ade-up-Value\n"},
		{name: "percent_encoded_with_other_escapes", input: "made%2Dup%2DValue\n"},
	}
	set := known(value)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkSplits(t, set, tt.input, tt.input)
		})
	}
	// A value that the invocation did not resolve is not known.
	t.Run("value_that_is_not_in_the_set", func(t *testing.T) {
		checkSplits(t, known("another-value"), "token="+value+"\n", "token="+value+"\n")
	})
}

// record is a writer that keeps every write apart.
type record struct {
	writes []string
	closed bool
}

func (r *record) Write(p []byte) (int, error) {
	r.writes = append(r.writes, string(p))
	return len(p), nil
}

func (r *record) Close() error {
	r.closed = true
	return nil
}

func (r *record) text() string {
	return strings.Join(r.writes, "")
}

// Spec: SCT-028
func TestFilter_HoldsBackOnlyWhatCanBecomeAValue(t *testing.T) {
	type step struct {
		write string
		// want is everything that has arrived after the write.
		want string
	}
	tests := []struct {
		name   string
		values []string
		steps  []step
		// closed is everything that has arrived after Close.
		closed string
	}{
		{
			name:   "text_without_a_beginning_passes_at_once",
			values: []string{"made-up-value"},
			steps:  []step{{"step 1\n", "step 1\n"}, {"step 2", "step 1\nstep 2"}},
			closed: "step 1\nstep 2",
		},
		{
			name:   "value_over_three_writes",
			values: []string{"made-up-value"},
			steps: []step{
				{"token=made", "token="},
				{"-up-valu", "token="},
				{"e", "token=" + Redacted},
				{" sent\n", "token=" + Redacted + " sent\n"},
			},
			closed: "token=" + Redacted + " sent\n",
		},
		{
			name:   "beginning_that_becomes_no_value",
			values: []string{"made-up-value"},
			steps: []step{
				{"it is made", "it is "},
				{"-up-va", "it is "},
				{"cation", "it is made-up-vacation"},
			},
			closed: "it is made-up-vacation",
		},
		{
			name:   "beginning_at_the_end_of_the_stream",
			values: []string{"made-up-value"},
			steps:  []step{{"token=made-up-val", "token="}},
			closed: "token=made-up-val",
		},
		{
			name:   "value_is_replaced_with_its_last_byte",
			values: []string{"made-up-value"},
			steps:  []step{{"made-up-value", Redacted}, {"", Redacted}},
			closed: Redacted,
		},
		{
			name:   "value_that_begins_a_longer_one_is_replaced_at_once",
			values: []string{"made-up", "made-up-value-long"},
			steps: []step{
				{"x made-up", "x " + Redacted},
				{"-value-", "x " + Redacted},
				{"long", "x " + Redacted},
				{" y", "x " + Redacted + " y"},
			},
			closed: "x " + Redacted + " y",
		},
		{
			name:   "value_that_begins_a_longer_one_and_stays_alone",
			values: []string{"made-up", "made-up-value-long"},
			steps: []step{
				{"x made-up-val", "x " + Redacted},
				{"ve", "x " + Redacted + "-valve"},
			},
			closed: "x " + Redacted + "-valve",
		},
		{
			name:   "value_inside_a_longer_one_waits_for_it",
			values: []string{"inner-part", "outer-inner-part-outer"},
			steps: []step{
				{"x outer-inner-part", "x "},
				{"-out", "x "},
				{"side", "x outer-" + Redacted + "-outside"},
			},
			closed: "x outer-" + Redacted + "-outside",
		},
		{
			name:   "value_that_overlaps_itself_over_writes",
			values: []string{"aaaaaa"},
			steps: []step{
				{"aaaaaa", Redacted},
				{"aaaaaa", Redacted},
				{"a", Redacted},
				{"b", Redacted + "b"},
			},
			closed: Redacted + "b",
		},
		{
			name:   "found_value_at_the_end_of_the_stream",
			values: []string{"inner-part", "outer-inner-part-outer"},
			steps:  []step{{"outer-inner-part-ou", ""}},
			closed: "outer-" + Redacted + "-ou",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := &record{}
			filter := NewFilter(out, known(tt.values...))
			for i, s := range tt.steps {
				if _, err := filter.Write([]byte(s.write)); err != nil {
					t.Fatalf("write %d: got error %v, want none", i+1, err)
				}
				if got := out.text(); got != s.want {
					t.Errorf("after write %d, %q: got %q, want %q", i+1, s.write, got, s.want)
				}
			}
			if err := filter.Close(); err != nil {
				t.Fatalf("Close: got error %v, want none", err)
			}
			if got := out.text(); got != tt.closed {
				t.Errorf("after Close: got %q, want %q", got, tt.closed)
			}
		})
	}
}

func TestFilter_Close(t *testing.T) {
	t.Run("writes_what_is_held_and_leaves_the_writer_open", func(t *testing.T) {
		out := &record{}
		filter := NewFilter(out, known("made-up-value"))
		if _, err := filter.Write([]byte("token=made-up")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		if err := filter.Close(); err != nil {
			t.Fatalf("Close: got error %v, want none", err)
		}
		if got, want := out.text(), "token=made-up"; got != want {
			t.Errorf("after Close: got %q, want %q", got, want)
		}
		if out.closed {
			t.Error("the writer below was closed, want it left open")
		}
	})
	t.Run("second_close_does_nothing", func(t *testing.T) {
		out := &record{}
		filter := NewFilter(out, known("made-up-value"))
		if _, err := filter.Write([]byte("made-up-value made-")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		for i := range 3 {
			if err := filter.Close(); err != nil {
				t.Fatalf("Close %d: got error %v, want none", i+1, err)
			}
		}
		if got, want := out.text(), Redacted+" made-"; got != want {
			t.Errorf("after three calls of Close: got %q, want %q", got, want)
		}
	})
	t.Run("write_after_close_fails", func(t *testing.T) {
		out := &record{}
		filter := NewFilter(out, known("made-up-value"))
		if err := filter.Close(); err != nil {
			t.Fatalf("Close: got error %v, want none", err)
		}
		n, err := filter.Write([]byte("made-up-value"))
		if n != 0 || !errors.Is(err, ErrClosed) {
			t.Errorf("Write after Close: got %d and error %v, want 0 and ErrClosed", n, err)
		}
		if len(out.writes) != 0 {
			t.Errorf("writes to the writer below: got %q, want none", out.writes)
		}
	})
	t.Run("close_without_a_write", func(t *testing.T) {
		out := &record{}
		if err := NewFilter(out, &Set{}).Close(); err != nil {
			t.Fatalf("Close: got error %v, want none", err)
		}
		if len(out.writes) != 0 {
			t.Errorf("writes to the writer below: got %q, want none", out.writes)
		}
	})
}

func TestFilter_EmptyWrites(t *testing.T) {
	out := &record{}
	filter := NewFilter(out, known("made-up-value"))
	for _, part := range [][]byte{nil, {}, []byte("made-"), nil, {}, []byte("up-"), {}, []byte("value"), nil, {}} {
		n, err := filter.Write(part)
		if err != nil || n != len(part) {
			t.Fatalf("Write(%q): got %d and error %v, want %d and no error", part, n, err, len(part))
		}
	}
	if err := filter.Close(); err != nil {
		t.Fatalf("Close: got error %v, want none", err)
	}
	if got := out.text(); got != Redacted {
		t.Errorf("got %q, want %q", got, Redacted)
	}
	// The filter passes on what it has, in one write, and nothing else.
	if len(out.writes) != 1 {
		t.Errorf("writes to the writer below: got %q, want one write", out.writes)
	}
}

// failing is a writer that accepts a number of bytes and then fails.
type failing struct {
	room  int
	err   error
	calls int
	got   bytes.Buffer
}

func (f *failing) Write(p []byte) (int, error) {
	f.calls++
	if len(p) <= f.room {
		f.room -= len(p)
		f.got.Write(p)
		return len(p), nil
	}
	n := f.room
	f.room = 0
	f.got.Write(p[:n])
	return n, f.err
}

func TestFilter_ErrorOfTheWriterBelow(t *testing.T) {
	errFull := errors.New("the disk is full")
	t.Run("error_ends_the_filter", func(t *testing.T) {
		out := &failing{room: 4, err: errFull}
		filter := NewFilter(out, known("made-up-value"))
		if n, err := filter.Write([]byte("ok\n")); n != 3 || err != nil {
			t.Fatalf("first Write: got %d and error %v, want 3 and no error", n, err)
		}
		if n, err := filter.Write([]byte("token=made-up-value\n")); n != 0 || !errors.Is(err, errFull) {
			t.Errorf("Write to the failing writer: got %d and error %v, want 0 and the error of the writer", n, err)
		}
		calls := out.calls
		if n, err := filter.Write([]byte("more\n")); n != 0 || !errors.Is(err, errFull) {
			t.Errorf("Write after the error: got %d and error %v, want 0 and the error of the writer", n, err)
		}
		if err := filter.Close(); !errors.Is(err, errFull) {
			t.Errorf("Close after the error: got %v, want the error of the writer", err)
		}
		if out.calls != calls {
			t.Errorf("calls of the writer below after its error: got %d more, want none", out.calls-calls)
		}
		if found := shown(out.got.String(), []byte("made-up-value")); found != "" {
			t.Errorf("the writer below got %q, which shows %s", out.got.String(), found)
		}
	})
	t.Run("short_write_is_an_error", func(t *testing.T) {
		out := &failing{room: 2}
		filter := NewFilter(out, &Set{})
		if n, err := filter.Write([]byte("step 1\n")); n != 0 || !errors.Is(err, io.ErrShortWrite) {
			t.Errorf("Write: got %d and error %v, want 0 and io.ErrShortWrite", n, err)
		}
	})
	t.Run("error_at_close", func(t *testing.T) {
		out := &failing{room: 0, err: errFull}
		filter := NewFilter(out, known("made-up-value"))
		if n, err := filter.Write([]byte("made-up")); n != 7 || err != nil {
			t.Fatalf("Write of a beginning, which is held back: got %d and error %v, want 7 and no error", n, err)
		}
		if err := filter.Close(); !errors.Is(err, errFull) {
			t.Errorf("Close: got %v, want the error of the writer", err)
		}
		if err := filter.Close(); err != nil {
			t.Errorf("second Close: got %v, want none", err)
		}
	})
}

// Spec: SCT-028
func TestFilter_LongInput(t *testing.T) {
	const value = "made-up-value-of-a-long-stream"
	forms := []string{
		value,
		base64.StdEncoding.EncodeToString([]byte(value)),
		base64.RawURLEncoding.EncodeToString([]byte(value)),
	}
	g := &generator{state: 7}
	var input, want strings.Builder
	for line := 0; input.Len() < 3<<20; line++ {
		prefix := "line " + strconv.Itoa(line) + ": " + g.text(int(g.next()%120))
		input.WriteString(prefix)
		want.WriteString(prefix)
		if line%3 == 0 {
			input.WriteString(" token=" + forms[line%len(forms)])
			want.WriteString(" token=" + Redacted)
		}
		input.WriteString("\n")
		want.WriteString("\n")
	}
	set := known(value)
	for _, size := range []int{input.Len(), 1 << 20, 65536, 4096, 4095, 512, 61, 7} {
		t.Run("writes_of_"+strconv.Itoa(size), func(t *testing.T) {
			if got := filtered(t, set, chunks(input.String(), size)...); got != want.String() {
				t.Errorf("stream of %d bytes: got %d bytes that differ from the %d bytes wanted", input.Len(), len(got), want.Len())
			}
		})
	}
	t.Run("writes_of_1", func(t *testing.T) {
		part := input.String()[:128<<10]
		if got, want := filtered(t, set, chunks(part, 1)...), filtered(t, set, part); got != want {
			t.Errorf("stream of %d bytes: got %d bytes that differ from the %d bytes of one write", len(part), len(got), len(want))
		}
	})
}

// Spec: SCT-028
func TestFilter_LongValue(t *testing.T) {
	g := &generator{state: 64}
	value := string(g.bytes(64 << 10))
	set := known(value)
	lines := strings.Split(value, "\n")
	line := lines[len(lines)/2]
	if len(line) < MinLength {
		t.Fatalf("line of the value: got %d bytes, want one that is filtered", len(line))
	}
	input := "before " + value + " between " + base64.StdEncoding.EncodeToString([]byte(value)) +
		" line " + line + " cut " + value[:len(value)-1] + " after"
	// The value without its last byte is no value. Its lines are known
	// forms, so the expected text comes from the stream in one write.
	want := filtered(t, set, input)
	if !strings.HasPrefix(want, "before "+Redacted+" between "+Redacted+" line "+Redacted+" cut ") || !strings.HasSuffix(want, " after") {
		t.Fatalf("stream in one write: got %d bytes that do not have the wanted beginning and end", len(want))
	}
	if strings.Contains(want, line) {
		t.Error("stream in one write: got a line of the value, want it replaced")
	}
	for _, size := range []int{1 << 20, 65536, 4096, 1000, 13} {
		t.Run("writes_of_"+strconv.Itoa(size), func(t *testing.T) {
			if got := filtered(t, set, chunks(input, size)...); got != want {
				t.Errorf("got %d bytes that differ from the %d bytes of one write", len(got), len(want))
			}
		})
	}
}

// Spec: SCT-028
func TestFilter_ValueAddedLater(t *testing.T) {
	t.Run("filter_made_before_the_value", func(t *testing.T) {
		set := &Set{}
		out := &record{}
		filter := NewFilter(out, set)
		if _, err := filter.Write([]byte("a made-up-value\n")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		set.Add("token", New([]byte("made-up-value")))
		if _, err := filter.Write([]byte("b made-up-value\n")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		if got, want := out.text(), "a made-up-value\nb "+Redacted+"\n"; got != want {
			t.Errorf("got %q, want %q: the value is known from the moment it is added", got, want)
		}
	})
	t.Run("bytes_that_are_held_are_read_again", func(t *testing.T) {
		set := known("made-up-value")
		out := &record{}
		filter := NewFilter(out, set)
		if _, err := filter.Write([]byte("x made-up-")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		set.Add("other", New([]byte("de-up-other")))
		if _, err := filter.Write([]byte("other y")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		if got, want := out.text(), "x ma"+Redacted+" y"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("value_added_before_close", func(t *testing.T) {
		set := known("made-up-value")
		out := &record{}
		filter := NewFilter(out, set)
		if _, err := filter.Write([]byte("x made-up-val")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		set.Add("other", New([]byte("de-up-val")))
		if err := filter.Close(); err != nil {
			t.Fatalf("Close: got error %v, want none", err)
		}
		if got, want := out.text(), "x ma"+Redacted; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	// The Redacted that is written stands for a form that began before
	// the bytes that are held. The forms that are found again in them
	// end before the end of that part and do not shorten it.
	t.Run("value_added_after_a_replacement_of_forms_that_overlap", func(t *testing.T) {
		set := known("012345", "zzzzzzzzzz012345678", "89ABCD", "0123456789ABCDEFGHIJKLMNOP")
		out := &record{}
		filter := NewFilter(out, set)
		if _, err := filter.Write([]byte("zzzzzzzzzz0123456789ABCD")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		set.Add("other", New([]byte("another-value")))
		if _, err := filter.Write([]byte("xy")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		if got, want := out.text(), Redacted+"xy"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("value_added_after_a_replacement_that_can_still_grow", func(t *testing.T) {
		set := known("made-up", "made-up-value-long")
		out := &record{}
		filter := NewFilter(out, set)
		if _, err := filter.Write([]byte("x made-up-value")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		set.Add("other", New([]byte("another-value")))
		if _, err := filter.Write([]byte("-long y another-value")); err != nil {
			t.Fatalf("Write: got error %v, want none", err)
		}
		if got, want := out.text(), "x "+Redacted+" y "+Redacted; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// Spec: SCT-028
func TestSet_Add(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "value_that_is_filtered", value: "made-up-value", want: false},
		{name: "value_of_six_bytes", value: "sample", want: false},
		{name: "value_of_five_bytes", value: "sampl", want: true},
		{name: "value_of_one_byte", value: "x", want: true},
		{name: "no_value", value: "", want: false},
		{name: "lines_that_are_filtered", value: "first-line\nsecond-line\n", want: false},
		{name: "one_line_too_short", value: "first-line\nab\nsecond-line", want: true},
		{name: "every_line_too_short", value: "ab\ncd\nef", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set := &Set{}
			if got := set.Add("token", New([]byte(tt.value))); got != tt.want {
				t.Errorf("Add(%q): got %t, want %t", tt.value, got, tt.want)
			}
			if set.Add("token", New([]byte(tt.value))) {
				t.Errorf("second Add(%q) for the same secret: got true, want false", tt.value)
			}
			if got := set.Add("other", New([]byte(tt.value))); got != tt.want {
				t.Errorf("Add(%q) for another secret: got %t, want %t", tt.value, got, tt.want)
			}
		})
	}
	t.Run("zero_set_is_ready", func(t *testing.T) {
		var set Set
		if got := filtered(t, &set, "nothing is known\n"); got != "nothing is known\n" {
			t.Errorf("filter of the zero Set: got %q, want the text unchanged", got)
		}
	})
}

// Several streams share one set, and a value is added while they are
// written. The test is one for the race detector as well.
//
// Spec: SCT-028
func TestFilter_ConcurrentUse(t *testing.T) {
	const (
		value   = "made-up-value"
		streams = 8
		lines   = 300
	)
	set := known(value)
	outs := make([]bytes.Buffer, streams)
	shared := &bytes.Buffer{}
	together := NewFilter(shared, set)
	var group sync.WaitGroup
	for i := range streams {
		group.Go(func() {
			own := NewFilter(&outs[i], set)
			for line := range lines {
				text := fmt.Sprintf("stream %d line %d token=%s end\n", i, line, value)
				// The own stream arrives in parts, the shared one in
				// whole lines.
				for _, part := range chunks(text, 5+i) {
					if _, err := own.Write([]byte(part)); err != nil {
						t.Errorf("Write to stream %d: got error %v, want none", i, err)
						return
					}
				}
				if _, err := together.Write([]byte(text)); err != nil {
					t.Errorf("Write to the shared stream: got error %v, want none", err)
					return
				}
			}
			if err := own.Close(); err != nil {
				t.Errorf("Close of stream %d: got error %v, want none", i, err)
			}
		})
	}
	group.Go(func() {
		for i := range 50 {
			set.Add("late_"+strconv.Itoa(i), New([]byte("late-made-up-"+strconv.Itoa(i))))
		}
	})
	group.Wait()
	if err := together.Close(); err != nil {
		t.Fatalf("Close of the shared stream: got error %v, want none", err)
	}
	for i := range streams {
		var want strings.Builder
		for line := range lines {
			fmt.Fprintf(&want, "stream %d line %d token=%s end\n", i, line, Redacted)
		}
		if got := outs[i].String(); got != want.String() {
			t.Errorf("stream %d: got %d bytes that differ from the %d bytes wanted", i, len(got), want.Len())
		}
	}
	got := shared.String()
	if strings.Contains(got, value) {
		t.Error("shared stream: got the value, want it replaced in every line")
	}
	if count := strings.Count(got, "token="+Redacted+" end\n"); count != streams*lines {
		t.Errorf("shared stream: got %d whole lines with the replacement, want %d", count, streams*lines)
	}
}

// Cases SCT-028-6 to SCT-028-8 at the level of the filter: the forms in
// which the JSON output of Docker, a URL and form data hold a value, the
// lines that frame a key file, and a value above the limit for every
// form.
//
// Spec: SCT-028
func TestFilter_FurtherForms(t *testing.T) {
	const value = "p<ss w&rd>/1"
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "json_as_docker_writes_it",
			input: `{"message":"invalid reference format: p<ss w&rd>/1"}` + "\n",
			want:  `{"message":"invalid reference format: ` + Redacted + `"}` + "\n",
		},
		{name: "percent_encoding_with_lower_case_digits", input: "GET /?token=p%3css%20w%26rd%3e%2f1 HTTP/1.1\n", want: "GET /?token=" + Redacted + " HTTP/1.1\n"},
		{name: "form_data_with_a_plus_for_the_space", input: "token=p%3Css+w%26rd%3E%2F1&x=1\n", want: "token=" + Redacted + "&x=1\n"},
		{name: "form_data_with_lower_case_digits", input: "token=p%3css+w%26rd%3e%2f1&x=1\n", want: "token=" + Redacted + "&x=1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkSplits(t, known(value), tt.input, tt.want)
		})
	}

	// A Docker that was built with a Go before 1.22 writes a backspace
	// and a form feed as \u0008 and \u000c (F-1201), with and without the
	// further escapes of the encoder. The short forms stay known, and a
	// value without either character has no long form.
	t.Run("json_as_an_older_docker_writes_it", func(t *testing.T) {
		const controls = "p<ss\bw&rd\f/1"
		set := known(controls)
		for _, form := range []string{
			`p<ss\u0008w&rd\u000c/1`,
			`p<ss\u0008w&rd\u000c/1`,
			`p<ss\bw&rd\f/1`,
			`p<ss\bw&rd\f/1`,
		} {
			checkSplits(t, set, `{"message":"`+form+`"}`+"\n", `{"message":"`+Redacted+`"}`+"\n")
		}
		forms, _ := formsOf([]byte(value))
		for _, form := range forms {
			if bytes.Contains(form, []byte(`\u0008`)) || bytes.Contains(form, []byte(`\u000c`)) {
				t.Errorf("forms of %q: got %q, want no long escape for a value without a control character", value, form)
			}
		}
	})

	// SCT-028-7: the lines that frame a key file stay in unrelated
	// output, and the body is replaced.
	t.Run("lines_that_frame_a_key_file", func(t *testing.T) {
		key := keyOfLines(27)
		lines := strings.Split(key, "\n")
		other := lines[0] + "\nanother-body-that-is-no-secret\n" + lines[len(lines)-1] + "\n"
		checkSplits(t, known(key), other, other)
	})

	// SCT-028-8: of a value above the limit, the value, its base64
	// encoding in the standard alphabet and its lines are replaced, and
	// its percent-encoded form is not prepared.
	t.Run("value_above_the_limit", func(t *testing.T) {
		line := strings.Repeat("made up/", 8)
		large := strings.Repeat(line+"\n", LargeValue/len(line)+1)
		set := known(large)
		for _, form := range []string{large, base64.StdEncoding.EncodeToString([]byte(large)), line} {
			if got, want := filtered(t, set, "> "+form+" <\n"), "> "+Redacted+" <\n"; got != want {
				t.Errorf("a form of %d bytes of the large value: got %d bytes, want %q", len(form), len(got), want)
			}
		}
		encoded := string(percentEncode([]byte(line)))
		if got, want := filtered(t, set, "> "+encoded+" <\n"), "> "+encoded+" <\n"; got != want {
			t.Errorf("the percent-encoded form of a line of the large value: got %q, want %q: the form is not prepared", got, want)
		}
	})
}
