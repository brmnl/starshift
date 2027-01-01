package operation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
)

// execMarker is an argument of the commands of the tests, which nothing
// that the operation reports or records may hold.
const execMarker = "marker-of-the-command"

// execProcess is the process of the containers of the tests of exec: a
// healthy one in which the commands of the tests run.
func execProcess() model.Process {
	process := healthy()
	process.Exec = func(command []string, stdin []byte) model.ExecResult {
		switch command[0] {
		case "fail":
			return model.ExecResult{Stdout: []byte("working\n"), Stderr: []byte("it failed\n"), Code: 7, After: 3 * time.Second}
		case "cat":
			return model.ExecResult{Stdout: stdin}
		case "absent":
			return model.ExecResult{Stdout: []byte("exec failed: no such file\r\n"), Code: 127, NotStarted: true}
		case "hang":
			return model.ExecResult{Never: true}
		}
		return model.ExecResult{Stdout: []byte("working\n"), After: 3 * time.Second}
	}
	return process
}

// execWorld is a world whose servers run the first release, in whose
// containers a command can run.
func execWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, shop)
	for _, name := range w.names {
		for _, reference := range []string{imageOne, imageTwo} {
			if err := w.servers[name].ImageRemove(t.Context(), reference); err != nil {
				t.Fatalf("ImageRemove: got %v, want no error", err)
			}
			w.servers[name].AddImage(model.Image{Process: execProcess(), StartPeriod: true}, reference)
		}
	}
	w.deployed()
	return w
}

// executed is one run of the command "exec" in a test.
type executed struct {
	attempt
	result         ExecResult
	stdout, stderr bytes.Buffer
}

// exec runs a command in the container of web on web1, with an
// interruption. through, where it is not nil, changes the engine of web1.
func (w *world) exec(ctx context.Context, run int, command string, interruption fault.Interruption, through func(engine.Engine) engine.Engine, change func(*ExecRequest)) *executed {
	w.tb.Helper()
	got := &executed{}
	got.attempt = w.injected(ctx, interruption, fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, _ *locks) {
		if through != nil {
			link := reach.links[web1]
			link.Engine = through(link.Engine)
			reach.links[web1] = link
		}
		server, _ := w.inventory.Server(web1)
		request := ExecRequest{
			Operation:   operationOf(run),
			Effective:   w.effective,
			Inventory:   w.inventory,
			Service:     web,
			Server:      server,
			Arguments:   []string{command, execMarker},
			Operator:    operator,
			ToolVersion: toolVersion,
			Reach:       reach,
			Events:      events,
			Clock:       w.clock,
			Streams:     engine.Streams{Stdout: &got.stdout, Stderr: &got.stderr},
		}
		if change != nil {
			change(&request)
		}
		got.result = Exec(ctx, request)
	})
	return got
}

// stored returns the content of every file of the state directory of a
// server.
func (w *world) stored(name string) string {
	w.tb.Helper()
	var all strings.Builder
	files := os.DirFS(w.servers[name].Files().Root())
	err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := fs.ReadFile(files, path)
		all.Write(content)
		return err
	})
	if err != nil || all.Len() == 0 {
		w.tb.Fatalf("read the state directory of %s: got %d bytes and %v, want its files", name, all.Len(), err)
	}
	return all.String()
}

// execCodes describes the errors of a result in one line.
func execCodes(result ExecResult) string { return codes(Result{Errors: result.Errors}) }

