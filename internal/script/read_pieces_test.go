package script

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// served is a runner that answers the script that reads a file as the
// script does, from a content that a test holds in memory. A test changes
// the content between two runs, or changes an answer, and so stands for a
// file that is replaced and for a server that answers wrongly.
type served struct {
	t *testing.T
	// content is the file. missing states that it does not exist.
	content []byte
	missing bool
	// before runs before the answer to each run, with the number of the
	// run, from 0.
	before func(run int)
	// alter changes the answer to a run before it is sent.
	alter func(run int, answer *piece)

	// offsets holds the offset of each run, in the order of the runs.
	offsets []int
	// digest is the digest of the content that hashed holds, so that a
	// large content is hashed once for all the runs that leave it as it
	// is. A test replaces the content and never changes its bytes.
	hashed []byte
	digest string
}

func (s *served) Run(_ context.Context, script Script, values []byte) (Output, error) {
	fields := strings.Split(string(values), "\x00")
	if script.name != StateRead().name || len(fields) != 5 || fields[4] != "" {
		s.t.Errorf("run: got the script %s with %d values, want state-read with four", script.name, len(fields)-1)
		return Output{}, errors.New("the stand-in answers the script that reads a file only")
	}
	offset, offsetErr := strconv.Atoi(fields[2])
	length, lengthErr := strconv.Atoi(fields[3])
	if offsetErr != nil || lengthErr != nil || offset < 0 || length != MaxRead {
		s.t.Errorf("run: got the offset %q and the length %q, want an offset and the length of one piece", fields[2], fields[3])
		return Output{}, errors.New("the stand-in was asked for no piece")
	}
	run := len(s.offsets)
	s.offsets = append(s.offsets, offset)
	if s.before != nil {
		s.before(run)
	}
	if s.missing {
		return Output{Status: statusMissing, Stdout: []byte("starshift missing\n")}, nil
	}
	if s.digest == "" || len(s.hashed) != len(s.content) || (len(s.content) > 0 && &s.hashed[0] != &s.content[0]) {
		s.hashed, s.digest = s.content, digestOfContent(string(s.content))
	}
	size := len(s.content)
	answer := piece{size: size, digest: s.digest, data: s.content[min(offset, size):min(offset+length, size)]}
	if s.alter != nil {
		s.alter(run, &answer)
	}
	return Output{Stdout: []byte(pieceOutput(answer.size, answer.digest, string(answer.data)))}, nil
}

