package output

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// A deployment to three servers that fails on the second: the summary
// has three rows with the outcomes succeeded, failed and not_started,
// each with the release that the server runs, the release before and the
// time spent on it. The environment is reported as mixed, with the
// commands that settle it.
//
// Spec: CLI-020, REL-035
func TestSummary_FailedOnOneServer(t *testing.T) {
	got := play(t, failedOnOne(), Settings{Progress: PlainLines}, wideTerminal)
	want := []ServerResult{
		{Name: "web-1", Batch: 1, Outcome: ServerSucceeded, Release: sampleRelease, Before: sampleBefore, Duration: 8 * time.Second},
		{Name: "web-2", Batch: 2, Outcome: ServerFailed, Release: sampleBefore, Before: sampleBefore, Detail: "web: the new container did not become ready", Duration: 31600 * time.Millisecond},
		{Name: "web-3", Outcome: ServerNotStarted, Release: sampleBefore, Before: sampleBefore},
	}
	if len(got.summary.Servers) != len(want) {
		t.Fatalf("servers of the summary: got %d, want %d", len(got.summary.Servers), len(want))
	}
	for i, server := range got.summary.Servers {
		services := server.Services
		server.Services = nil
		if server.Name != want[i].Name || server.Batch != want[i].Batch || server.Outcome != want[i].Outcome || server.Release != want[i].Release ||
			server.Before != want[i].Before || server.Detail != want[i].Detail || server.Duration != want[i].Duration {
			t.Errorf("server %d: got %+v, want %+v", i+1, server, want[i])
		}
		if i < 2 && (len(services) != 1 || services[0].Name != "web") {
			t.Errorf("services of the server %s: got %v, want the service web", server.Name, services)
		}
	}
	if services := got.summary.Servers[1].Services; services[0].Outcome != ServiceFailed || services[0].Duration != 31600*time.Millisecond {
		t.Errorf("service of web-2: got %+v, want the outcome failed after 31.6s", services[0])
	}
	if !got.summary.Mixed() {
		t.Errorf("Mixed(): got false, want true: the servers do not all run the same release")
	}
	for _, text := range []string{
		"  SERVER  BATCH  OUTCOME      RELEASE                   BEFORE                    DURATION  DETAIL\n",
		"  web-1   1      succeeded    20261229-101502-8b1f4e7a  20261228-170233-0d4e5f6c  8.0s\n",
		"  web-2   2      failed       20261228-170233-0d4e5f6c  20261228-170233-0d4e5f6c  31.6s     web: the new container did not become ready\n",
		"  web-3   -      not_started  20261228-170233-0d4e5f6c  20261228-170233-0d4e5f6c  0.0s\n",
		"The environment is mixed: the targeted servers do not all run the same release.\n",
		"         starshift deploy --version 3f9a1c2b --servers web-2,web-3\n",
		"         starshift rollback 20261228-170233-0d4e5f6c --servers web-1\n",
		"deploy: ended in a partial state\n",
		"  Duration:     43.9s\n",
		"  Outcome:      partial (exit class 5)\n",
	} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("summary: got no %q in\n%s", text, got.stdout)
		}
	}
}

// A deployment in which every server runs the release already: every row
// shows unchanged, and the summary says that nothing needed to change.
//
// Spec: CLI-020
func TestSummary_Unchanged(t *testing.T) {
	got := play(t, unchanged(), Settings{Progress: PlainLines}, wideTerminal)
	if got.summary.Class != exit.Success || got.summary.Outcome != OutcomeUnchanged || got.summary.Mixed() {
		t.Errorf("summary: got the class %d, the outcome %q and mixed %t, want 0, unchanged and false", got.summary.Class, got.summary.Outcome, got.summary.Mixed())
	}
	for _, server := range got.summary.Servers {
		if server.Outcome != ServerUnchanged || server.Batch != 0 {
			t.Errorf("server %s: got the outcome %q in the batch %d, want unchanged and no batch", server.Name, server.Outcome, server.Batch)
		}
	}
	for _, text := range []string{
		"deploy: nothing needed to change\n",
		"  Duration:     3.0s\n",
		"  Outcome:      unchanged (exit class 0)\n",
		"  web-2   -      unchanged  20261229-101502-8b1f4e7a  20261229-101502-8b1f4e7a  0.0s\n",
	} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("summary: got no %q in\n%s", text, got.stdout)
		}
	}
}

