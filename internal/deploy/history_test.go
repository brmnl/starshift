package deploy

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// snapshot returns every entry of the state directory of the world with
// its kind, its size and its modification time, so that a test finds out
// whether a read changed anything.
func (w *world) snapshot() []string {
	w.tb.Helper()
	var entries []string
	root := w.server.Files().Root()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries = append(entries, fmt.Sprintf("%s %s %d %s", strings.TrimPrefix(path, root), info.Mode(), info.Size(), info.ModTime().UTC().Format("15:04:05.000000000")))
		return nil
	})
	if err != nil {
		w.tb.Fatalf("walk the state directory: got %v, want no error", err)
	}
	return entries
}

// The listing of the release records of a server reads every record
// through the fixed scripts, with the real shell, in the state directory
// of a model server. A file that is not a record that can be read is
// returned with its reason and is never left out. The derived states of
// the listing agree with what Records states for a run.
//
// Cases REL-006-6 and REL-006-7, as far as the listing shows them.
//
// Spec: REL-041, REL-005, REL-006, STA-001, STA-004, DST-027
func TestHistory(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	broken := []byte(`{"format": 1, "rel`)
	raw := func(w *world, name string, content []byte) {
		w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/"+name, content)
	}
	tests := []struct {
		name  string
		setup func(w *world)
		// want describes the listing: the records, the newest first, and
		// the files that are not counted with their reasons.
		want string
		// current is the current release that the derived states give:
		// the name of a release, none or unknown.
		current string
		// refused states that Records refuses the server: it holds a
		// record of a later format.
		refused bool
	}{
		{name: "no_record", setup: func(*world) {}, want: "records [], uncounted []", current: "none"},
		{
			name: "one_release", setup: func(w *world) { w.putRelease(w.past(1, oldRelease, state.StatusSucceeded)) },
			want: "records [1:old:succeeded], uncounted []", current: "old",
		},
		{
			// The order is that of the sequence numbers, not of the names:
			// 10 is newer than 9. Every record is listed, also below the
			// record of the current release.
			name: "every_record_the_newest_first",
			setup: func(w *world) {
				w.putRelease(w.past(8, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(9, newRelease, state.StatusFailed))
				w.putRelease(w.past(10, newRelease, state.StatusPending))
				w.putRelease(w.past(7, otherRelease, state.StatusSucceeded))
			},
			want: "records [10:new:pending 9:new:failed 8:old:succeeded 7:other:succeeded], uncounted []", current: "old",
		},
		{
			// Case REL-006-6.
			name: "newest_record_cannot_be_read",
			setup: func(w *world) {
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				raw(w, "42-"+newRelease+".json", broken)
			},
			want: "records [41:old:succeeded], uncounted [42-new.json:unparsable]", current: "unknown",
		},
		{
			// Case REL-006-7.
			name: "older_record_cannot_be_read",
			setup: func(w *world) {
				raw(w, "40-"+otherRelease+".json", broken)
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(42, newRelease, state.StatusSucceeded))
			},
			want: "records [42:new:succeeded 41:old:succeeded], uncounted [40-other.json:unparsable]", current: "new",
		},
		{
			name: "record_under_the_name_of_another_and_files_that_are_no_records",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				content, err := w.past(1, oldRelease, state.StatusSucceeded).Encode()
				if err != nil {
					w.tb.Fatalf("encode the record: got %v, want no error", err)
				}
				raw(w, "2-"+newRelease+".json", content)
				raw(w, "notes.txt", []byte("notes\n"))
				raw(w, "03-"+newRelease+".json", content)
			},
			want: "records [1:old:succeeded], uncounted [2-new.json:mismatch 03-new.json:name notes.txt:name]", current: "unknown",
		},
		{
			name: "record_with_a_value_outside_its_format",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				raw(w, "2-"+newRelease+".json", []byte(`{"format": 1, "release": "`+newRelease+`", "seq": 2, "kind": "deploy", "status": "done"}`))
			},
			want: "records [1:old:succeeded], uncounted [2-new.json:unparsable]", current: "unknown",
		},
		{
			// A command that only reads shows what it can interpret
			// (DST-027): the record of a later format is not counted.
			name: "record_of_a_later_format", refused: true,
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				raw(w, "2-"+newRelease+".json", []byte(`{"format": 2}`))
			},
			want: "records [1:old:succeeded], uncounted [2-new.json:format]", current: "unknown",
		},
		{
			// A file above the size that is read is not read in part.
			name: "record_that_is_too_large",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				raw(w, "2-"+newRelease+".json", bytes.Repeat([]byte(" "), script.MaxFile+1))
			},
			want: "records [1:old:succeeded], uncounted [2-new.json:too_large]", current: "unknown",
		},
		{
			// A symbolic link is never followed: the file that it names is
			// not read.
			name: "record_that_is_a_symbolic_link",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(2, newRelease, state.StatusSucceeded))
				directory := filepath.Join(w.server.Files().Root(), filepath.FromSlash(w.namespace.ReleasesDir()))
				if err := os.Symlink("1-"+oldRelease+".json", filepath.Join(directory, "3-"+otherRelease+".json")); err != nil {
					w.tb.Fatalf("create the symbolic link: got %v, want no error", err)
				}
			},
			want: "records [2:new:succeeded 1:old:succeeded], uncounted [3-other.json:no_file]", current: "unknown",
		},
	}
	name := func(text string) string {
		return strings.NewReplacer(oldRelease, "old", newRelease, "new", otherRelease, "other").Replace(text)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			before := w.snapshot()
			// The listing needs the reader alone: no engine, no lock and
			// no way to change the state directory.
			server := &Server{Name: serverName, Reader: script.Reader{Runner: w.server.Runner(), Root: w.server.Files().Root()}}
			history, err := server.History(t.Context(), w.namespace)
			if err != nil {
				t.Fatalf("History: got %v, want no error", err)
			}
			var records, uncounted []string
			for _, record := range history.Records {
				records = append(records, fmt.Sprintf("%d:%s:%s", record.Seq, name(record.Release), record.Status))
			}
			for _, file := range history.Uncounted {
				uncounted = append(uncounted, name(strings.TrimPrefix(file.File, w.namespace.ReleasesDir()+"/"))+":"+file.Reason)
				if file.Detail == "" || strings.ContainsAny(file.Detail, "{\"\n") {
					t.Errorf("detail of %s: got %q, want words that quote no content", file.File, file.Detail)
				}
				if named := file.Reason != UncountedName; (file.Seq != 0) != named || (file.Release != "") != named {
					t.Errorf("file %s with the reason %s: got the sequence number %d and the release %q, want them exactly for a name of a record", file.File, file.Reason, file.Seq, file.Release)
				}
				if (file.Format != 0) != (file.Reason == UncountedFormat) {
					t.Errorf("file %s with the reason %s: got the format %d, want one exactly for a record of a later format", file.File, file.Reason, file.Format)
				}
			}
			got := fmt.Sprintf("records [%s], uncounted [%s]", strings.Join(records, " "), strings.Join(uncounted, " "))
			if got != tt.want || history.Missing {
				t.Errorf("History:\n got %q\nwant %q", got, tt.want)
			}

			derived := state.DeriveServer(history.Records, history.UncountedSeqs())
			current := "none"
			switch {
			case derived.CurrentUnknown:
				current = "unknown"
			case derived.Current != "":
				current = name(derived.Current)
			}
			if current != tt.current {
				t.Errorf("current release of the derived states: got %s, want %s", current, tt.current)
			}

			// The listing changed nothing.
			if after := w.snapshot(); !slices.Equal(after, before) {
				t.Errorf("state directory after the listing:\n got %q\nwant it unchanged, %q", after, before)
			}

			// What a run reads agrees with the derived states.
			run, err := w.direct(2).Records(t.Context(), w.namespace)
			var unsupported *state.UnsupportedFormatError
			switch {
			case tt.refused:
				if !errors.As(err, &unsupported) {
					t.Errorf("Records: got %v, want an UnsupportedFormatError", err)
				}
				return
			case tt.name == "record_that_is_a_symbolic_link":
				// A run does not continue past an entry that is no file.
				var unknown *UnknownError
				if !errors.As(err, &unknown) {
					t.Errorf("Records: got %v, want an UnknownError", err)
				}
				return
			case err != nil:
				t.Fatalf("Records: got %v, want no error", err)
			}
			release, known := run.CurrentRelease()
			if run.CurrentUnknown != derived.CurrentUnknown || known != (derived.Current != "") || release != derived.Current {
				t.Errorf("current release of a run: got %q, known %t, unknown %t; the derived states give %+v", release, known, run.CurrentUnknown, derived)
			}
		})
	}
}

