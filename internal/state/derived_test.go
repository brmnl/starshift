package state

import (
	"slices"
	"testing"
)

// The releases of the tests of this file.
const (
	releaseP = "20261220-101500-9b8c7d6e"
	releaseQ = "20261229-143015-3f9a1c2b"
	releaseR = "20261230-090000-5d6e7f80"
)

// recordOf returns a release record with the fields that the derived
// states read.
func recordOf(seq uint64, release, status string) Release {
	return Release{Format: Format, Seq: seq, Release: release, Status: status}
}

// Spec: REL-006
func TestDeriveServer(t *testing.T) {
	unknown := ServerReleases{CurrentUnknown: true, PreviousUnknown: true}
	tests := []struct {
		name      string
		records   []Release
		uncounted []uint64
		want      ServerReleases
	}{
		{name: "no_record", want: ServerReleases{}},
		{
			name:    "one_succeeded_record",
			records: []Release{recordOf(1, releaseP, StatusSucceeded)},
			want:    ServerReleases{Current: releaseP},
		},
		{
			name:    "two_releases",
			records: []Release{recordOf(1, releaseP, StatusSucceeded), recordOf(2, releaseQ, StatusSucceeded)},
			want:    ServerReleases{Current: releaseQ, Previous: releaseP},
		},
		{
			// The order is that of the sequence numbers, whatever the
			// order in which the records are given: 10 is newer than 9.
			name:    "records_in_any_order",
			records: []Release{recordOf(10, releaseQ, StatusSucceeded), recordOf(2, releaseR, StatusSucceeded), recordOf(9, releaseP, StatusSucceeded)},
			want:    ServerReleases{Current: releaseQ, Previous: releaseP},
		},
		{
			// The order is never that of the identifiers: the release
			// with the smaller identifier is current after a rollback.
			name:    "rollback_to_an_older_release",
			records: []Release{recordOf(1, releaseP, StatusSucceeded), recordOf(2, releaseQ, StatusSucceeded), recordOf(3, releaseP, StatusSucceeded)},
			want:    ServerReleases{Current: releaseP, Previous: releaseQ},
		},
		{
			// A release counts once: a second succeeded record of the
			// current release is not the previous release.
			name:    "current_release_deployed_twice",
			records: []Release{recordOf(1, releaseP, StatusSucceeded), recordOf(2, releaseQ, StatusSucceeded), recordOf(3, releaseQ, StatusSucceeded)},
			want:    ServerReleases{Current: releaseQ, Previous: releaseP},
		},
		{
			name:    "failed_and_pending_records_are_not_current",
			records: []Release{recordOf(1, releaseP, StatusSucceeded), recordOf(2, releaseQ, StatusFailed), recordOf(3, releaseR, StatusPending)},
			want:    ServerReleases{Current: releaseP},
		},
		{
			name:    "only_failed_records",
			records: []Release{recordOf(1, releaseP, StatusFailed), recordOf(2, releaseQ, StatusPending)},
			want:    ServerReleases{},
		},
		{
			name:    "failed_record_is_not_the_previous_release",
			records: []Release{recordOf(1, releaseP, StatusFailed), recordOf(2, releaseQ, StatusSucceeded)},
			want:    ServerReleases{Current: releaseQ},
		},
		{
			// Case REL-006-6: the newest record cannot be read, and the
			// older release is not taken in its place.
			name:      "newest_record_cannot_be_read",
			records:   []Release{recordOf(41, releaseP, StatusSucceeded)},
			uncounted: []uint64{42},
			want:      unknown,
		},
		{
			// Case REL-006-7: a record below the newest succeeded record
			// is not counted and changes nothing.
			name:      "older_record_cannot_be_read",
			records:   []Release{recordOf(41, releaseP, StatusSucceeded), recordOf(42, releaseQ, StatusSucceeded)},
			uncounted: []uint64{40},
			want:      ServerReleases{Current: releaseQ, Previous: releaseP},
		},
		{
			name:      "unreadable_record_between_failed_records_above_the_current_release",
			records:   []Release{recordOf(5, releaseP, StatusSucceeded), recordOf(6, releaseQ, StatusFailed), recordOf(8, releaseQ, StatusPending)},
			uncounted: []uint64{7},
			want:      unknown,
		},
		{
			// Whether a release has succeeded is not known while the only
			// records cannot be read.
			name:      "no_succeeded_record_and_an_unreadable_record",
			records:   []Release{recordOf(2, releaseQ, StatusFailed)},
			uncounted: []uint64{1},
			want:      unknown,
		},
		{
			// A file whose name states no sequence number has the number
			// zero and is older than every record.
			name:      "file_without_a_sequence_number",
			records:   []Release{recordOf(1, releaseP, StatusSucceeded)},
			uncounted: []uint64{0},
			want:      ServerReleases{Current: releaseP},
		},
		{
			name:      "unreadable_record_between_the_current_and_the_previous_release",
			records:   []Release{recordOf(1, releaseP, StatusSucceeded), recordOf(3, releaseQ, StatusSucceeded)},
			uncounted: []uint64{2},
			want:      ServerReleases{Current: releaseQ, Previous: releaseP},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			given := slices.Clone(tt.records)
			if got := DeriveServer(tt.records, tt.uncounted); got != tt.want {
				t.Errorf("DeriveServer: got %+v, want %+v", got, tt.want)
			}
			if !slices.EqualFunc(tt.records, given, func(a, b Release) bool { return a.Seq == b.Seq && a.Release == b.Release }) {
				t.Errorf("records after the call: got %v, want them in the order given", tt.records)
			}
		})
	}
}