// The summary names the path of the local log file always after a
// failure, and otherwise with --verbose.
//
// Spec: CLI-020
func TestSummary_LogFile(t *testing.T) {
	line := "\nLog file: " + sampleLogFile + "\n"
	tests := []struct {
		name     string
		scenario scenario
		level    Level
		want     bool
	}{
		{name: "failed_quiet", scenario: failedOnOne(), level: Quiet, want: true},
		{name: "failed_normal", scenario: failedOnOne(), level: Normal, want: true},
		{name: "interrupted_normal", scenario: interrupted(), level: Normal, want: true},
		{name: "succeeded_quiet", scenario: succeeded(), level: Quiet},
		{name: "succeeded_normal", scenario: succeeded(), level: Normal},
		{name: "succeeded_verbose", scenario: succeeded(), level: Verbose, want: true},
		{name: "succeeded_debug", scenario: succeeded(), level: Debug, want: true},
		{name: "unchanged_verbose", scenario: unchanged(), level: Verbose, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := play(t, tt.scenario, Settings{Level: tt.level, Progress: PlainLines}, wideTerminal)
			if strings.HasSuffix(got.stdout, line) != tt.want {
				t.Errorf("summary: got the path of the log file named %t, want %t, in\n%s", !tt.want, tt.want, got.stdout)
			}
			if got.summary.LogFile != sampleLogFile {
				t.Errorf("log file of the summary: got %q, want %q at every level", got.summary.LogFile, sampleLogFile)
			}
		})
	}
	t.Run("no_log_file", func(t *testing.T) {
		text := Summary{Command: "deploy", Class: exit.Failed, Outcome: OutcomeFailed}.Text(Debug, false)
		if strings.Contains(text, "Log file") {
			t.Errorf("summary without a log file: got %q, want no line for it", text)
		}
	})
}

// The summary states the total elapsed time and the elapsed time of each
// phase that ran, and the time spent on each server.
//
// Spec: REL-036, CLI-020
func TestSummary_Durations(t *testing.T) {
	got := play(t, succeeded(), Settings{Progress: PlainLines}, wideTerminal)
	want := []PhaseResult{
		{PhaseValidate, StateDone, 200 * time.Millisecond},
		{PhaseBuild, StateDone, 45 * time.Second},
		{PhaseCheck, StateDone, 2 * time.Second},
		{PhasePublish, StateDone, 5 * time.Second},
		{PhaseLock, StateDone, 400 * time.Millisecond},
		{PhasePreflight, StateDone, 2 * time.Second},
		{PhasePrepare, StateDone, 300 * time.Millisecond},
		{PhaseRollout, StateDone, 44 * time.Second},
		{PhaseFinalise, StateDone, 300 * time.Millisecond},
	}
	if len(got.summary.Phases) != len(want) {
		t.Fatalf("phases of the summary: got %d, want %d", len(got.summary.Phases), len(want))
	}
	for i, phase := range got.summary.Phases {
		if phase != want[i] {
			t.Errorf("phase %d: got %+v, want %+v", i+1, phase, want[i])
		}
	}
	if total := got.summary.Finished.Sub(got.summary.Started); total != 99300*time.Millisecond {
		t.Errorf("total duration: got %s, want 1m39.3s", total)
	}
	for _, text := range []string{
		"deploy: succeeded\n",
		"  Duration:     1m39s\n",
		"Phases:\n  validate   done     0.2s\n  build      done     45.0s\n",
		"  rollout    done     44.0s\n",
		"  web-2   1      succeeded  20261229-101502-8b1f4e7a  20261228-170233-0d4e5f6c  37.0s\n",
	} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("summary: got no %q in\n%s", text, got.stdout)
		}
	}
	skipped := play(t, unchanged(), Settings{Progress: PlainLines}, wideTerminal)
	if !strings.Contains(skipped.stdout, "  build      skipped\n  check      skipped\n") {
		t.Errorf("summary: got no skipped phases without a duration in\n%s", skipped.stdout)
	}
}