// A command runs in the current container of a service on the one server,
// its output is handed over, and the operation ends with its exit status.
// It creates and starts no container, takes no lock and contacts no other
// server. The audit log has its two entries, and neither they nor the
// events hold the command.
//
// Cases TSK-021-1 and TSK-021-2.
//
// Spec: TSK-021, TSK-022, TSK-025, TSK-029, TSK-030, STA-025, OPR-035
func TestExec_ExitStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		command        string
		class          exit.Class
		stdout, stderr string
	}{
		{command: "succeed", stdout: "working\n"},
		{command: "fail", class: 7, stdout: "working\n", stderr: "it failed\n"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			w := execWorld(t)
			before := w.identities(web1) + w.records(web1)
			got := w.exec(t.Context(), 2, tt.command, plain(), nil, nil)
			if got.result.Class != tt.class || got.result.Outcome != output.OutcomeExited || len(got.result.Errors) != 0 {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want %d and exited", got.result.Class, got.result.Outcome, execCodes(got.result), tt.class)
			}
			if got.stdout.String() != tt.stdout || got.stderr.String() != tt.stderr {
				t.Errorf("output: got %q and %q, want %q and %q", &got.stdout, &got.stderr, tt.stdout, tt.stderr)
			}
			if want := fmt.Sprintf("exec in web on web1: exited with status %d after 3s", tt.class); got.result.Line() != want {
				t.Errorf("final line: got %q, want %q", got.result.Line(), want)
			}
			if want := fmt.Sprintf("start end:exited:%d", tt.class); w.entries(web1, 2) != want {
				t.Errorf("audit entries: got %q, want %q", w.entries(web1, 2), want)
			}
			if after := w.identities(web1) + w.records(web1); after != before {
				t.Errorf("containers and records: got %q, want %q", after, before)
			}
			for _, call := range got.calls[web1] {
				if strings.Contains(call, "lock") || strings.HasPrefix(call, "ContainerCreate") || strings.HasPrefix(call, "ContainerStart") {
					t.Errorf("boundaries: got %q among them, want neither a lock nor a container", call)
				}
			}
			if len(got.calls[web2]) != 0 {
				t.Errorf("requests to web2: got %q, want none", got.calls[web2])
			}
			if strings.Contains(w.stored(web1), execMarker) || strings.Contains(fmt.Sprintf("%+v", got.events.events), execMarker) {
				t.Errorf("state directory and events: got the argument of the command in them, want it nowhere")
			}
		})
	}
}

// The options of the command reach the engine: the user, the working
// directory and the standard input. Without the option for the input the
// command has none.
//
// Spec: TSK-021, TSK-023, TSK-024
func TestExec_Options(t *testing.T) {
	t.Parallel()
	w := execWorld(t)
	seen := &watched{}
	through := func(e engine.Engine) engine.Engine { seen.Engine = e; return seen }
	got := w.exec(t.Context(), 2, "cat", plain(), through, func(r *ExecRequest) {
		r.User, r.WorkingDir, r.Streams.Stdin = "root", "/srv", strings.NewReader("select 1;\n")
	})
	if got.result.Class != 0 || got.stdout.String() != "select 1;\n" {
		t.Fatalf("command with an input: got the class %d, %q and the output %q, want 0 and its input", got.result.Class, execCodes(got.result), &got.stdout)
	}
	if seen.spec.User != "root" || seen.spec.WorkingDir != "/srv" || !seen.spec.Stdin || !slices.Equal(seen.spec.Command, []string{"cat", execMarker}) {
		t.Errorf("request: got %+v, want the user, the directory, an input and the arguments as they were given", seen.spec)
	}
	if got := w.exec(t.Context(), 3, "cat", plain(), through, nil); got.result.Class != 0 || seen.spec.Stdin || seen.spec.User != "" || seen.spec.WorkingDir != "" {
		t.Errorf("request without options: got %+v, want those of the container and no input", seen.spec)
	}
}