// Spec: REL-006
func TestDeriveEnvironment(t *testing.T) {
	onP, onQ := ServerReleases{Current: releaseP, Previous: releaseR}, ServerReleases{Current: releaseQ, Previous: releaseP}
	none, unknown := ServerReleases{}, ServerReleases{CurrentUnknown: true, PreviousUnknown: true}
	tests := []struct {
		name    string
		servers []ServerReleases
		unread  int
		want    EnvironmentState
	}{
		{name: "one_server", servers: []ServerReleases{onP}, want: EnvironmentUniform},
		{name: "every_server_on_one_release", servers: []ServerReleases{onQ, onQ, onQ}, want: EnvironmentUniform},
		{
			// Only current releases are compared: the previous releases
			// differ.
			name:    "same_current_release_and_other_previous_releases",
			servers: []ServerReleases{onQ, {Current: releaseQ, Previous: releaseR}},
			want:    EnvironmentUniform,
		},
		// Case REL-006-1.
		{name: "two_servers_on_one_release_and_one_on_another", servers: []ServerReleases{onP, onP, onQ}, want: EnvironmentMixed},
		{name: "one_server_without_a_current_release", servers: []ServerReleases{onQ, none}, want: EnvironmentMixed},
		{name: "first_server_without_a_current_release", servers: []ServerReleases{none, onQ}, want: EnvironmentMixed},
		{name: "no_server_with_a_current_release", servers: []ServerReleases{none, none}, want: EnvironmentNone},
		{name: "no_server", want: EnvironmentNone},
		// Case REL-006-2.
		{name: "one_server_not_read", servers: []ServerReleases{onQ, onQ}, unread: 1, want: EnvironmentUnknown},
		{name: "no_server_read", unread: 2, want: EnvironmentUnknown},
		{name: "current_release_of_one_server_unknown", servers: []ServerReleases{onQ, unknown, onQ}, want: EnvironmentUnknown},
		{name: "unknown_takes_precedence_over_mixed", servers: []ServerReleases{onP, onQ, unknown}, want: EnvironmentUnknown},
		{name: "unknown_takes_precedence_over_none", servers: []ServerReleases{none, unknown}, want: EnvironmentUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DeriveEnvironment(tt.servers, tt.unread); got != tt.want {
				t.Errorf("DeriveEnvironment: got %q, want %q", got, tt.want)
			}
		})
	}
	if got, want := EnvironmentStates(), []EnvironmentState{"uniform", "mixed", "none", "unknown"}; !slices.Equal(got, want) {
		t.Errorf("EnvironmentStates: got %q, want the states of REL-006, %q", got, want)
	}
}