// The summary has one line per stateful service that the command created
// or updated, with its server and its outcome, and each warning.
//
// Spec: CLI-020, REL-035
func TestSummary_StatefulServicesAndWarnings(t *testing.T) {
	got := play(t, withWarnings(), Settings{Progress: PlainLines}, wideTerminal)
	if len(got.summary.Stateful) != 1 || got.summary.Stateful[0] != (StatefulResult{Server: "web-1", Service: "db", Outcome: "created"}) {
		t.Errorf("stateful services of the summary: got %v, want db on web-1 as created", got.summary.Stateful)
	}
	if len(got.summary.Warnings) != 2 || got.summary.Warnings[0].Code != "image.uncovered_volume" || *got.summary.Warnings[1].Scope.Server != "web-2" {
		t.Errorf("warnings of the summary: got %v, want the two warnings with their scopes", got.summary.Warnings)
	}
	for _, text := range []string{
		"\nStateful services:\n  db on web-1: created\n",
		"\nWarning: the image of web declares the volume path /var/cache, which no volume covers (image.uncovered_volume)\n  Scope:     service web, phase preflight\n",
		"Warning: an image beyond the retention limit could not be removed: it is in use (retention.image_not_removed)\n  Scope:     server web-2, phase finalise\n",
		"  Outcome:      succeeded (exit class 0)\n",
	} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("summary: got no %q in\n%s", text, got.stdout)
		}
	}
}

// When an operation fails on more than one server, one error per server
// is reported, each with its own scope, on standard error and in the
// summary, and the summary lists every targeted server with its outcome.
//
// Spec: OPR-029, OPR-027, CLI-020
func TestSummary_FailuresOnSeveralServers(t *testing.T) {
	var stdout, stderr bytes.Buffer
	run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Level: Quiet, Progress: PlainLines}, Stdout: &stdout, Stderr: &stderr, Now: sampleStart})
	run.Emit(OperationStarted{Servers: sampleServers(), Services: []string{"web"}, Release: sampleRelease})
	for _, server := range []string{"web-1", "web-3"} {
		run.Emit(ServerStarted{Place: Place{Phase: PhaseRollout, Server: server}})
		run.Emit(Errored{Err: notReady(server)})
		run.Emit(ServerFinished{Place: Place{Phase: PhaseRollout, Server: server}, Outcome: ServerFailed, Release: sampleBefore, Before: sampleBefore})
	}
	run.Emit(ServerStarted{Place: Place{Phase: PhaseRollout, Server: "web-2"}})
	summary, err := run.Finish(Final{Class: exit.Failed, StateAfter: AfterUnchanged})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if len(summary.Errors) != 2 || summary.Errors[0].Scope.Server != "web-1" || summary.Errors[1].Scope.Server != "web-3" {
		t.Errorf("errors of the summary: got %v, want one for web-1 and one for web-3", summary.Errors)
	}
	for name, text := range map[string]string{"standard error": stderr.String(), "summary": stdout.String()} {
		for _, server := range []string{"web-1", "web-3"} {
			if !strings.Contains(text, "Scope:     server "+server+", service web, release "+sampleRelease) {
				t.Errorf("%s: got no error with the scope of %s in\n%s", name, server, text)
			}
		}
		if strings.Count(text, "Error: the new container of web did not become ready (rollout.not_ready)") != 2 {
			t.Errorf("%s: got another number of errors than 2 in\n%s", name, text)
		}
	}
	// A server whose work started and whose outcome was not reported has
	// no known outcome.
	if got := summary.Servers[1]; got.Name != "web-2" || got.Outcome != ServerUnknown {
		t.Errorf("server without a reported outcome: got %+v, want web-2 as unknown", got)
	}
	if !strings.Contains(stdout.String(), "  web-2   -      unknown  unknown                   unknown                   0.0s\n") {
		t.Errorf("summary: got no row for web-2 with the word unknown in\n%s", stdout.String())
	}
}