// A standard input that cannot be read to its end is stated, because the
// command takes the part that was read for the whole. A command that then
// ends with the status 0 gives the class 1 and an error, and the document
// holds its exit status beside that class. Another exit status stays as it
// is, and an outcome that is not known stays one. The warning is shown with
// --quiet too.
//
// Cases TSK-023-3 to TSK-023-5.
//
// Spec: TSK-023, TSK-021, CLI-028, CLI-030, TSK-030
func TestExec_InputThatCannotBeRead(t *testing.T) {
	t.Parallel()
	status := func(n int) *int { return &n }
	tests := []struct {
		name    string
		command string
		whole   bool
		class   exit.Class
		outcome output.Outcome
		codes   string
		exited  *int
		server  output.ServerOutcome
		entries string
	}{
		{name: "whole_input", command: "cat", whole: true, outcome: output.OutcomeExited, exited: status(0), server: output.ServerSucceeded, entries: "start end:exited:0"},
		{name: "status_0", command: "cat", class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.input_incomplete/1@web1", exited: status(0), server: output.ServerFailed, entries: "start end:exited:1:exec.input_incomplete"},
		{name: "another_status", command: "fail", class: 7, outcome: output.OutcomeExited, exited: status(7), server: output.ServerFailed, entries: "start end:exited:7"},
		{name: "outcome_not_known", command: "hang", class: exit.Partial, outcome: output.OutcomeUnknown, codes: "exec.outcome_unknown/5@web1", server: output.ServerUnknown, entries: "start end:unknown:5:exec.outcome_unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := execWorld(t)
			var input io.Reader = strings.NewReader("select 1;\n")
			if !tt.whole {
				input = io.MultiReader(input, iotest.ErrReader(errors.New("input/output error")))
			}
			through := func(e engine.Engine) engine.Engine { return e }
			if tt.command == "hang" {
				through = func(e engine.Engine) engine.Engine {
					return &interruptedExec{Engine: e, clock: w.servers[web1].Clock(), do: func() {}}
				}
			}
			got := w.exec(t.Context(), 2, tt.command, plain(), through, func(r *ExecRequest) { r.Streams.Stdin = input })
			if got.result.Class != tt.class || got.result.Outcome != tt.outcome || execCodes(got.result) != tt.codes {
				t.Errorf("result: got the class %d, the outcome %s and %q, want %d, %s and %q", got.result.Class, got.result.Outcome, execCodes(got.result), tt.class, tt.outcome, tt.codes)
			}
			if tt.command == "cat" && got.stdout.String() != "select 1;\n" {
				t.Errorf("output: got %q, want the part that was read", &got.stdout)
			}
			if entries := w.entries(web1, 2); entries != tt.entries {
				t.Errorf("audit entries: got %q, want %q", entries, tt.entries)
			}

			var shown bytes.Buffer
			quiet := output.NewRun(output.RunSetup{Settings: output.Settings{Level: output.Quiet}, Stdout: io.Discard, Stderr: &shown, Now: w.clock.Now})
			for _, event := range got.events.events {
				quiet.Emit(event)
			}
			summary, err := quiet.Finish(output.Final{Class: got.result.Class, Outcome: got.result.Outcome, StateAfter: output.AfterUnchanged})
			if err != nil {
				t.Fatalf("Finish: got %v, want no error", err)
			}
			document := NewExecDocument(toolVersion, summary, got.result)
			warned := len(document.Warnings) == 1 && document.Warnings[0].Code == warningInput
			if warned == tt.whole || strings.Contains(shown.String(), string(warningInput)) == tt.whole {
				t.Errorf("warning: got %q on standard error with --quiet and %+v in the document, want %s in both: %t", &shown, document.Warnings, warningInput, !tt.whole)
			}
			if document.ExitClass != tt.class || document.Outcome != tt.outcome || (len(document.Errors) > 0) != (tt.codes != "") || document.Servers[0].Outcome != tt.server {
				t.Errorf("document: got the class %d, the outcome %s, %d errors and the server %s, want %d, %s, an error: %t and %s", document.ExitClass, document.Outcome, len(document.Errors), document.Servers[0].Outcome, tt.class, tt.outcome, tt.codes != "", tt.server)
			}
			if found := document.Exec.ExitStatus; (found == nil) != (tt.exited == nil) || found != nil && *found != *tt.exited {
				t.Errorf("exit status of the command in the document: got %v, want %v", found, tt.exited)
			}
		})
	}
}

// early is an engine whose stream of a command ends before its end, while
// the command runs to its own.
type early struct{ engine.Engine }

func (e early) ExecStart(ctx context.Context, id string, streams engine.Streams) error {
	if err := e.Engine.ExecStart(ctx, id, streams); err != nil {
		return err
	}
	return &engine.NoAnswerError{Request: "ExecStart", Err: io.ErrUnexpectedEOF}
}