// A file is put together from its pieces, one run for each, and only
// when every piece states the same file and the whole has the stated
// digest. A file that is replaced between two pieces is read again from
// its start, a bounded number of times. A server that sends wrong or
// endless data gets a bounded number of runs and no content is returned.
//
// Spec: STA-001
func TestReader_PutsAFileTogetherFromItsPieces(t *testing.T) {
	t.Parallel()
	const path = "projects/shop/production/releases/7-20261229-143015-3f9a1c2b.json"
	three := []byte(allBytes(2*MaxRead + 1000))
	other := []byte(strings.Repeat("b", 2*MaxRead+1000))
	short := []byte("replaced by a file of one piece")
	tests := []struct {
		name string
		// content is the file at the start.
		content []byte
		before  func(s *served, run int)
		alter   func(run int, answer *piece)
		// want describes the error, or is empty for a read that returns
		// wantContent.
		want        string
		wantContent []byte
		// wantOffsets are the offsets of the runs, in their order.
		wantOffsets []int
	}{
		{
			name: "empty_file", content: nil,
			wantContent: []byte{}, wantOffsets: []int{0},
		},
		{
			name: "one_piece", content: []byte(allBytes(MaxRead)),
			wantContent: []byte(allBytes(MaxRead)), wantOffsets: []int{0},
		},
		{
			name: "three_pieces", content: three,
			wantContent: three, wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "replaced_once_by_a_file_of_another_size", content: three,
			before: func(s *served, run int) {
				if run == 1 {
					s.content = short
				}
			},
			wantContent: short, wantOffsets: []int{0, MaxRead, 0},
		},
		{
			name: "replaced_once_by_a_file_of_the_same_size", content: three,
			before: func(s *served, run int) {
				if run == 2 {
					s.content = other
				}
			},
			wantContent: other, wantOffsets: []int{0, MaxRead, 2 * MaxRead, 0, MaxRead, 2 * MaxRead},
		},
		{
			name: "replaced_in_every_attempt", content: three,
			before: func(s *served, run int) {
				// Every second run finds a file with one byte more.
				if run%2 == 1 {
					s.content = append(bytes.Clone(s.content), 'x')
				}
			},
			want: "changed " + path + " 3", wantOffsets: []int{0, MaxRead, 0, MaxRead, 0, MaxRead},
		},
		{
			name: "removed_between_two_pieces", content: three,
			before: func(s *served, run int) {
				s.missing = run == 1
			},
			want: "missing " + path, wantOffsets: []int{0, MaxRead},
		},
		{
			name: "digest_of_another_file_in_every_piece", content: three,
			alter: func(_ int, answer *piece) {
				answer.digest = digestOfContent("another file")
			},
			want: "digest " + path, wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "one_byte_of_a_piece_changed", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.data = bytes.Clone(answer.data)
					answer.data[100] ^= 1
				}
			},
			want: "digest " + path, wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "the_first_piece_again_in_place_of_the_second", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.data = three[:MaxRead]
				}
			},
			want: "digest " + path, wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "size_above_the_bound", content: three,
			alter: func(_ int, answer *piece) {
				answer.size = MaxFile + 1
			},
			want: "large " + path + " " + strconv.Itoa(MaxFile), wantOffsets: []int{0},
		},
		{
			name: "size_above_the_bound_in_a_later_piece", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.size = MaxFile + 1
				}
			},
			want: "large " + path + " " + strconv.Itoa(MaxFile), wantOffsets: []int{0, MaxRead},
		},
		{
			name: "first_piece_shorter_than_asked", content: three,
			alter: func(run int, answer *piece) {
				if run == 0 {
					answer.data = answer.data[:MaxRead-1]
				}
			},
			want: "failed shell", wantOffsets: []int{0},
		},
		{
			name: "middle_piece_shorter_than_asked", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.data = answer.data[:10]
				}
			},
			want: "failed shell", wantOffsets: []int{0, MaxRead},
		},
		{
			name: "empty_piece_in_the_middle", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.data = nil
				}
			},
			want: "failed shell", wantOffsets: []int{0, MaxRead},
		},
		{
			name: "piece_longer_than_asked", content: three,
			alter: func(run int, answer *piece) {
				if run == 1 {
					answer.data = append(bytes.Clone(answer.data), 'x')
				}
			},
			want: "failed shell", wantOffsets: []int{0, MaxRead},
		},
		{
			name: "last_piece_longer_than_the_size_leaves", content: three,
			alter: func(run int, answer *piece) {
				if run == 2 {
					answer.data = append(bytes.Clone(answer.data), 'x')
				}
			},
			want: "failed shell", wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "last_piece_shorter_than_the_size_leaves", content: three,
			alter: func(run int, answer *piece) {
				if run == 2 {
					answer.data = answer.data[:999]
				}
			},
			want: "failed shell", wantOffsets: []int{0, MaxRead, 2 * MaxRead},
		},
		{
			name: "a_size_that_grows_with_every_piece", content: three,
			alter: func(run int, answer *piece) {
				answer.size += run * MaxRead
			},
			want: "changed " + path + " 3", wantOffsets: []int{0, MaxRead, 0, MaxRead, 0, MaxRead},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			server := &served{t: t, content: tt.content, alter: tt.alter}
			if tt.before != nil {
				server.before = func(run int) { tt.before(server, run) }
			}
			r := Reader{Runner: server, Root: "/var/lib/starshift"}
			content, err := r.ReadFile(t.Context(), path)
			if got := describe(err); got != tt.want {
				t.Errorf("ReadFile: got %q (%v), want %q", got, err, tt.want)
			}
			if tt.want != "" && content != nil {
				t.Errorf("ReadFile: got %d bytes with an error, want no content", len(content))
			}
			if tt.want == "" && !bytes.Equal(content, tt.wantContent) {
				t.Errorf("ReadFile: got %d bytes %.40q, want the %d bytes %.40q", len(content), content, len(tt.wantContent), tt.wantContent)
			}
			if !slices.Equal(server.offsets, tt.wantOffsets) {
				t.Errorf("offsets of the runs: got %v, want %v", server.offsets, tt.wantOffsets)
			}
		})
	}
}

// A file of exactly the bound is read, in the number of pieces that the
// bound and the size of a piece give. A server that states this size and
// sends data without end gets that number of runs and no more, and
// nothing is returned.
//
// Spec: STA-001
func TestReader_ReadsUpToTheBound(t *testing.T) {
	t.Parallel()
	const pieces = (MaxFile + MaxRead - 1) / MaxRead
	whole := []byte(allBytes(MaxFile))

	server := &served{t: t, content: whole}
	content, err := Reader{Runner: server, Root: "/var/lib/starshift"}.ReadFile(t.Context(), "record")
	if err != nil || !bytes.Equal(content, whole) {
		t.Errorf("ReadFile of a file of the bound: got %d bytes and %v, want its %d bytes and no error", len(content), err, MaxFile)
	}
	if len(server.offsets) != pieces || pieces != 274 {
		t.Errorf("runs for a file of the bound: got %d, want %d, which the comment of MaxFile states as 274", len(server.offsets), pieces)
	}

	endless := &served{t: t, content: whole, alter: func(_ int, answer *piece) {
		// Every piece holds the start of the file, whatever the offset
		// is.
		answer.data = whole[:len(answer.data)]
	}}
	content, err = Reader{Runner: endless, Root: "/var/lib/starshift"}.ReadFile(t.Context(), "record")
	if got := describe(err); got != "digest record" || content != nil {
		t.Errorf("ReadFile from a server that sends without end: got %d bytes and %q (%v), want no content and a DigestError", len(content), got, err)
	}
	if len(endless.offsets) != pieces {
		t.Errorf("runs for a server that sends without end: got %d, want %d", len(endless.offsets), pieces)
	}
}

