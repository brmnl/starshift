package script

import (
	"os"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script states the time on the clock of the server, which is the
// clock that stamps a release record.
//
// Spec: REL-004
func TestServerTime(t *testing.T) {
	scripttest.Require(t)
	t.Run("time_of_the_server", func(t *testing.T) {
		// The stand-in of date is the clock of the server.
		got, err := ServerTime(t.Context(), fixedClock(t))
		want, parseErr := time.Parse(time.RFC3339, clock)
		if parseErr != nil {
			t.Fatalf("parse the constant clock: got %v, want no error", parseErr)
		}
		if err != nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("ServerTime: got %s and %v, want %s in UTC", got, err, want)
		}
	})
	t.Run("real_clock", func(t *testing.T) {
		before := time.Now().Add(-time.Second)
		got, err := ServerTime(t.Context(), LocalRunner{Path: os.Getenv("PATH")})
		if err != nil || got.Before(before.Truncate(time.Second)) || got.After(time.Now().Add(time.Second)) {
			t.Errorf("ServerTime: got %s and %v, want the time of this machine", got, err)
		}
	})
	t.Run("only_the_stated_utilities", func(t *testing.T) {
		if _, err := ServerTime(t.Context(), LocalRunner{Path: toolDir(t, "bash", "date")}); err != nil {
			t.Errorf("ServerTime: got %v, want no error with Bash and date alone", err)
		}
	})
	failures := []struct {
		name string
		date string
	}{
		{name: "date_that_fails", date: "#!/bin/sh\nexit 1\n"},
		{name: "date_in_another_form", date: "#!/bin/sh\necho 'Tue Dec 29 14:30:15 UTC 2026'\n"},
		{name: "date_with_a_second_line", date: "#!/bin/sh\necho " + clock + "\necho more\n"},
		{name: "date_without_output", date: "#!/bin/sh\n"},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			runner := LocalRunner{Path: searchPath(standIn(t, "date", tt.date))}
			got, err := ServerTime(t.Context(), runner)
			if describe(err) != "failed clock" || !got.IsZero() {
				t.Errorf("ServerTime: got %s and %v, want no time and the failure of the clock", got, err)
			}
		})
	}
}

// Spec: HST-036
func TestServerTime_Answers(t *testing.T) {
	tests := []struct {
		name   string
		status int
		stdout string
		// want is the time in the form of the script, or the error.
		want string
	}{
		{name: "time", status: 0, stdout: "starshift time 2026-12-29T14:30:15Z\n", want: "2026-12-29T14:30:15Z"},
		{name: "failed_clock", status: 84, stdout: "starshift failed clock\n", want: "failed clock"},
		{name: "time_with_another_status", status: 84, stdout: "starshift time 2026-12-29T14:30:15Z\n", want: "failed shell"},
		{name: "time_that_is_none", status: 0, stdout: "starshift time 2026-13-41T14:30:15Z\n", want: "failed shell"},
		{name: "time_with_an_offset", status: 0, stdout: "starshift time 2026-12-29T14:30:15+01:00\n", want: "failed shell"},
		{name: "time_with_a_word_more", status: 0, stdout: "starshift time 2026-12-29T14:30:15Z x\n", want: "failed shell"},
		{name: "time_followed_by_output", status: 0, stdout: "starshift time 2026-12-29T14:30:15Z\nmore", want: "failed shell"},
		{name: "another_stage", status: 84, stdout: "starshift failed open\n", want: "failed shell"},
		{name: "done", status: 0, stdout: "starshift done\n", want: "failed shell"},
		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at, err := ServerTime(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}})
			got := describe(err)
			if err == nil {
				got = at.Format(clockForm)
			}
			if got != tt.want {
				t.Errorf("ServerTime: got %q, want %q", got, tt.want)
			}
		})
	}
	found := false
	for _, s := range Scripts() {
		found = found || s == ServerClock()
	}
	if !found || ServerClock().Name() != "server-clock" {
		t.Errorf("Scripts: got no script server-clock, want one")
	}
}