// A part of the output that is missing is stated, because nothing else
// tells it from the whole: it could not be written on the operator
// machine, or its stream ended early. A missing end entry of the audit log
// is stated as well. A command that ended with the status 0 then gives the
// class 1 with one error for each of them, which says that the command
// itself completed. Another exit status stays as it is, and an outcome
// that is not known stays one. The document holds the exit status beside
// the class.
//
// Cases TSK-021-7 to TSK-021-11, and STA-025-12.
//
// Spec: TSK-010, TSK-021, TSK-030, CLI-028, CLI-030, STA-025
func TestExec_WhatIsMissingAfterTheCommand(t *testing.T) {
	t.Parallel()
	full := errors.New("write /dev/stdout: no space left on device")
	status := func(n int) *int { return &n }
	tests := []struct {
		name    string
		command string
		written error
		early   bool
		noEnd   bool
		cut     bool
		class   exit.Class
		outcome output.Outcome
		codes   string
		exited  *int
		entries string
		warned  string
	}{
		{name: "nothing", command: "succeed", outcome: output.OutcomeExited, exited: status(0), entries: "start end:exited:0"},
		{name: "not_written", command: "succeed", written: full, class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.output_incomplete/1@web1", exited: status(0), entries: "start end:exited:1:exec.output_incomplete", warned: "exec.output_incomplete"},
		{name: "not_written_and_another_status", command: "fail", written: full, class: 7, outcome: output.OutcomeExited, exited: status(7), entries: "start end:exited:7", warned: "exec.output_incomplete"},
		{name: "not_written_and_outcome_not_known", command: "hang", written: full, class: exit.Partial, outcome: output.OutcomeUnknown, codes: "exec.outcome_unknown/5@web1", entries: "start end:unknown:5:exec.outcome_unknown", warned: "exec.output_incomplete"},
		{name: "ended_early", command: "succeed", early: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.output_incomplete/1@web1", exited: status(0), entries: "start end:exited:1:exec.output_incomplete", warned: "exec.output_incomplete"},
		{name: "ended_early_and_another_status", command: "fail", early: true, class: 7, outcome: output.OutcomeExited, exited: status(7), entries: "start end:exited:7", warned: "exec.output_incomplete"},
		{name: "end_entry", command: "succeed", noEnd: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "audit.command_end_failed/1@web1", exited: status(0), entries: "start", warned: "audit.end_not_appended"},
		{name: "end_entry_and_another_status", command: "fail", noEnd: true, class: 7, outcome: output.OutcomeExited, exited: status(7), entries: "start", warned: "audit.end_not_appended"},
		{
			name: "everything", command: "cat", written: full, early: true, noEnd: true, cut: true, class: exit.Failed, outcome: output.OutcomeFailed, exited: status(0), entries: "start",
			codes:  "exec.input_incomplete/1@web1 exec.output_incomplete/1@web1 audit.command_end_failed/1@web1",
			warned: "exec.input_incomplete exec.output_incomplete exec.output_incomplete audit.end_not_appended",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := execWorld(t)
			through := func(e engine.Engine) engine.Engine {
				switch {
				case tt.command == "hang":
					return &interruptedExec{Engine: e, clock: w.servers[web1].Clock(), do: func() {}}
				case tt.early:
					return early{Engine: e}
				}
				return e
			}
			change := func(r *ExecRequest) {
				r.Written = func() error { return tt.written }
				if tt.cut {
					r.Streams.Stdin = iotest.ErrReader(errors.New("input/output error"))
				}
			}
			interruption := plain()
			if tt.noEnd {
				// The end entry is the last request of the command.
				interruption = fault.Interruption{Kind: fault.LostBefore, Server: web1, At: len(execWorld(t).exec(t.Context(), 2, tt.command, plain(), through, change).calls[web1])}
			}
			got := w.exec(t.Context(), 2, tt.command, interruption, through, change)
			if got.result.Class != tt.class || got.result.Outcome != tt.outcome || execCodes(got.result) != tt.codes {
				t.Errorf("result: got the class %d, the outcome %s and %q, want %d, %s and %q", got.result.Class, got.result.Outcome, execCodes(got.result), tt.class, tt.outcome, tt.codes)
			}
			if entries := w.entries(web1, 2); entries != tt.entries {
				t.Errorf("audit entries: got %q, want %q", entries, tt.entries)
			}
			var warned []string
			for _, event := range got.events.events {
				if warning, is := event.(output.Warned); is {
					warned = append(warned, string(warning.Code))
				}
			}
			if strings.Join(warned, " ") != tt.warned {
				t.Errorf("warnings: got %q, want %q", warned, tt.warned)
			}
			for _, failure := range got.result.Errors {
				if tt.class == exit.Failed && (!strings.Contains(failure.Observed, "completed and exited with status 0") || failure.Scope.Server != web1) {
					t.Errorf("error %s: got the observation %q and the server %q, want that the command completed with the status 0 on web1", failure.Code, failure.Observed, failure.Scope.Server)
				}
			}
			document := NewExecDocument(toolVersion, output.Summary{}, got.result)
			if document.ExitClass != tt.class || (document.Servers[0].Outcome == output.ServerSucceeded) != (tt.class == exit.Success) {
				t.Errorf("document: got the class %d and the server %s, want %d", document.ExitClass, document.Servers[0].Outcome, tt.class)
			}
			if found := document.Exec.ExitStatus; (found == nil) != (tt.exited == nil) || found != nil && *found != *tt.exited {
				t.Errorf("exit status of the command in the document: got %v, want %v", found, tt.exited)
			}
		})
	}
}

// watched is an engine that keeps what an exec was created with.
type watched struct {
	engine.Engine
	spec engine.ExecSpec
}

func (e *watched) ExecCreate(ctx context.Context, id string, spec engine.ExecSpec) (string, error) {
	e.spec = spec
	return e.Engine.ExecCreate(ctx, id, spec)
}

// The command runs in the current container whichever release created it:
// after a release that did not touch the service, that is the container of
// the release before.
//
// Case TSK-022-4.
//
// Spec: TSK-022
func TestExec_ContainerOfAnEarlierRelease(t *testing.T) {
	t.Parallel()
	w := execWorld(t)
	if result := w.attempt(t.Context(), 1, w.two(), plain(), func(r *Request, _ fleet) {
		scope, err := w.inventory.Scope(nil, []string{worker})
		if err != nil {
			t.Fatalf("Scope: got %v, want no error", err)
		}
		r.Plan.Scope, r.Plan.Options.LimitedToServices = scope, true
	}); result.result.Class != exit.Success {
		t.Fatalf("deployment of worker: got the class %d with %q, want 0", result.result.Class, codes(result.result))
	}
	got := w.exec(t.Context(), 2, "succeed", plain(), nil, nil)
	if got.result.Class != 0 || !strings.Contains(got.result.Container, releaseOne[len(releaseOne)-8:]) {
		t.Errorf("exec: got the class %d in the container %q, want 0 in that of the first release", got.result.Class, got.result.Container)
	}
}

// A service that is not running is refused with exit class 4 and its
// state, before anything is written. Nothing is created or started.
//
// Case TSK-021-3.
//
// Spec: TSK-021, OPR-003
func TestExec_ServiceThatDoesNotRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, code, state, next string
		setup                   func(t *testing.T) *world
	}{
		{
			name: "not_deployed", code: "service.not_deployed/4@web1", state: "not deployed", next: "starshift deploy",
			setup: func(t *testing.T) *world { t.Helper(); return newWorld(t, shop) },
		},
		{
			name: "down", code: "service.not_running/4@web1", state: "down", next: "starshift status",
			setup: func(t *testing.T) *world {
				t.Helper()
				w := execWorld(t)
				listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
				if err != nil || len(listed) != 1 {
					t.Fatalf("containers of web: got %d and %v, want one", len(listed), err)
				}
				if err := w.servers[web1].ContainerKill(t.Context(), listed[0].ID, engine.SignalKill); err != nil {
					t.Fatalf("ContainerKill: got %v, want no error", err)
				}
				return w
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := tt.setup(t)
			got := w.exec(t.Context(), 2, "succeed", plain(), nil, nil)
			if got.result.Class != exit.Refused || got.result.Outcome != output.OutcomeRefused || execCodes(got.result) != tt.code {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want 4, refused and %q", got.result.Class, got.result.Outcome, execCodes(got.result), tt.code)
			}
			failure := got.result.Errors[0]
			if !strings.HasSuffix(failure.Message, "its state is "+tt.state) || !slices.ContainsFunc(failure.Next, func(a exit.Action) bool { return a.Command == tt.next }) {
				t.Errorf("error: got %+v, want the state %q and the command %q", failure, tt.state, tt.next)
			}
			if w.entries(web1, 2) != "" || strings.Contains(got.boundaries(web1), "ExecCreate") || got.result.Line() != "" {
				t.Errorf("after the refusal: got the entries %q and the boundaries %q, want no entry and no command", w.entries(web1, 2), got.boundaries(web1))
			}
		})
	}
}

