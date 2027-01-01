package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// lostStart is an engine whose connection is lost when a container is
// started: the request stays without an answer.
type lostStart struct {
	engine.Engine
}

func (lostStart) ContainerStart(context.Context, string) error {
	return &engine.NoAnswerError{Request: "ContainerStart", Err: errors.New("the connection is lost")}
}

// told describes what a watcher was told in one line: the name of a
// service when the work on it begins, each step when it ends, with the
// word unknown or failed for a step that did not end well, the word
// output for the output of a new container that failed, and the result of
// the service when the work on it ends. It fails the test for a step
// that ends without a begin.
func told(t *testing.T, progress []Progress) string {
	t.Helper()
	var parts []string
	open := ""
	for _, p := range progress {
		var stopped *UnknownError
		switch {
		case len(p.Output) > 0:
			// The output of a new container that failed.
			parts = append(parts, "output")
		case p.Step == "" && !p.Ended:
			parts = append(parts, p.Service+"[")
		case p.Step == "":
			parts = append(parts, "]"+p.Result)
		case !p.Ended:
			if open != "" {
				t.Errorf("step %s of %s: got its begin while the step %s is open, want one step at a time", p.Step, p.Service, open)
			}
			open = p.Step
		default:
			if open != p.Step {
				t.Errorf("step %s of %s: got its end while the step %q is open, want its begin first", p.Step, p.Service, open)
			}
			open = ""
			word := p.Step
			switch {
			case errors.As(p.Err, &stopped):
				word += ":unknown"
			case p.Err != nil:
				word += ":failed"
			}
			parts = append(parts, word)
		}
	}
	return strings.Join(parts, " ")
}

// A run tells its watcher of the work on each service and of each step,
// when it begins and when it ends: what a command shows as progress and
// records in its operation log.
//
// Spec: CLI-017, CLI-018, CLI-025, REL-017
func TestRollout_TellsItsWatcher(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		// broken makes the new container of web exit before it is ready.
		broken bool
		want   string
	}{
		{
			name: "replacement",
			want: "web[ create_container start_container wait_ready write_record stop_container remove_container ]done " +
				"worker[ write_record stop_container remove_container create_container start_container wait_ready write_record ]done " +
				"cache[ ]done",
		},
		{
			// The container that Docker is about to start again gets its
			// stop signal before it is removed (rule R2).
			name: "new_container_that_fails", broken: true,
			want: "web[ create_container start_container wait_ready:failed stop_container output remove_container ]failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			live(w)
			plan := w.plan()
			if tt.broken {
				plan.Members[1].Service.Definition = w.failing()
			}
			server := w.direct(1)
			var progress []Progress
			server.Watch = func(p Progress) { progress = append(progress, p) }
			report, err := roll(t.Context(), server, plan)
			if got := err != nil; got != tt.broken {
				t.Fatalf("roll: got %+v and %v, want an error only for the container that fails", report, err)
			}
			if got := told(t, progress); got != tt.want {
				t.Errorf("progress:\n got %q\nwant %q", got, tt.want)
			}
			// The wait for readiness states its limit.
			for _, p := range progress {
				if p.Step == stepReady && !p.Ended && p.Limit != readyTimeout {
					t.Errorf("limit of the wait for readiness: got %s, want %s", p.Limit, readyTimeout)
				}
			}
		})
	}
}

// A step whose answer was not received ends with an *UnknownError, so
// that it is never shown as done.
//
// Spec: CLI-019
func TestRollout_TellsItsWatcherOfAnUnknownResult(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	former := w.container(oldDefinition(), true)
	w.put(state.WantedRunning, oldRelease, former, false)
	server := w.direct(1)
	server.Engine = lostStart{Engine: w.server}
	var progress []Progress
	server.Watch = func(p Progress) { progress = append(progress, p) }
	_, err := server.Deploy(t.Context(), w.wanted(StartFirst))
	var stopped *UnknownError
	if !errors.As(err, &stopped) {
		t.Fatalf("Deploy: got %v, want an *UnknownError for a start that was not answered", err)
	}
	if got, want := told(t, progress), "create_container start_container:unknown"; got != want {
		t.Errorf("progress:\n got %q\nwant %q", got, want)
	}
}
