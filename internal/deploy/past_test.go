package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// What a rollback reads of the release records of a server: every
// record, also below the record of the current release, and with them
// exactly what Records states for a run of the same server, with the
// same errors.
//
// Spec: REL-038, REL-005, REL-006, STA-004
func TestPast(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	broken := []byte(`{"format": 1, "rel`)
	later := []byte(`{"format": 2}`)
	raw := func(w *world, name string, content []byte) {
		w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/"+name, content)
	}
	tests := []struct {
		name  string
		bare  bool
		setup func(w *world)
		// history describes the records that were read, the newest
		// first.
		history string
		// refused states that the server holds a record of a later
		// format that refuses every changing command, and lost that an
		// entry is no file.
		refused, lost bool
	}{
		{name: "nothing_deployed", bare: true, setup: func(*world) {}},
		{name: "no_record", setup: func(*world) {}},
		{
			// The records below the record of the current release are
			// read as well: a rollback restores from one of them.
			name: "records_above_and_below_the_current_release",
			setup: func(w *world) {
				w.putRelease(w.past(7, otherRelease, state.StatusSucceeded))
				w.putRelease(w.past(8, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(9, newRelease, state.StatusFailed))
				w.putRelease(w.past(10, newRelease, state.StatusPending))
			},
			history: "10:new:pending 9:new:failed 8:old:succeeded 7:other:succeeded",
		},
		{
			name: "newest_record_cannot_be_read",
			setup: func(w *world) {
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				raw(w, "42-"+newRelease+".json", broken)
			},
			history: "41:old:succeeded",
		},
		{
			name: "older_record_cannot_be_read",
			setup: func(w *world) {
				raw(w, "40-"+otherRelease+".json", broken)
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(42, newRelease, state.StatusSucceeded))
			},
			history: "42:new:succeeded 41:old:succeeded",
		},
		{
			name: "no_release_has_succeeded",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusFailed))
				raw(w, "2-"+newRelease+".json", broken)
				w.putRelease(w.past(3, newRelease, state.StatusPending))
			},
			history: "3:new:pending 1:old:failed",
		},
		{
			name: "newest_record_of_a_later_format", refused: true,
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				raw(w, "2-"+newRelease+".json", later)
			},
		},
		{
			// A record of a later format below the record of the current
			// release does not refuse a run, which does not read it. The
			// rollback finds it among the files that are not counted.
			name: "older_record_of_a_later_format",
			setup: func(w *world) {
				raw(w, "1-"+oldRelease+".json", later)
				w.putRelease(w.past(2, newRelease, state.StatusSucceeded))
			},
			history: "2:new:succeeded",
		},
		{
			name: "entry_that_is_no_file", lost: true,
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				directory := filepath.Join(w.server.Files().Root(), filepath.FromSlash(w.namespace.ReleasesDir()))
				if err := os.Symlink("1-"+oldRelease+".json", filepath.Join(directory, "3-"+otherRelease+".json")); err != nil {
					w.tb.Fatalf("create the symbolic link: got %v, want no error", err)
				}
			},
		},
	}
	name := func(text string) string {
		return strings.NewReplacer(oldRelease, "old", newRelease, "new", otherRelease, "other").Replace(text)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if tt.bare {
				w = newBareWorld(t)
			}
			tt.setup(w)
			server := w.direct(2)
			want, wantErr := server.Records(t.Context(), w.namespace)
			history, got, err := server.Past(t.Context(), w.namespace)

			var unsupported *state.UnsupportedFormatError
			var unknown *UnknownError
			switch {
			case tt.refused:
				if !errors.As(err, &unsupported) || !errors.As(wantErr, &unsupported) {
					t.Errorf("Past: got %v where Records gives %v, want an UnsupportedFormatError of both", err, wantErr)
				}
				return
			case tt.lost:
				if !errors.As(err, &unknown) || !errors.As(wantErr, &unknown) {
					t.Errorf("Past: got %v where Records gives %v, want an UnknownError of both", err, wantErr)
				}
				return
			case err != nil || wantErr != nil:
				t.Fatalf("Past: got %v where Records gives %v, want no error", err, wantErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("records of Past:\n got %+v\nwant what Records states, %+v", got, want)
			}
			var listed []string
			for _, record := range history.Records {
				listed = append(listed, fmt.Sprintf("%d:%s:%s", record.Seq, name(record.Release), record.Status))
			}
			if got := strings.Join(listed, " "); got != tt.history || history.Missing != tt.bare {
				t.Errorf("history of Past: got %q, missing %t, want %q, missing %t", got, history.Missing, tt.history, tt.bare)
			}
		})
	}
}

// A server without a reader cannot be read.
func TestPast_NoReader(t *testing.T) {
	_, _, err := (&Server{Name: serverName}).Past(t.Context(), state.Namespace{})
	var input *InputError
	if !errors.As(err, &input) {
		t.Errorf("Past: got %v, want an InputError", err)
	}
}