// A command works while another operation holds the lock of the project
// and environment.
//
// Case TSK-025-1.
//
// Spec: TSK-025
func TestExec_WhileTheLockIsHeld(t *testing.T) {
	t.Parallel()
	w := execWorld(t)
	var got *executed
	// The command is run while the rollout of a deployment begins, which
	// holds the lock of every server at that moment.
	deployment := w.attempt(t.Context(), 1, w.two(), plain(), func(r *Request, _ fleet) {
		r.Events = &during{recorder: r.Events.(*recorder), do: func() {
			if w.free(web1) {
				t.Errorf("lock of web1 during the rollout: got it free, want it held")
			}
			events := &recorder{}
			server, _ := w.inventory.Server(web1)
			got = &executed{}
			got.result = Exec(t.Context(), ExecRequest{
				Operation: operationOf(2), Effective: w.effective, Inventory: w.inventory, Service: web, Server: server,
				Arguments: []string{"succeed"}, Operator: operator, ToolVersion: toolVersion, Reach: w.direct(), Events: events, Clock: w.clock,
				Streams: engine.Streams{Stdout: &got.stdout, Stderr: &got.stderr},
			})
		}}
	})
	if got == nil || got.result.Class != 0 || got.result.Outcome != output.OutcomeExited {
		t.Fatalf("exec during a deployment: got %+v, want the exit status 0", got)
	}
	if deployment.result.Class != exit.Success {
		t.Errorf("deployment: got the class %d with %q, want 0", deployment.result.Class, codes(deployment.result))
	}
}