// A targeted server on which no work was reported has the outcome
// not_started, and a phase without a reported end has no known state.
//
// Spec: CLI-020, CLI-019
func TestSummary_WhatWasNotReported(t *testing.T) {
	clock := sampleStart()
	run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Level: Quiet}, Stderr: &bytes.Buffer{}, Now: func() time.Time { return clock }})
	run.Emit(OperationStarted{Servers: []string{"web-1"}})
	run.Emit(PhaseStarted{Phase: PhaseLock})
	clock = clock.Add(3 * time.Second)
	summary, err := run.Finish(Final{Class: exit.Interrupted})
	if err != nil {
		t.Fatalf("Finish: got error %v, want none", err)
	}
	if got := summary.Servers[0]; got.Outcome != ServerNotStarted || got.Release != "" {
		t.Errorf("server: got %+v, want the outcome not_started and no known release", got)
	}
	if got := summary.Phases[0]; got.State != StateNotKnown || got.Duration != 3*time.Second {
		t.Errorf("phase: got %+v, want no known state after 3s", got)
	}
	text := summary.Text(Normal, false)
	for _, want := range []string{"  lock       unknown  3.0s\n", "  web-1   -      not_started  unknown  unknown  0.0s\n", "deploy: interrupted by a signal\n", "  Duration:     3.0s\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary: got no %q in\n%s", want, text)
		}
	}
	if summary.Outcome != OutcomeInterrupted || summary.Mixed() {
		t.Errorf("summary: got the outcome %q and mixed %t, want interrupted and false", summary.Outcome, summary.Mixed())
	}
}

// Every outcome of a command is stated in words, and every outcome of a
// server is a word of the specification.
//
// Spec: CLI-020, CLI-022
func TestSummary_OutcomeWords(t *testing.T) {
	seen := map[string]Outcome{}
	for _, outcome := range Outcomes() {
		words := outcomeWords(outcome)
		if words == "" {
			t.Errorf("outcomeWords(%q): got no words, want some", outcome)
		}
		if other, twice := seen[words]; twice {
			t.Errorf("outcomeWords(%q): got %q, which also states %q, want words of its own", outcome, words, other)
		}
		seen[words] = outcome
		text := Summary{Command: "deploy", Outcome: outcome}.Text(Normal, true)
		if !strings.Contains(text, string(outcome)+sequenceReset) || !strings.Contains(text, "deploy: "+words+"\n") {
			t.Errorf("summary of the outcome %q: got %q, want the outcome as a word besides its colour", outcome, text)
		}
	}
	for _, after := range []StateAfter{AfterUnchanged, AfterChanged, AfterPartial, AfterUnknown} {
		text := Summary{Command: "deploy", StateAfter: after}.Text(Normal, false)
		if !strings.Contains(text, "  State after:  "+string(after)+": "+stateAfterWords(after)+"\n") {
			t.Errorf("summary of the state %q: got %q, want the state in words", after, text)
		}
	}
}

// Spec: CLI-030
func TestErrorText(t *testing.T) {
	e := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     "rollout.not_ready",
		Message:  "the new container of web did not become ready",
		Scope:    exit.Scope{Server: "web-1", Service: "web", Release: "20261229-101502-8b1f4e7a", Phase: "rollout"},
		Cause:    "the readiness check failed 6 times in 30s: GET /up returned 503",
		Observed: "the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving",
		Next:     []exit.Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}, {Action: "or return to the release before"}},
	}
	want := `Error: the new container of web did not become ready (rollout.not_ready)
  Scope:     server web-1, service web, release 20261229-101502-8b1f4e7a, phase rollout
  Cause:     the readiness check failed 6 times in 30s: GET /up returned 503
  Observed:  the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving
  Next:      fix the cause and deploy again
               starshift deploy
             or return to the release before
`
	if got := ErrorText(e, false); got != want {
		t.Errorf("ErrorText:\n got %s\nwant %s", got, want)
	}
	if got := ErrorText(e, true); got != sequenceRed+"Error"+sequenceReset+strings.TrimPrefix(want, "Error") {
		t.Errorf("ErrorText with colour: got %q, want only the word Error styled", got)
	}
	e.Scope = exit.Scope{}
	if got := ErrorText(e, false); strings.Contains(got, "Scope:") {
		t.Errorf("ErrorText without a scope: got %q, want no line for the scope", got)
	}
}
