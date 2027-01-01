package operation

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script/scripttest"
)

// dated returns a runner of the fixed scripts on this machine whose
// program date is a stand-in with the given text: the clock of a server
// of a test. It is the runner of a model server, which states the state
// directory of a model as a server states its own.
func dated(t *testing.T, text string) model.Runner {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "date"), []byte(text), 0o700); err != nil { //nolint:gosec // a program of the test, which the script of the test runs
		t.Fatalf("write the stand-in of date: got %v, want no error", err)
	}
	return model.NewRunner(directory + string(os.PathListSeparator) + os.Getenv("PATH"))
}

// The operation reads the clock of a server once and ties the clock of
// its procedures to it, so that the times of the release record are
// times of the server, whatever the clock of the operator machine shows.
//
// Spec: REL-004
func TestReadClock(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	const stamp = "2031-02-03T04:05:06Z"
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		t.Fatalf("parse the time of the server: got %v, want no error", err)
	}

	t.Run("clock_of_the_server", func(t *testing.T) {
		t.Parallel()
		// The clock of the operator machine shows another year.
		local := model.NewClock()
		s := &site{link: Link{Runner: dated(t, "#!/bin/sh\necho "+stamp+"\n")}, reached: &deploy.Server{Clock: local}}
		if err := (&deployment{}).readClock(t.Context(), s); err != nil {
			t.Fatalf("readClock: got %v, want no error", err)
		}
		// The script states whole seconds: the middle of the second is
		// taken, at the time of the clock of the procedures.
		epoch := s.reached.Epoch
		if !epoch.Server.Equal(at.Add(500*time.Millisecond)) || !epoch.Local.Equal(local.Now()) {
			t.Errorf("epoch: got %+v, want the time %s of the server at the time %s of the clock of the procedures", epoch, at, local.Now())
		}
	})

	t.Run("model_server", func(t *testing.T) {
		t.Parallel()
		// The clock of a model server is the clock of that server:
		// nothing is read, and the stand-in is never started.
		local := model.NewClock()
		s := &site{link: Link{Runner: dated(t, "#!/bin/sh\nexit 1\n"), clock: local}, reached: &deploy.Server{Clock: local}}
		if err := (&deployment{}).readClock(t.Context(), s); err != nil || s.reached.Epoch != (deploy.Epoch{}) {
			t.Errorf("readClock: got %+v and %v, want no epoch and no error", s.reached.Epoch, err)
		}
	})

	t.Run("clock_that_cannot_be_read", func(t *testing.T) {
		t.Parallel()
		s := &site{link: Link{Runner: dated(t, "#!/bin/sh\nexit 1\n")}, reached: &deploy.Server{Clock: model.NewClock()}}
		if err := (&deployment{}).readClock(t.Context(), s); err == nil || s.reached.Epoch != (deploy.Epoch{}) {
			t.Errorf("readClock: got %+v and %v, want an error and no epoch", s.reached.Epoch, err)
		}
	})
}

// A server whose clock cannot be read is refused in the lock phase,
// before the start entry of the audit log and before any change: the
// record of the release would carry a time of another clock (case
// REL-004-5).
//
// Spec: REL-004, REL-032
func TestDeploy_ClockOfAServerNotRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	broken := dated(t, "#!/bin/sh\nexit 1\n")
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(_ *Request, reach fleet) {
		// The servers are reached as the product reaches them: the clock
		// of each is read. The clock of web2 does not answer.
		for name, link := range reach.links {
			link.clock = nil
			if name == web2 {
				link.Runner = broken
			}
			reach.links[name] = link
		}
	})
	w.check(t, run, expectation{
		outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
		errors:  "server.clock_unreadable/4@web2",
		records: map[string]string{web1: "", web2: "", web3: ""},
		audit:   map[string]string{web1: "", web2: "", web3: ""},
	})
	for _, name := range w.names {
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
	}
	if got, want := run.events.phases(), "lock:failed finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
}