// during is a reporter that does something once, when the rollout phase
// of an operation begins.
type during struct {
	*recorder
	do func()
}

func (d *during) Emit(e output.Event) {
	if begun, is := e.(output.PhaseStarted); is && begun.Phase == output.PhaseRollout && d.do != nil {
		do := d.do
		d.do = nil
		do()
	}
	d.recorder.Emit(e)
}

// A command that cannot be started in the container ends with exit class
// 1, and its audit entry states that it failed.
//
// Spec: TSK-021, TSK-030
func TestExec_CommandThatCannotBeStarted(t *testing.T) {
	t.Parallel()
	w := execWorld(t)
	got := w.exec(t.Context(), 2, "absent", plain(), nil, nil)
	if got.result.Class != exit.Failed || execCodes(got.result) != "exec.not_started/1@web1" || got.result.Run.ExitStatus != nil {
		t.Errorf("result: got the class %d with %q and the run %+v, want 1, exec.not_started and no exit status", got.result.Class, execCodes(got.result), got.result.Run)
	}
	if entries := w.entries(web1, 2); entries != "start end:failed:1:exec.not_started" {
		t.Errorf("audit entries: got %q, want the outcome failed with the code", entries)
	}
}

// interruptedExec is an engine whose first exec is interrupted after five
// seconds by what the test does then.
type interruptedExec struct {
	engine.Engine
	clock *model.Clock
	do    func()
	begun int
}

func (i *interruptedExec) ExecStart(ctx context.Context, id string, streams engine.Streams) error {
	i.begun++
	limited, release := i.clock.WithTimeout(ctx, 5*time.Second)
	err := i.Engine.ExecStart(limited, id, streams)
	release()
	i.do()
	return err
}

