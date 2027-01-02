package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

// fullDisk is a standard output on a full disk: it takes the given number
// of bytes and no more.
type fullDisk struct {
	bytes.Buffer
	room int
}

func (w *fullDisk) Write(p []byte) (int, error) {
	taken := min(w.room-w.Len(), len(p))
	w.Buffer.Write(p[:taken])
	if taken < len(p) {
		return taken, &os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.ENOSPC}
	}
	return taken, nil
}

// A command that changes servers and whose change is complete on every
// targeted server ends with the exit class 6 when its result cannot be
// written to standard output, also when nothing needed to change. A plan
// and a build, which change no server, end with 1, and a command that had
// failed keeps its class. The error is written to standard error, states
// what was done, and is in the operation log, whose last event holds the
// exit class of the process.
//
// Cases CLI-028-7 to CLI-028-12.
//
// Spec: CLI-028, CLI-029, CLI-025, CLI-030
func TestOperate_ResultThatCannotBeWritten(t *testing.T) {
	const release = "20261229-143015-3f9a1c2b"
	servers := func(outcomes ...output.ServerOutcome) []operations.Server {
		var all []operations.Server
		for i, outcome := range outcomes {
			all = append(all, operations.Server{Name: "web" + string(rune('1'+i)), Outcome: outcome})
		}
		return all
	}
	result := func(class exit.Class, outcomes ...output.ServerOutcome) operations.Result {
		r := operations.Result{Operation: "0123456789abcdef", Class: class, Outcome: output.OutcomeOf(class), StateAfter: output.AfterUnchanged, Servers: servers(outcomes...)}
		if class != exit.Success {
			r.Errors = []*exit.StructuredError{{Class: class, Code: exit.ServerLost, Message: "the server was lost"}}
		}
		return r
	}
	deployed := func(class exit.Class, outcomes ...output.ServerOutcome) operations.Result {
		r := result(class, outcomes...)
		r.Release = release
		return r
	}
	reference := "registry.example.com/shop@sha256:" + strings.Repeat("ab", 32)
	tests := []struct {
		name     string
		command  string
		finished func(a *app) finished
		class    exit.Class
		code     exit.Code
		observed string
		// ran states that the command runs a command of the user.
		ran bool
	}{
		{
			"deploy", "deploy", func(a *app) finished {
				return a.operated(&session{}, deployed(exit.Success, output.ServerSucceeded, output.ServerUnchanged))
			},
			exit.LiveWithFailures, exit.OutputNotWritten, "the release " + release + " is live on every targeted server (web1, web2);", false,
		},
		{
			"deploy_with_nothing_to_change", "deploy", func(a *app) finished { return a.operated(&session{}, deployed(exit.Success, output.ServerUnchanged)) },
			exit.LiveWithFailures, exit.OutputNotWritten, "is live on every targeted server (web1), and nothing needed to change", false,
		},
		{
			"deploy_that_ended_in_part", "deploy", func(a *app) finished {
				return a.operated(&session{}, deployed(exit.Partial, output.ServerSucceeded, output.ServerUnknown))
			},
			exit.Partial, exit.ServerLost, "exit class 5 before, which stays; outcomes of the servers: web1 succeeded, web2 unknown", false,
		},
		{
			"remove", "remove", func(a *app) finished {
				return a.removed(&session{}, operations.RemoveResult{Result: result(exit.Success, output.ServerSucceeded)})
			},
			exit.LiveWithFailures, exit.OutputNotWritten, "the removal is complete on every targeted server (web1)", false,
		},
		{
			"remove_dry_run", "remove", func(a *app) finished {
				return a.removed(&session{}, operations.RemoveResult{Result: result(exit.Success, output.ServerUnchanged), DryRun: true})
			},
			exit.Failed, exit.OutputNotWritten, "only computed what it would do: no server was changed", false,
		},
		{
			"service_stop", "service stop", func(a *app) finished {
				return a.served(&session{}, "the service is stopped", operations.ServiceResult{Result: result(exit.Success, output.ServerSucceeded)})
			},
			exit.LiveWithFailures, exit.OutputNotWritten, "the service is stopped on every targeted server (web1)", false,
		},
		{
			"prune", "prune", func(a *app) finished {
				return a.pruned(&session{}, operations.PruneResult{Result: result(exit.Success, output.ServerSucceeded)})
			},
			exit.LiveWithFailures, exit.OutputNotWritten, "the clean-up is complete on every targeted server (web1)", false,
		},
		{
			"recover", "recover", func(a *app) finished {
				return a.recovered(operations.RecoverResult{Result: result(exit.Success, output.ServerSucceeded)})
			},
			exit.LiveWithFailures, exit.OutputNotWritten, "the outcome of every hook entry is recorded on every targeted server (web1)", false,
		},
		{
			"build", "build", func(*app) finished {
				return finished{
					final:    output.Final{},
					document: func(s output.Summary) any { return operations.NewDocument("1.4.2", s, operations.Result{}) },
					standing: builtStanding("0123456789abcdef", []operations.ImageEntry{{Published: true, Reference: &reference}}),
				}
			},
			exit.Failed, exit.OutputNotWritten, "no server was changed; the image was published as " + reference, false,
		},
		{
			"exec", "exec", func(a *app) finished { return a.executed(operations.ExecResult{Outcome: output.OutcomeExited}) },
			exit.Failed, exit.OutputNotWritten, "the command itself completed and exited with status 0", true,
		},
		// The status of the command is no error and has no code of its own.
		{
			"exec_and_another_status", "exec", func(a *app) finished {
				return a.executed(operations.ExecResult{Outcome: output.OutcomeExited, Class: 7})
			},
			7, exit.InternalUnexpected, "the command itself completed and exited with status 7", true,
		},
	}
	for _, test := range tests {
		for _, form := range []string{outputText, outputJSON} {
			if form == outputText && test.ran {
				// Standard output holds no result then.
				continue
			}
			t.Run(test.name+"_"+form, func(t *testing.T) {
				state := t.TempDir()
				stdout, stderr := &fullDisk{room: 20}, &bytes.Buffer{}
				a := &app{form: form, inv: Invocation{
					Stdout: stdout, Stderr: stderr, Now: time.Now, Build: version.Build{Version: "1.4.2"},
					Getenv: func(name string) string { return map[string]string{"HOME": state, "XDG_STATE_HOME": state}[name] },
				}}
				a.guard()
				r := &remote{config: &config.Config{Project: "shop"}, environment: "default"}
				done := test.finished(a)
				presentation, closeLogs, err := a.presentRun(r, test.command, "0123456789abcdef", done.text == nil)
				if err != nil {
					t.Fatalf("presentRun: got error %v, want none", err)
				}
				ended := a.finish(presentation, closeLogs, done)
				var reported *reportedError
				var status *exit.StatusError
				switch {
				case errors.As(ended, &reported):
					ended = reported.carried()
				case !errors.As(ended, &status):
					t.Fatalf("end of the command: got %v, want an error that the command reported, or the status of its command", ended)
				}
				ended = a.written(ended)
				if class, code := exit.ClassOf(ended), codeOf(ended); class != test.class || code != string(test.code) {
					t.Errorf("end of the command: got the exit class %d and the code %q, want %d and %q", class, code, test.class, test.code)
				}
				if stdout.Len() != 20 {
					t.Errorf("standard output: got %q, want the 20 bytes that it has room for", stdout.String())
				}
				if strings.Count(stderr.String(), "("+string(exit.OutputNotWritten)+")") != 1 || !strings.Contains(stderr.String(), test.observed) || !strings.Contains(stderr.String(), "no space left on device") {
					t.Errorf("standard error: got %q, want the error once, with its cause and %q", stderr.String(), test.observed)
				}
				logs, err := filepath.Glob(filepath.Join(state, "starshift", "logs", "*.jsonl"))
				if err != nil || len(logs) != 1 {
					t.Fatalf("local log files: got %q and error %v, want one", logs, err)
				}
				content, err := os.ReadFile(logs[0])
				if err != nil {
					t.Fatalf("read the local log file: got error %v, want none", err)
				}
				lines := strings.Split(strings.TrimSpace(string(content)), "\n")
				var last struct {
					Type string `json:"type"`
					Data struct {
						Class exit.Class `json:"exit_class"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last.Type != "operation.finished" || last.Data.Class != test.class {
					t.Errorf("last event of the log: got %+v and error %v, want operation.finished with the exit class %d", last, err, test.class)
				}
				if !strings.Contains(string(content), string(exit.OutputNotWritten)) {
					t.Errorf("operation log: got no event with the error, want one")
				}
			})
		}
	}
}

// A command that only reads ends with the exit class 1 when its result
// cannot be written, in both forms, and says that it changed nothing. One
// that had failed keeps its exit class and reports both errors.
//
// Spec: CLI-028, CLI-030
func TestReadingCommand_ResultThatCannotBeWritten(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": validConfiguration})
	tests := []struct {
		name  string
		args  []string
		class exit.Class
		code  exit.Code
	}{
		{"config_validate", []string{"config", "validate"}, exit.Failed, exit.OutputNotWritten},
		{"config_show", []string{"config", "show"}, exit.Failed, exit.OutputNotWritten},
		{"error_document", []string{"config", "validate", "--config", "absent.yaml"}, exit.InvalidConfiguration, exit.ConfigNotFound},
	}
	for _, test := range tests {
		for _, form := range []string{outputText, outputJSON} {
			if form == outputText && test.class != exit.Failed {
				// With text output an error writes nothing to standard output.
				continue
			}
			t.Run(test.name+"_"+form, func(t *testing.T) {
				got := runTo(t, nil, &fullDisk{}, append(test.args, "--output", form)...)
				if got.class != test.class || codeOf(got.err) != string(test.code) {
					t.Errorf("end of the command: got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), test.class, test.code)
				}
				if strings.Count(got.stderr, "("+string(exit.OutputNotWritten)+")") != 1 || !strings.Contains(got.stderr, "it changed nothing on a server or on this machine") {
					t.Errorf("standard error: got %q, want the error of the result once, saying that nothing was changed", got.stderr)
				}
			})
		}
	}
}

// server trust changes the project file and no server: where its result
// cannot be written, it ends with the exit class 1 and says which host
// keys it recorded.
//
// Spec: CLI-028, CLI-030
func TestServerTrust_ResultThatCannotBeWritten(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, map[string]standInHost{addressWeb1: {Keys: offered(hostKey(t, 1))}})
	got := s.runTo(invocation{args: []string{"server", "trust", "--accept-new", "--servers", "web1"}, env: isolated()}, &fullDisk{})
	content, _ := s.projectFile()
	if content == "" {
		t.Fatalf("project file: got none, want recorded host keys\nstandard error: %s", got.stderr)
	}
	if got.class != exit.Failed || codeOf(got.err) != string(exit.OutputNotWritten) || !strings.Contains(got.stderr, "were recorded in the project file") {
		t.Errorf("end of the command: got the exit class %d, the code %q and %q, want 1, %s and the recorded host keys named", got.class, codeOf(got.err), got.stderr, exit.OutputNotWritten)
	}
}

// server setup states what it has done: with --apply its change is
// complete on every server when it had succeeded, and without --apply it
// only reads.
//
// Spec: CLI-028, HST-048
func TestServerSetup_Standing(t *testing.T) {
	setup := &setupRun{options: setupOptions{apply: true}}
	if got := setup.standing(exit.Success); !got.complete {
		t.Errorf("complete setup: got %+v, want it complete", got)
	}
	if got := setup.standing(exit.ProblemsFound); got.complete || !strings.Contains(got.observed, "exit class 7") {
		t.Errorf("setup with a blocking finding: got %+v, want it not complete with its exit class", got)
	}
	setup.options.apply = false
	if got := setup.standing(exit.Success); got.complete || got.observed != "" {
		t.Errorf("setup without --apply: got %+v, want that of a command that only reads", got)
	}
}

// A setup that is complete on every server and whose end entry could not
// be appended to the audit log of one ends with the exit class 6. After a
// setup that failed on a server the same is a warning.
//
// Spec: STA-025, CLI-029, HST-048
func TestServerSetup_EndEntryNotAppended(t *testing.T) {
	for _, failed := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		a := &app{form: outputText, inv: Invocation{Stdout: &stdout, Stderr: &stderr, Now: time.Now}}
		a.messages = output.NewMessages(&stderr, output.Settings{})
		server := func(name string) *setupServer {
			return &setupServer{examination: &examination{contact: &contact{server: inventory.Server{Name: name, Host: "192.0.2.11"}}, done: true}}
		}
		first, second := server("web1"), server("web2")
		first.endMissing = errors.New("no space left on device")
		if failed {
			second.failure = &exit.StructuredError{Class: exit.Failed, Code: exit.SetupStepFailed, Message: "a step failed"}
		}
		s := &setupRun{a: a, r: &remote{}, options: setupOptions{apply: true}, servers: []*setupServer{first, second}, operation: "0123456789abcdef"}
		err := s.end(t.Context())
		want, code := exit.LiveWithFailures, exit.AuditEndFailed
		if failed {
			want, code = exit.Failed, exit.SetupStepFailed
		}
		if exit.ClassOf(err) != want || codeOf(err) != string(code) {
			t.Errorf("end of the setup, failed on web2: %t: got the exit class %d and the code %q, want %d and %q", failed, exit.ClassOf(err), codeOf(err), want, code)
		}
		if !strings.Contains(stderr.String(), "the end of the setup could not be entered in the audit log of the server web1") {
			t.Errorf("standard error: got %q, want the missing end entry", stderr.String())
		}
	}
}
