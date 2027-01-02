package operation

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// shortLog is an engine whose followed log ends before its end, while the
// task runs to its own.
type shortLog struct{ engine.Engine }

func (e shortLog) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	if err := e.Engine.ContainerFollow(ctx, id, streams); err != nil {
		return err
	}
	return &engine.NoAnswerError{Request: "ContainerFollow", Err: io.ErrUnexpectedEOF}
}

// A run that lost a part of the output of its task, or whose end entry
// could not be appended, ends with exit class 1 where the command ended
// with the status 0, with one error for each, which names the server and
// says that the command itself completed. Another status stays as it is,
// with a warning. On several servers the run of each is judged on its own.
//
// Cases TSK-012-5 to TSK-012-8 and TSK-017-6.
//
// Spec: TSK-007, TSK-010, TSK-012, TSK-017, TSK-030, CLI-028, CLI-030, STA-025
func TestTask_WhatIsMissingAfterTheCommand(t *testing.T) {
	t.Parallel()
	full := errors.New("write /dev/stdout: no space left on device")
	tests := []struct {
		name    string
		servers []string
		command string
		written bool
		early   bool
		noEnd   bool
		class   exit.Class
		outcome output.Outcome
		codes   string
		entries string
		warned  string
		failed  string
	}{
		{name: "nothing", command: "bin/succeed", outcome: output.OutcomeExited, entries: "start end:exited:0"},
		{name: "not_written", command: "bin/succeed", written: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.output_incomplete/1@web1", entries: "start end:exited:1:exec.output_incomplete", warned: "exec.output_incomplete", failed: web1},
		{name: "not_written_and_another_status", command: "bin/fail", written: true, class: 3, outcome: output.OutcomeExited, entries: "start end:exited:3", warned: "exec.output_incomplete", failed: web1},
		{name: "ended_early", command: "bin/succeed", early: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.output_incomplete/1@web1", entries: "start end:exited:1:exec.output_incomplete", warned: "exec.output_incomplete", failed: web1},
		{name: "end_entry", command: "bin/succeed", noEnd: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "audit.command_end_failed/1@web1", entries: "start", warned: "audit.end_not_appended", failed: web1},
		{name: "end_entry_and_another_status", command: "bin/fail", noEnd: true, class: 3, outcome: output.OutcomeExited, entries: "start", warned: "audit.end_not_appended", failed: web1},
		{
			name: "both", command: "bin/succeed", written: true, early: true, noEnd: true, class: exit.Failed, outcome: output.OutcomeFailed, entries: "start", failed: web1,
			codes: "exec.output_incomplete/1@web1 audit.command_end_failed/1@web1", warned: "exec.output_incomplete exec.output_incomplete audit.end_not_appended",
		},
		{name: "one_of_two_servers", servers: []string{web1, web2}, command: "bin/succeed", written: true, class: exit.Failed, outcome: output.OutcomeFailed, codes: "exec.output_incomplete/1@web1", entries: "start end:exited:1:exec.output_incomplete", warned: "exec.output_incomplete", failed: web1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.servers == nil {
				tt.servers = []string{web1}
			}
			change := func(r *TaskRequest) {
				r.Written = func(server string) error {
					if tt.written && server == web1 {
						return full
					}
					return nil
				}
				if tt.early {
					reach := r.Reach.(fleet)
					link := reach.links[web1]
					link.Engine = shortLog{link.Engine}
					reach.links[web1] = link
				}
			}
			interruption := plain()
			if tt.noEnd {
				// The end entry is the last request of the run.
				interruption = fault.Interruption{Kind: fault.LostBefore, Server: web1, At: len(taskWorld(t).task(t.Context(), 2, tt.servers, tt.command, plain(), change).calls[web1])}
			}
			w := taskWorld(t)
			got := w.task(t.Context(), 2, tt.servers, tt.command, interruption, change)
			if got.result.Class != tt.class || got.result.Outcome != tt.outcome || taskCodes(got.result) != tt.codes {
				t.Errorf("result: got the class %d, the outcome %s and %q, want %d, %s and %q", got.result.Class, got.result.Outcome, taskCodes(got.result), tt.class, tt.outcome, tt.codes)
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
			// The container of a run whose output was lost stays, and the
			// error names it with the command that reads its log.
			kept := strings.Contains(tt.codes, "exec.output_incomplete")
			if left := w.taskContainers(); (len(left) == 1) != (kept || tt.class == 3) {
				t.Errorf("task containers on web1: got %v, want one after a lost output and after another status", left)
			}
			for _, failure := range got.result.Errors {
				if name := got.result.Runs[0].Container; failure.Code == exit.ExecOutputIncomplete && (failure.Next[0].Command != "docker container logs "+name || !strings.Contains(failure.Observed, name)) {
					t.Errorf("error about the output: got %q and %+v, want the container %s named and the command that reads its log", failure.Observed, failure.Next, name)
				}
				if !strings.Contains(failure.Observed, "completed and exited with status 0") {
					t.Errorf("error %s: got the observation %q, want that the command completed with the status 0", failure.Code, failure.Observed)
				}
			}
			document := NewTaskDocument(toolVersion, output.Summary{}, got.result)
			for at, server := range document.Servers {
				if (server.Outcome != output.ServerSucceeded) != (server.Name == tt.failed) {
					t.Errorf("document: got the outcome %s of %s, want a failure only of %q", server.Outcome, server.Name, tt.failed)
				}
				if document.Runs[at].ExitStatus == nil {
					t.Errorf("document: got no exit status of %s, want that of the command", server.Name)
				}
			}
		})
	}
}