// sparse creates a file of the fixture that has a size and holds no
// data: every byte of it reads as zero.
func (f *fixture) sparse(path string, size int64) {
	f.t.Helper()
	file, err := f.files.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatalf("create %s: got %v, want no error", path, err)
	}
	err = file.Truncate(size)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		f.t.Fatalf("give %s its size: got %v, want no error", path, err)
	}
}

// The script reads a file of exactly the bound and refuses one that has
// one byte more, or far more, without reading it.
//
// Spec: STA-001
func TestReadScript_Bound(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.sparse("bound", MaxFile)
	f.sparse("above", MaxFile+1)
	f.sparse("far", 16<<30)
	r := f.reader()

	for _, name := range []string{"above", "far"} {
		content, err := r.ReadFile(t.Context(), name)
		if got, want := describe(err), "large "+name+" "+strconv.Itoa(MaxFile); got != want || content != nil {
			t.Errorf("ReadFile of %s: got %d bytes and %q (%v), want no content and %q", name, len(content), got, err, want)
		}
	}

	zeros := make([]byte, MaxFile)
	digest := digestOfContent(string(zeros))
	for _, tt := range []struct {
		name   string
		offset int
		want   int
	}{
		{name: "first_piece", offset: 0, want: MaxRead},
		{name: "last_piece", offset: MaxFile - 100, want: 100},
		{name: "at_the_end", offset: MaxFile, want: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.readPiece(t.Context(), "bound", tt.offset)
			if err != nil {
				t.Fatalf("piece at %d: got %v, want no error", tt.offset, err)
			}
			if got.size != MaxFile || got.digest != digest || !bytes.Equal(got.data, zeros[:tt.want]) {
				t.Errorf("piece at %d: got the size %d, the digest %s and %d bytes, want %d, %s and %d bytes of zero", tt.offset, got.size, got.digest, len(got.data), MaxFile, digest, tt.want)
			}
		})
	}
}

// runRead runs the script that reads a file once, with an offset and a
// length as they are.
func (f *fixture) runRead(runner Runner, path, offset, length string) Output {
	f.t.Helper()
	values, err := frame(f.root, path, offset, length)
	if err != nil {
		f.t.Fatalf("frame the values: got %v, want no error", err)
	}
	out, err := runner.Run(f.t.Context(), StateRead(), values)
	if err != nil {
		f.t.Fatalf("run the script: got %v, want a script that runs to its end", err)
	}
	return out
}

// One run returns the bytes from the offset on, at most as many as the
// length states, with the size and the digest of the whole file.
//
// Spec: STA-001
func TestReadScript_Piece(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	content := allBytes(100000)
	f.write("record", content)
	f.write("empty", "")
	before := f.snapshot()
	runner := LocalRunner{Path: os.Getenv("PATH")}

	tests := []struct {
		name   string
		path   string
		offset string
		length string
		want   string
	}{
		{name: "from_the_start", path: "record", offset: "0", length: "61440", want: content[:61440]},
		{name: "one_byte", path: "record", offset: "0", length: "1", want: content[:1]},
		{name: "inside", path: "record", offset: "777", length: "1000", want: content[777:1777]},
		{name: "to_the_end", path: "record", offset: "61440", length: "61440", want: content[61440:]},
		{name: "last_byte", path: "record", offset: "99999", length: "61440", want: content[99999:]},
		{name: "at_the_end", path: "record", offset: "100000", length: "61440", want: ""},
		{name: "beyond_the_end", path: "record", offset: "100001", length: "61440", want: ""},
		{name: "greatest_offset", path: "record", offset: "99999999", length: "61440", want: ""},
		{name: "empty_file", path: "empty", offset: "0", length: "61440", want: ""},
		{name: "empty_file_beyond_the_end", path: "empty", offset: "5", length: "1", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			whole, _ := f.read(tt.path)
			out := f.runRead(runner, tt.path, tt.offset, tt.length)
			if want := pieceOutput(len(whole), digestOfContent(whole), tt.want); out.Status != 0 || string(out.Stdout) != want {
				t.Errorf("got the status %d and %d bytes %.120q (%q), want 0 and %d bytes %.120q", out.Status, len(out.Stdout), out.Stdout, out.Stderr, len(want), want)
			}
		})
	}
	f.unchanged(before)
}

