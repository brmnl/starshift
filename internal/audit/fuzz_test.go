package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// accepting is a runner that starts no script. It keeps the values that
// it was given and reports success, so that a test learns whether the
// package of the scripts takes a line.
type accepting struct {
	values *[]byte
}

func (r accepting) Run(_ context.Context, _ script.Script, values []byte) (script.Output, error) {
	*r.values = values
	return script.Output{Stdout: []byte("starshift done\n")}, nil
}

// checkLine fails the test unless a line is one entry as the fixed script
// takes it, and returns the entry that it decodes to.
func checkLine(t *testing.T, line []byte) state.AuditEntry {
	t.Helper()
	if len(line) > script.MaxAuditLine {
		t.Fatalf("got a line of %d bytes, want at most %d", len(line), script.MaxAuditLine)
	}
	if !bytes.HasPrefix(line, []byte(script.AuditZeroTime)) || !bytes.HasSuffix(line, []byte("}\n")) {
		t.Fatalf("got the line %q, want one object that starts with the zero time and ends with a line feed", line)
	}
	if bytes.Count(line, []byte("\n")) != 1 || !utf8.Valid(line) {
		t.Fatalf("got the line %q, want exactly one line of valid text", line)
	}
	for _, c := range line[:len(line)-1] {
		if c < 0x20 || c == 0x7f {
			t.Fatalf("got the control character %#x in the line %q, want none", c, line)
		}
	}
	var sent []byte
	if err := (script.AuditLog{Root: state.Dir}).Append(t.Context(), accepting{values: &sent}, line); err != nil {
		t.Fatalf("Append of the line %q: got %v, want it taken", line, err)
	}
	if want := state.Dir + "\x0025\x00" + string(line) + "\x00"; string(sent) != want {
		t.Fatalf("values of the script: got %q, want %q", sent, want)
	}
	entry, err := state.DecodeAuditEntry(state.AuditFile, line)
	if err != nil {
		t.Fatalf("decode the line %q: got %v, want no error", line, err)
	}
	again, err := entry.Line()
	if err != nil || !bytes.Equal(again, line) {
		t.Fatalf("second encoding: got %q and %v, want the line %q", again, err, line)
	}
	return entry
}

// The encoding of an entry from hostile values: a value is refused with
// the name of its field, or the line is exactly one entry that the fixed
// script takes and that decodes to the value as it was given. A long list
// is cut from its end and never makes the line longer than its limit.
//
// Spec: STA-025, SEC-017
func FuzzEncode(f *testing.F) {
	for _, text := range hostileTexts() {
		f.Add(text, uint16(0))
		f.Add(text, uint16(700))
	}
	for _, text := range canaries() {
		f.Add(text, uint16(3))
	}
	for _, text := range []string{
		"ana@laptop", "deploy", "web", "web1", operation, release, "1.0.0", "migrate", "-", "7c1d0a9b8e7f", "pgdata",
		"completed", "rerun", "succeeded", "exited", "lock.held", "notify", "post-build[2]", "run", "server exec",
	} {
		f.Add(text, uint16(40))
	}
	f.Fuzz(func(t *testing.T, text string, count uint16) {
		// A list of valid names before the value, so that an accepted value
		// may be cut away with the end of its list.
		filled := make([]string, count)
		for n := range filled {
			filled[n] = fmt.Sprintf("name-%d", n)
		}
		for field, attempt := range attempts(t, text) {
			// A kind that exists may need fields that a deployment has not.
			if field == "kind" && Kind(text).valid() {
				continue
			}
			lists := map[string]*[]string{
				"servers": &attempt.operation.Servers, "services": &attempt.operation.Services, "volumes": &attempt.operation.Volumes,
			}
			if attempt.result != nil {
				lists["skipped_hooks"] = &attempt.result.SkippedHooks
			}
			given := []string(nil)
			if list, ok := lists[field]; ok {
				*list = append(slices.Clone(filled), *list...)
				given = *list
			}
			event := state.EventStart
			if attempt.result != nil {
				event = state.EventEnd
			}
			account := attempt.server(Server{Account: "deploy"}).Account

			line, err := encode(attempt.operation, account, event, attempt.result)
			if err != nil {
				var refused *FieldError
				if !errors.As(err, &refused) || refused.Field != field {
					t.Fatalf("field %q: got %v, want a FieldError for the field", field, err)
				}
				// The message is a function of the field alone, so it
				// cannot hold the value. A search for the value in the
				// message would also match a value that happens to be a
				// piece of the fixed wording.
				if want := (&FieldError{Field: field}).Error(); err.Error() != want {
					t.Fatalf("field %q: got the message %q, want %q, which names the field and nothing of the value", field, err, want)
				}
				continue
			}
			entry := checkLine(t, line)
			if given == nil {
				if !holds(entry, field, text) {
					t.Fatalf("field %q: got the entry %+v, want the value %q in its field", field, entry, text)
				}
				continue
			}
			// The list of the entry is the given list, or its beginning.
			got := map[string][]string{
				"servers": entry.Servers, "services": entry.Services, "volumes": entry.Volumes, "skipped_hooks": entry.SkippedHooks,
			}[field]
			if len(got) > len(given) || !slices.Equal(got, given[:len(got)]) {
				t.Fatalf("field %q: got a list of %d names that is not the beginning of the %d given", field, len(got), len(given))
			}
			if len(got) < len(given) && len(line)+len(given[len(got)])+3 <= script.MaxAuditLine {
				t.Fatalf("field %q: got a line of %d bytes without the next name, which fits", field, len(line))
			}
		}
	})
}

