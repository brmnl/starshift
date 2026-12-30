package state

import (
	"bytes"
	"errors"
	"testing"
)

// fuzzFormat fuzzes the decoder of one format. A decoder never panics and
// returns one of its two errors. A file that it accepts is encoded again,
// keeps every member, and the encoding is stable.
func fuzzFormat(f *testing.F, name string) {
	f.Helper()
	var selected format
	for _, candidate := range formats() {
		if candidate.name == name {
			selected = candidate
		}
	}
	if selected.recode == nil {
		f.Fatalf("no format %q", name)
	}
	for _, directory := range []string{"design", "unknown", "golden"} {
		f.Add(readFixture(f, directory, selected.fixture()))
	}
	for _, seed := range []string{
		``, `{}`, `null`, `[]`, `{"format": 1}`, `{"format": 2}`, `{"format": 1e400}`, `{"format": 1, "format": 2}`,
		`{"format": 1, "": {"": [null]}}`, "{\"format\": 1, \"\xff\": \"\xff\"}", `{"format":1,"scope":["a"],"services":{"a":{}}}`,
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		encoded, err := selected.recode("file", data)
		if err != nil {
			var unreadable *UnreadableError
			var unsupported *UnsupportedFormatError
			if !errors.As(err, &unreadable) && !errors.As(err, &unsupported) {
				t.Fatalf("got the error %v, want an UnreadableError or an UnsupportedFormatError", err)
			}
			return
		}
		if !keptAll(data, encoded) {
			t.Fatalf("got\n%s\nwant every member of\n%s", encoded, data)
		}
		again, err := selected.recode("file", encoded)
		if err != nil {
			t.Fatalf("decode what was encoded: got %v, want no error", err)
		}
		if !bytes.Equal(again, encoded) {
			t.Fatalf("second encoding: got\n%s\nwant the first encoding\n%s", again, encoded)
		}
	})
}

// Spec: STA-004, STA-005, DST-027
func FuzzDecodeVersion(f *testing.F) { fuzzFormat(f, "version") }

// Spec: STA-004, STA-005, DST-027
func FuzzDecodeRelease(f *testing.F) { fuzzFormat(f, "release") }

// Spec: STA-004, STA-005, DST-027
func FuzzDecodeService(f *testing.F) { fuzzFormat(f, "service") }

// Spec: STA-004, STA-005, DST-027
func FuzzDecodeStateful(f *testing.F) { fuzzFormat(f, "stateful") }

// Spec: STA-004, STA-005, DST-027
func FuzzDecodeGate(f *testing.F) { fuzzFormat(f, "gate") }

// Spec: STA-005, DST-027
func FuzzDecodeAuditEntry(f *testing.F) { fuzzFormat(f, "audit") }

// Spec: STA-001
func FuzzParseReleaseFile(f *testing.F) {
	for _, seed := range []string{
		"7-20261229-143015-3f9a1c2b.json", "", "0-20261229-143015-3f9a1c2b.json", "07-20261229-143015-3f9a1c2b.json",
		"../7-20261229-143015-3f9a1c2b.json", "7-20261229-143015-3f9a1c2b.json.tmp", "18446744073709551616-20261229-143015-3f9a1c2b.json",
	} {
		f.Add(seed)
	}
	n, err := NewNamespace("shop", "production")
	if err != nil {
		f.Fatalf("NewNamespace: got %v, want no error", err)
	}
	f.Fuzz(func(t *testing.T, name string) {
		seq, release, ok := ParseReleaseFile(name)
		if !ok {
			if seq != 0 || release != "" {
				t.Fatalf("ParseReleaseFile(%q): got %d and %q for a refused name, want zero values", name, seq, release)
			}
			return
		}
		// A name that is accepted is the name that the layout gives.
		file, err := n.ReleaseFile(seq, release)
		if err != nil || file != n.ReleasesDir()+"/"+name {
			t.Fatalf("ParseReleaseFile(%q): got %d and %q, which give the file %q and %v", name, seq, release, file, err)
		}
	})
}