// A server on which nothing was deployed for the project and environment
// has no directory of release records. A server without a state
// directory, and a server without a reader, cannot be listed.
//
// Spec: REL-041
func TestHistory_ServersWithoutRecords(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()

	t.Run("nothing_deployed", func(t *testing.T) {
		t.Parallel()
		w := newBareWorld(t)
		reader := script.Reader{Runner: w.server.Runner(), Root: w.server.Files().Root()}
		history, err := (&Server{Name: serverName, Reader: reader}).History(t.Context(), w.namespace)
		if err != nil || !history.Missing || len(history.Records) != 0 || len(history.Uncounted) != 0 {
			t.Errorf("History: got %+v and the error %v, want a missing directory and nothing else", history, err)
		}
		if derived := state.DeriveServer(history.Records, history.UncountedSeqs()); derived != (state.ServerReleases{}) {
			t.Errorf("derived states: got %+v, want no current release", derived)
		}
	})

	t.Run("no_state_directory", func(t *testing.T) {
		t.Parallel()
		w := newBareWorld(t)
		reader := script.Reader{Runner: w.server.Runner(), Root: filepath.Join(t.TempDir(), "missing")}
		history, err := (&Server{Name: serverName, Reader: reader}).History(t.Context(), w.namespace)
		// A server that was not set up is no server on which nothing was
		// deployed: the read fails, and no empty history is returned.
		var missing *script.NoStateDirError
		if !errors.As(err, &missing) || missing.Root != reader.Root || history.Missing {
			t.Errorf("History: got %+v and %v, want the error of a state directory that does not exist", history, err)
		}
	})

	t.Run("no_reader", func(t *testing.T) {
		t.Parallel()
		w := newBareWorld(t)
		_, err := (&Server{Name: serverName}).History(t.Context(), w.namespace)
		var input *InputError
		if !errors.As(err, &input) {
			t.Errorf("History: got %v, want an InputError", err)
		}
	})
}