// An offset or a length that is no number in its range starts no
// utility: the script reports its values as malformed, and no value is
// evaluated.
//
// Spec: HST-036, SEC-015
func TestReadScript_RefusesOffsetsAndLengths(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.write("record", "content")
	before := f.snapshot()
	// Without a utility on the search path, a script that went on would
	// fail in another way.
	runner := LocalRunner{Path: toolDir(t, "bash")}

	tests := []struct {
		name   string
		offset string
		length string
	}{
		{name: "empty_offset", offset: "", length: "61440"},
		{name: "empty_length", offset: "0", length: ""},
		{name: "negative_offset", offset: "-1", length: "61440"},
		{name: "negative_length", offset: "0", length: "-1"},
		{name: "offset_with_a_leading_zero", offset: "01", length: "61440"},
		{name: "length_with_a_leading_zero", offset: "0", length: "0100"},
		{name: "offset_of_nine_digits", offset: "100000000", length: "61440"},
		{name: "length_of_zero", offset: "0", length: "0"},
		{name: "length_above_a_piece", offset: "0", length: "61441"},
		{name: "length_of_six_digits", offset: "0", length: "100000"},
		{name: "offset_with_a_sign", offset: "+1", length: "61440"},
		{name: "offset_in_another_base", offset: "0x10", length: "61440"},
		{name: "length_in_another_base", offset: "0", length: "16#ff"},
		{name: "offset_with_a_blank", offset: "1 ", length: "61440"},
		{name: "length_with_a_line_feed", offset: "0", length: "1\n2"},
		{name: "offset_with_a_fraction", offset: "1.5", length: "61440"},
		{name: "offset_of_digits_outside_ascii", offset: "１２", length: "61440"},
		{name: "offset_that_is_a_command", offset: "$(touch marker)", length: "61440"},
		{name: "length_that_is_a_command", offset: "0", length: "`touch marker`"},
		{name: "offset_that_is_an_expression", offset: "a[$(touch marker)]", length: "61440"},
		{name: "length_that_is_an_expression", offset: "0", length: "x[$(touch marker)]"},
		{name: "offset_that_ends_a_command", offset: "1; touch marker", length: "61440"},
		{name: "length_that_is_an_option", offset: "0", length: "--help"},
		{name: "offset_that_names_a_variable", offset: "PATH", length: "61440"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := f.runRead(runner, "record", tt.offset, tt.length)
			if out.Status != statusMalformed || string(out.Stdout) != "starshift malformed\n" {
				t.Errorf("got the status %d and %q (%q), want %d and the line malformed", out.Status, out.Stdout, out.Stderr, statusMalformed)
			}
		})
	}
	f.unchanged(before)
}

// The size, the digest and the piece of one run belong to one file, also
// when the file is replaced while the script runs. The caller then finds
// the replacement by the next piece and reads the new file.
//
// Spec: STA-001
func TestReadScript_OneFileAlsoWhenItIsReplaced(t *testing.T) {
	t.Parallel()
	for _, utility := range []string{"wc", "sha256sum", "tail"} {
		t.Run("replaced_before_"+utility, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			former, next := allBytes(MaxRead+7), "the file that replaced it"
			f.write("record", former)
			f.write("next", next)
			found, err := exec.LookPath(utility)
			if err != nil {
				t.Fatalf("find %s: got %v, want no error", utility, err)
			}
			// The stand-in replaces the file as a write does, by a rename,
			// and then runs the real program. Its working directory is the
			// state directory, which the script entered.
			replacing := standIn(t, utility, "#!/bin/sh\nif [ -e next ]; then mv -f -- next record || exit 1; fi\nexec "+found+" \"$@\"\n")
			runner := LocalRunner{Path: searchPath(replacing)}

			out := f.runRead(runner, "record", "0", strconv.Itoa(MaxRead))
			if want := pieceOutput(len(former), digestOfContent(former), former[:MaxRead]); out.Status != 0 || string(out.Stdout) != want {
				t.Errorf("run during which the file was replaced: got the status %d and %d bytes %.120q (%q), want the size, the digest and the first piece of the former file", out.Status, len(out.Stdout), out.Stdout, out.Stderr)
			}
			if now, _ := f.read("record"); now != next {
				t.Fatalf("file after the run: got %d bytes, want the file that replaced it", len(now))
			}

			f.write("record", former)
			f.write("next", next)
			got, err := Reader{Runner: runner, Root: f.root}.ReadFile(t.Context(), "record")
			if err != nil || string(got) != next {
				t.Errorf("ReadFile of a file that is replaced after its first piece: got %d bytes and %v, want the file that replaced it and no error", len(got), err)
			}
		})
	}
}
