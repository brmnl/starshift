package deploy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The releases of the tests of the choice of retention.
const (
	releaseP = "20261201-090000-0000000a"
	releaseQ = "20261202-090000-0000000b"
)

// chosen returns a release record of the tests of the choice: its
// sequence number, its release, its status and whether its scope is
// limited to services.
func chosen(seq uint64, release, status string, limited bool) state.Release {
	record := state.Release{Seq: seq, Release: release, Status: status, Scope: state.Scope{All: true}}
	if limited {
		record.Scope = state.Scope{Services: []string{webName}}
	}
	return record
}

// Spec: REL-008, REL-009
func TestExpired(t *testing.T) {
	succeeded := func(seq uint64, release string) state.Release {
		return chosen(seq, release, state.StatusSucceeded, false)
	}
	failed := func(seq uint64, release string) state.Release {
		return chosen(seq, release, state.StatusFailed, false)
	}
	// row returns succeeded records of different releases with the
	// sequence numbers from first to last.
	row := func(first, last uint64) []state.Release {
		var records []state.Release
		for seq := first; seq <= last; seq++ {
			records = append(records, succeeded(seq, earlier(seq)))
		}
		return records
	}
	tests := []struct {
		name    string
		records []state.Release
		named   map[string]bool
		keep    int
		// want are the sequence numbers of the deleted records, the oldest
		// first.
		want []uint64
	}{
		{name: "no_record", keep: 5},
		{name: "one_release", records: row(1, 1), keep: 5},
		{name: "as_many_releases_as_are_kept", records: row(1, 6), keep: 5},
		// Case REL-008-1.
		{name: "eight_releases", records: row(1, 8), keep: 5, want: []uint64{1, 2}},
		{name: "one_previous_release_kept", records: row(1, 4), keep: 1, want: []uint64{1, 2}},
		{
			// Case REL-008-2.
			name: "seven_failed_runs_before_a_success", keep: 5, want: []uint64{1, 2},
			records: append([]state.Release{
				failed(1, releaseP), failed(2, releaseP), failed(3, releaseP), failed(4, releaseP),
				failed(5, releaseP), failed(6, releaseP), failed(7, releaseP),
			}, succeeded(8, releaseP)),
		},
		{
			// Case REL-008-3: the release P was deployed, replaced and
			// deployed again. It takes one place, with its newest record.
			name: "release_deployed_again_counts_once", keep: 5, want: []uint64{1, 2},
			records: append([]state.Release{succeeded(1, releaseP), succeeded(2, releaseQ), succeeded(3, releaseP)}, row(4, 8)...),
		},
		{
			name: "release_deployed_twice_in_a_row", keep: 5, want: []uint64{1},
			records: []state.Release{succeeded(1, releaseP), succeeded(2, releaseP)},
		},
		{
			// Case REL-008-4: a container still carries the release P.
			name: "release_of_a_container", keep: 5, want: []uint64{2, 3},
			records: append([]state.Release{succeeded(1, releaseP)}, row(2, 9)...),
			named:   map[string]bool{releaseP: true},
		},
		{
			// Case REL-008-6: every record of a release that a container
			// or the record of a service names stays, the failed one too.
			name: "every_record_of_a_named_release", keep: 1, want: []uint64{4},
			records: append([]state.Release{failed(1, releaseP), succeeded(2, releaseP), succeeded(3, releaseP)}, row(4, 6)...),
			named:   map[string]bool{releaseP: true},
		},
		{
			// Case REL-008-5: the newest record of P is limited to
			// services, so its record with the scope all stays beside it.
			name: "record_of_the_scope_all_beside_a_limited_one", keep: 5,
			records: []state.Release{succeeded(1, releaseP), succeeded(2, releaseQ), chosen(3, releaseP, state.StatusSucceeded, true)},
		},
		{
			name: "older_limited_record_of_a_kept_release", keep: 5, want: []uint64{2},
			records: []state.Release{
				succeeded(1, releaseP), chosen(2, releaseP, state.StatusSucceeded, true), chosen(3, releaseP, state.StatusSucceeded, true),
			},
		},
		{
			name: "records_of_a_release_beyond_the_kept_ones", keep: 1, want: []uint64{1, 2},
			records: append([]state.Release{succeeded(1, releaseP), chosen(2, releaseP, state.StatusSucceeded, true)}, row(3, 4)...),
		},
		{
			name: "pending_records_stay", keep: 1, want: []uint64{2},
			records: append([]state.Release{chosen(1, releaseP, state.StatusPending, false), succeeded(2, releaseQ)},
				append(row(3, 4), chosen(5, releaseP, state.StatusPending, false))...),
		},
		{
			name: "failed_records_between_the_kept_ones", keep: 5, want: []uint64{1},
			records: []state.Release{
				failed(1, releaseP), succeeded(2, releaseP), failed(3, releaseQ), failed(4, releaseQ),
				failed(5, releaseQ), failed(6, releaseQ), succeeded(7, releaseQ), failed(8, earlier(8)),
			},
		},
		{name: "only_failed_records", keep: 5, records: []state.Release{failed(1, releaseP), failed(2, releaseP)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The order in which the records are given makes no difference.
			for _, records := range [][]state.Release{tt.records, reversed(tt.records)} {
				var got []uint64
				for _, record := range expired(records, tt.named, tt.keep) {
					got = append(got, record.Seq)
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("deleted records: got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// reversed returns the records in the opposite order.
func reversed(records []state.Release) []state.Release {
	turned := slices.Clone(records)
	slices.Reverse(turned)
	return turned
}

// Spec: OPR-028
func TestSurplusTails(t *testing.T) {
	// of returns the name of the tail that was kept of a container at
	// the given second.
	of := func(second int, service string, container int) string {
		return fmt.Sprintf("20261229T1430%02dZ-%s-%012x.log", second, service, container)
	}
	// name returns the name of the tail of a container of its own.
	name := func(second int, service string) string {
		return of(second, service, second)
	}
	var many []string
	for second := range 23 {
		many = append(many, name(second, "web"))
	}
	// A leftover that is never removed got a tail in each of 25 runs,
	// after two other containers had failed.
	stuck := []string{name(1, "web"), name(2, "worker")}
	for second := 10; second < 35; second++ {
		stuck = append(stuck, of(second, "web", 0xabc))
	}
	tests := []struct {
		name  string
		names []string
		limit int
		want  []string
	}{
		{name: "no_tail", limit: 20},
		{name: "fewer_than_the_limit", names: many[:19], limit: 20},
		{name: "as_many_as_the_limit", names: many[:20], limit: 20},
		{name: "three_more_than_the_limit", names: many, limit: 20, want: many[:3]},
		{name: "given_from_the_newest", names: reversedNames(many), limit: 20, want: many[:3]},
		{
			name: "same_second", limit: 1,
			names: []string{name(5, "worker"), name(5, "web"), name(4, "web")},
			want:  []string{name(4, "web"), name(5, "web")},
		},
		{
			// Case OPR-028-8: of the tails of one container only the
			// newest stays, also below the limit, so that it never pushes
			// out the tail of another container.
			name: "many_tails_of_one_container", names: stuck, limit: 20, want: stuck[2:26],
		},
		{
			name: "tails_of_one_container_given_from_the_newest", names: reversedNames(stuck), limit: 20, want: stuck[2:26],
		},
		{
			// The same identifier under another service is another
			// container.
			name: "same_identifier_of_two_services", limit: 20,
			names: []string{of(1, "web", 7), of(2, "worker", 7), of(3, "web", 7)},
			want:  []string{of(1, "web", 7)},
		},
		{
			// A file that is no kept log tail is never deleted, and does not
			// count.
			name: "other_names", limit: 1,
			names: []string{"notes.txt", ".tail.tmp", "20261229T143000Z-web.log", name(1, "web"), name(2, "web")},
			want:  []string{name(1, "web")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := surplusTails(tt.names, tt.limit); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	if keptTails != 20 {
		t.Errorf("kept log tails: got a limit of %d, want 20", keptTails)
	}
}

// reversedNames returns the names in the opposite order.
func reversedNames(names []string) []string {
	turned := slices.Clone(names)
	slices.Reverse(turned)
	return turned
}

// The images that only deleted records name are what a later removal of
// images starts from.
func TestUnnamed(t *testing.T) {
	record := func(images ...string) state.Release {
		r := state.Release{Services: map[string]state.ReleaseService{}}
		for i, image := range images {
			r.Services[fmt.Sprintf("service%d", i)] = state.ReleaseService{Image: image}
		}
		return r
	}
	deleted := []state.Release{record(oldImage, plainImage), record(plainImage, newImage, "")}
	kept := []state.Release{record(newImage)}
	if got, want := unnamed(deleted, kept), []string{plainImage, oldImage}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v: the images that only deleted records name, each once", got, want)
	}
	if got := unnamed(nil, kept); got != nil {
		t.Errorf("without a deleted record: got %v, want none", got)
	}
}

// Spec: REL-008, REL-031, OPR-028, HKS-015
func TestRetain(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	retentionState(w)
	// A record that cannot be read, a pending record of a run that died,
	// and a file that is no record are never deleted.
	unreadable, err := w.namespace.ReleaseFile(6, earlier(6))
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	w.server.Files().WriteFile(t, unreadable, []byte(`{"format": 1, "rel`))
	w.putRelease(w.past(7, earlier(7), state.StatusPending))
	w.putRelease(w.past(8, newRelease, state.StatusSucceeded))
	w.server.Files().WriteFile(t, w.namespace.ReleasesDir()+"/notes.txt", []byte("notes\n"))
	w.putTails(23)
	w.server.Files().WriteFile(t, w.namespace.LogsDir()+"/notes.txt", []byte("notes\n"))

	// A retention that cannot delete is a later step of a deployment that
	// succeeded: exit class 6, and nothing is undone (case REL-031-2).
	server := w.direct(1)
	if err := w.hold.Release(); err != nil {
		t.Fatalf("release the lock: got %v, want no error", err)
	}
	done, err := server.Retain(t.Context(), w.namespace, Retention{Releases: 1})
	reported := structured(t, err)
	if reported.Class != exit.LiveWithFailures || reported.Code != exit.RetentionFailed || reported.Scope.Server != serverName || reported.Scope.Phase != "finalise" {
		t.Errorf("retention without the lock: got %+v, want the code %s with the exit class 6", reported, exit.RetentionFailed)
	}
	if len(done.Records)+len(done.Tails) != 0 || len(w.tails()) != 24 {
		t.Errorf("retention without the lock: got %+v deleted, want nothing", done)
	}

	// Record 8 is that of the current release and record 3 that of the one
	// release before it. Records 1, 4 and 5 are those of releases that the
	// labels of the containers name: every record of such a release stays.
	// Record 2 is that of a release beyond the kept ones.
	done, err = w.direct(2).Retain(t.Context(), w.namespace, Retention{Releases: 1})
	if err != nil {
		t.Fatalf("Retain: got %v, want no error", err)
	}
	if got, want := w.statuses(), "1:old:succeeded 3:"+earlier(3)+":succeeded 4:new:failed/error 5:new:succeeded 7:"+earlier(7)+":pending 8:new:succeeded unreadable:6-"+earlier(6)+".json unreadable:notes.txt "; got != want {
		t.Errorf("records after the retention:\n got %q\nwant %q", got, want)
	}
	wantRecords := []string{w.namespace.ReleasesDir() + "/2-" + earlier(2) + ".json"}
	if !slices.Equal(done.Records, wantRecords) {
		t.Errorf("deleted records: got %v, want %v", done.Records, wantRecords)
	}
	tails := w.tails()
	if len(tails) != 21 || len(done.Tails) != 3 || !slices.Contains(tails, "notes.txt") {
		t.Errorf("kept log tails: got %d files after %d deletions, want the 20 newest tails and the file that is none", len(tails), len(done.Tails))
	}
	for _, deleted := range done.Tails {
		if !strings.Contains(deleted, "T120000Z-") && !strings.Contains(deleted, "T120001Z-") && !strings.Contains(deleted, "T120002Z-") {
			t.Errorf("deleted log tail: got %s, want one of the three oldest", deleted)
		}
	}
	if len(done.Images) != 0 {
		t.Errorf("images that no kept record names: got %v, want none", done.Images)
	}

	// A second retention finds nothing to delete.
	done, err = w.direct(3).Retain(t.Context(), w.namespace, Retention{Releases: 1})
	if err != nil || len(done.Records)+len(done.Tails) != 0 {
		t.Errorf("second retention: got %+v and %v, want nothing deleted and no error", done, err)
	}

	// The gates of the release that the first retention deleted, and of
	// releases that are kept: only the first goes, unless it holds an
	// entry whose outcome is not known, or cannot be read.
	gone, held := earlier(2), []string{earlier(3), earlier(6), newRelease}
	for _, release := range append([]string{gone}, held...) {
		w.putGate(release, state.EntryCompleted)
	}
	w.putGate(earlier(9), state.EntryStarted)
	// The record that every entry of a release is completed goes as well.
	whole, err := w.namespace.ReleaseGateFile(earlier(4))
	if err != nil {
		t.Fatalf("ReleaseGateFile: got %v, want no error", err)
	}
	content, err := state.Gate{Format: state.Format, Subject: earlier(4), Servers: []string{serverName}, Entries: []state.GateEntry{}, Completed: true}.Encode()
	if err != nil {
		t.Fatalf("encode the gate: got %v, want no error", err)
	}
	w.server.Files().WriteFile(t, whole, content)
	w.putGate(earlier(8), "")
	if _, err := w.direct(4).Retain(t.Context(), w.namespace, Retention{Releases: 1}); err != nil {
		t.Fatalf("retention of the gates: got %v, want no error", err)
	}
	want := []string{}
	for _, release := range append(held, earlier(9), earlier(8)) {
		want = append(want, release+".json")
	}
	slices.Sort(want)
	got, err := w.server.Files().ReadDir(t.Context(), w.namespace.HooksDir())
	slices.Sort(got)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("gates after the retention: got %v and %v, want %v", got, err, want)
	}

	var input *InputError
	if _, err := w.direct(5).Retain(t.Context(), w.namespace, Retention{}); !errors.As(err, &input) {
		t.Errorf("retention without a number of kept releases: got %v, want an InputError", err)
	}
}
