package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// logsWorld is one model server with one container of web that wrote
// three lines, as the command logs reaches it.
type logsWorld struct {
	server *model.Server
	source source
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	run    *logsRun
}

// newLogsWorld starts the container of a model server. exits makes its
// process end after one minute.
func newLogsWorld(t *testing.T, options model.Options, exits bool) *logsWorld {
	t.Helper()
	ctx := t.Context()
	const image = "registry.example.com/myapp/web@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	server := model.New(t, model.NewClock(), options)
	process := model.Process{Output: []string{"one", "two", "three"}}
	if exits {
		process.Exit = &model.Exit{After: time.Minute}
	}
	server.AddImage(model.Image{Process: process}, image)
	id, err := server.ContainerCreate(ctx, engine.ContainerSpec{Name: "myapp-default-web-a", Image: image})
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if err := server.ContainerStart(ctx, id); err != nil {
		t.Fatalf("ContainerStart: got %v, want no error", err)
	}
	w := &logsWorld{server: server, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	reached := &watched{contact: &contact{server: inventory.Server{Name: "web1"}}, link: operations.Link{Engine: server}}
	w.source = source{server: reached, service: "web", container: engine.ContainerSummary{ID: id, Name: "myapp-default-web-a"}, prefix: "web1/web/r | "}
	w.run = &logsRun{
		a:    &app{messages: output.NewMessages(w.stderr, output.Settings{})},
		sink: &logSink{out: w.stdout},
	}
	return w
}

// texts returns the lines of standard output without their attribution.
func (w *logsWorld) texts() string {
	var all []string
	for line := range strings.Lines(w.stdout.String()) {
		all = append(all, strings.TrimSuffix(strings.TrimPrefix(line, "web1/web/r | "), "\n"))
	}
	return strings.Join(all, " ")
}

// The read of one container prints the lines that the engine returns for
// the selection, each with its attribution: the last lines, every line,
// or the last lines of a range that an upper bound ends, which are
// counted on the operator machine. A container without a line in the
// range is named in a notice, and so is a container whose log driver
// cannot be read; neither is an error. An engine that refuses the read
// for another reason is one.
//
// Spec: OPR-016, OPR-017, OPR-018, OPR-020
func TestLogs_ReadOne(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		options logsOptions
		engine  model.Options
		removed bool
		want    string
		notice  string
		code    exit.Code
	}{
		{name: "last_lines", options: logsOptions{tail: 2}, want: "two three"},
		{name: "every_line", options: logsOptions{tail: engine.AllLines}, want: "one two three"},
		{name: "no_line", options: logsOptions{tail: 0}, notice: "The container myapp-default-web-a on web1 has no line in the selected range."},
		{name: "last_lines_of_a_range", options: logsOptions{tail: 2, until: time.Now().Add(time.Hour)}, want: "two three"},
		{name: "range_before_the_log", options: logsOptions{tail: engine.AllLines, until: time.Unix(1, 0)}, notice: "has no line in the selected range"},
		// Case OPR-020-1.
		{name: "driver_that_cannot_be_read", options: logsOptions{tail: 2}, engine: model.Options{UnreadableLogs: true}, notice: "The log of the container myapp-default-web-a on web1 cannot be read: the Docker Engine does not read its log driver"},
		{name: "container_that_was_removed", options: logsOptions{tail: 2}, removed: true, code: exit.LogsReadFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newLogsWorld(t, test.engine, false)
			w.run.options = test.options
			if test.removed {
				if err := w.server.ContainerRemove(t.Context(), w.source.container.ID, engine.RemoveOptions{Force: true}); err != nil {
					t.Fatalf("ContainerRemove: got %v, want no error", err)
				}
			}
			w.run.readOne(t.Context(), w.source)
			if got := w.texts(); got != test.want {
				t.Errorf("lines: got %q, want %q", got, test.want)
			}
			if !strings.Contains(w.stderr.String(), test.notice) || (test.notice == "" && w.stderr.Len() != 0) {
				t.Errorf("notices: got %q, want %q", w.stderr.String(), test.notice)
			}
			code := exit.Code("")
			if len(w.run.errs) > 0 {
				code = w.run.errs[0].Code
			}
			if code != test.code || len(w.run.errs) > 1 {
				t.Errorf("errors: got %v, want the code %q", w.run.errs, test.code)
			}
		})
	}
}

// A followed log ends when its container has stopped, which a notice
// states and which is no error, and when the work of the invocation
// ends, which states nothing. The lines that were selected are printed
// before the new ones.
//
// Spec: OPR-019
func TestLogs_Follow(t *testing.T) {
	t.Parallel()
	t.Run("container_that_stops", func(t *testing.T) {
		t.Parallel()
		w := newLogsWorld(t, model.Options{}, true)
		w.run.options = logsOptions{tail: 1, follow: true}
		w.run.followAll(t.Context(), []source{w.source})
		if got := w.texts(); got != "three" || len(w.run.errs) != 0 || !strings.Contains(w.stderr.String(), "The container myapp-default-web-a on web1 has stopped; its log is not followed any more.") {
			t.Errorf("followed log: got %q, the errors %v and %q, want the last line, no error and the notice of the end", got, w.run.errs, w.stderr.String())
		}
	})
	t.Run("work_that_ends", func(t *testing.T) {
		t.Parallel()
		w := newLogsWorld(t, model.Options{}, true)
		w.run.options = logsOptions{tail: engine.AllLines, follow: true}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		w.run.followAll(ctx, []source{w.source})
		if len(w.run.errs) != 0 || w.stderr.Len() != 0 {
			t.Errorf("followed log whose work ended: got the errors %v and %q, want neither an error nor a notice", w.run.errs, w.stderr.String())
		}
	})
}