// The reader of the two files: every line is an entry or is counted as
// skipped, whatever the files hold, and an entry that was read is written
// again as a line that reads the same.
//
// Spec: STA-005
func FuzzRead(f *testing.F) {
	seeds := []string{
		"", "\n", "\n\n", designStart, designStart + "\n", designStart + "\n" + designEnd + "\n",
		designStart[:100], designStart + "\n" + designEnd[:50], "{}\n[]\nnull\n", "\x00\xff\n" + designEnd + "\r\n",
		strings.Replace(designStart, `"kind":"deploy"`, `"kind":"teleport","beam":{"width":3}`, 1) + "\n",
		designStart + designStart + "\n", strings.Repeat("a", 5000) + "\n" + designStart,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed), []byte(designEnd+"\n"))
		f.Add([]byte(designStart+"\n"), []byte(seed))
	}
	f.Fuzz(func(t *testing.T, earlier, current []byte) {
		var log Log
		log.add(state.EarlierAuditFile, earlier)
		first := len(log.Entries)
		log.add(state.AuditFile, current)

		lines := 0
		for _, content := range [][]byte{earlier, current} {
			lines += bytes.Count(content, []byte("\n"))
			if len(content) > 0 && content[len(content)-1] != '\n' {
				lines++
			}
		}
		if len(log.Entries)+log.Skipped != lines {
			t.Fatalf("got %d entries and %d skipped lines, want %d lines in all", len(log.Entries), log.Skipped, lines)
		}
		for n, entry := range log.Entries {
			line, err := entry.Line()
			if err != nil || bytes.Count(line, []byte("\n")) != 1 {
				t.Fatalf("entry %d: got the line %q and %v, want one line", n, line, err)
			}
			var again Log
			again.add(state.AuditFile, line)
			if len(again.Entries) != 1 || again.Skipped != 0 || again.Entries[0].Operation != entry.Operation || again.Entries[0].Event != entry.Event {
				t.Fatalf("entry %d: got %+v from its own line %q, want the entry", n, again, line)
			}
		}
		// The entries of the earlier generation come first.
		var onlyEarlier Log
		onlyEarlier.add(state.EarlierAuditFile, earlier)
		if len(onlyEarlier.Entries) != first {
			t.Fatalf("got %d entries of the earlier generation, want %d", first, len(onlyEarlier.Entries))
		}
	})
}