// The outcome of a command whose end was not observed is unknown, and the
// command is not run again: after a lost connection, when its container
// was removed, and at the limit of --timeout with exit class 5, and after
// a signal with the status of the signal. The error says that the command
// may still be running.
//
// Cases TSK-021-6 and TSK-026-1.
//
// Spec: TSK-021, TSK-025, TSK-026, TSK-030, CLI-032
func TestExec_OutcomeThatIsNotKnown(t *testing.T) {
	t.Parallel()
	const mayRun = "may still be running in the container"
	tests := []struct {
		name string
		// reason ends the work of the invocation, and remove removes the
		// container. Without either the connection is lost.
		reason   *stop.EndError
		remove   bool
		class    exit.Class
		outcome  output.Outcome
		code     string
		observed string
	}{
		{name: "connection_lost", class: exit.Partial, outcome: output.OutcomeUnknown, code: "exec.outcome_unknown", observed: mayRun},
		{name: "container_removed", remove: true, class: exit.Partial, outcome: output.OutcomeUnknown, code: "exec.outcome_unknown", observed: "ended with its container"},
		{name: "limit_reached", reason: &stop.EndError{}, class: exit.Partial, outcome: output.OutcomeUnknown, code: "timeout.invocation", observed: mayRun},
		{name: "signal", reason: &stop.EndError{Signal: stop.Interrupt}, class: exit.Interrupted, outcome: output.OutcomeInterrupted, code: "interrupted.signal", observed: mayRun},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := execWorld(t)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			eng := &interruptedExec{clock: w.servers[web1].Clock(), do: func() {}}
			switch {
			case tt.remove:
				eng.do = func() {
					listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
					if err == nil && len(listed) == 1 {
						err = w.servers[web1].ContainerRemove(t.Context(), listed[0].ID, engine.RemoveOptions{Force: true})
					}
					if err != nil {
						t.Errorf("remove the container of web: got %v, want no error", err)
					}
				}
			case tt.reason != nil:
				eng.do = func() { cancel(tt.reason) }
			}
			got := w.exec(ctx, 2, "hang", plain(), func(e engine.Engine) engine.Engine { eng.Engine = e; return eng }, nil)
			if got.result.Class != tt.class || got.result.Outcome != tt.outcome || len(got.result.Errors) != 1 || string(got.result.Errors[0].Code) != tt.code {
				t.Fatalf("result: got the class %d, the outcome %s and %q, want %d, %s and %s", got.result.Class, got.result.Outcome, execCodes(got.result), tt.class, tt.outcome, tt.code)
			}
			if !strings.Contains(got.result.Errors[0].Observed, tt.observed) {
				t.Errorf("observed state: got %q, want %q in it", got.result.Errors[0].Observed, tt.observed)
			}
			if got.result.Run.Outcome != audit.Unknown || got.result.Run.ExitStatus != nil || eng.begun != 1 {
				t.Errorf("run: got %+v after %d starts, want the outcome unknown without an exit status after one", got.result.Run, eng.begun)
			}
			if want := fmt.Sprintf("start end:unknown:%d:%s", tt.class, tt.code); w.entries(web1, 2) != want {
				t.Errorf("audit entries: got %q, want %q", w.entries(web1, 2), want)
			}
			if document := NewExecDocument(toolVersion, output.Summary{}, got.result); document.Exec == nil || document.Exec.ExitStatus != nil || document.Exec.Outcome == nil || *document.Exec.Outcome != "unknown" {
				t.Errorf("document: got %+v, want the outcome unknown and no exit status", document.Exec)
			}
		})
	}
}

// A connection that is lost before the command was started ends the
// operation with exit class 5 or, where nothing was written yet, 4, and
// in no case is a command started.
//
// Spec: TSK-026, CLI-028
func TestExec_ConnectionLostBeforeTheStart(t *testing.T) {
	t.Parallel()
	w := execWorld(t)
	calls := w.exec(t.Context(), 2, "succeed", plain(), nil, nil).calls[web1]
	start := slices.Index(calls, "ExecStart")
	create := slices.Index(calls, "ExecCreate")
	if create < 0 || start != create+1 {
		t.Fatalf("boundaries: got %q, want the creation and the start of the command", calls)
	}
	for _, at := range []int{1, create + 1} {
		got := w.exec(t.Context(), 2+at, "succeed", fault.Interruption{Kind: fault.LostBefore, Server: web1, At: at}, nil, nil)
		if got.result.Class == exit.Success || got.result.Run.Outcome != audit.NotStarted || slices.Contains(got.calls[web1], "ExecStart") {
			t.Errorf("loss at the boundary %d: got the class %d, the run %+v and %q, want a failure without a start", at, got.result.Class, got.result.Run, got.calls[web1])
		}
	}
}
