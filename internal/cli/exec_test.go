package cli

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// The usage errors of exec end the command with exit class 2 before a
// server is contacted: no service, no command, a service that is not
// defined, with the list of the services, a service on several servers
// without a selection of one, with their list, and an option that exec
// does not have.
//
// Cases TSK-021-4, TSK-021-5 and TSK-022-1.
//
// Spec: TSK-021, TSK-022, TSK-024, CLI-001
func TestExec_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names []string
	}{
		{"no_argument", []string{"exec"}, exit.UsageMissingArgument, []string{"the name of a service"}},
		{"no_command", []string{"exec", "db"}, exit.UsageMissingArgument, []string{"db", "--"}},
		{"argument_before_the_end_of_the_options", []string{"exec", "db", "psql"}, exit.UsageUnexpectedArgument, []string{"psql"}},
		{"service_that_is_not_defined", []string{"exec", "wbe", "--", "true"}, exit.UsageUnknownTarget, []string{"wbe", "web", "db"}},
		{"several_servers", []string{"exec", "web", "--", "hostname"}, exit.UsageServerRequired, []string{"web1, web2", "starshift exec web --servers web1"}},
		{"several_servers_selected", []string{"exec", "web", "--servers", "web1,web2", "--", "hostname"}, exit.UsageServerRequired, []string{"web1, web2"}},
		{"server_without_the_service", []string{"exec", "web", "--servers", "db1", "--", "hostname"}, exit.UsageEmptySelection, []string{"web1, web2"}},
		{"option_release", []string{"exec", "db", "--release", "R6", "--", "true"}, exit.UsageUnknownOption, []string{"--release"}},
		{"option_privileged", []string{"exec", "db", "--privileged", "--", "true"}, exit.UsageUnknownOption, []string{"--privileged"}},
		{"empty_user", []string{"exec", "db", "--user", "", "--", "true"}, exit.UsageInvalidValue, []string{"--user"}},
		{"relative_directory", []string{"exec", "db", "--workdir", "srv", "--", "true"}, exit.UsageInvalidValue, []string{"--workdir", "srv"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": runConfiguration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.code) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and %q, want 2 and the code %s", got.class, codeOf(got.err), got.stderr, tt.code)
			}
			for _, want := range tt.names {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in %q", want, got.stderr)
				}
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// What the command line asks of exec and this version does not hold yet
// is refused before a server is contacted, and the error names every such
// option.
//
// Spec: TSK-021
func TestExec_NotBuilt(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": runConfiguration}, nil)
	for _, options := range [][]string{{"-it"}, {"--tty"}, {"--raw"}, {"--env", "DEBUG=1"}, {"--env-from-secret", "TOKEN=token"}} {
		t.Run(strings.Join(options, "_"), func(t *testing.T) {
			got := s.run(invocation{args: append(append([]string{"exec", "db"}, options...), "--", "true")})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.ExecNotBuilt) || got.stdout != "" || !strings.Contains(got.stderr, "no server was contacted") {
				t.Errorf("got the class %d, the code %q and %q, want 4, %s and a statement that no server was contacted", got.class, codeOf(got.err), got.stderr, exit.ExecNotBuilt)
			}
		})
	}
	if contacted := s.contacted(); len(contacted) != 0 {
		t.Errorf("servers that were contacted: got %v, want none", contacted)
	}
}

// The help of exec states the limits of a command in a running container.
//
// Spec: TSK-024, CLI-002
func TestExec_Help(t *testing.T) {
	got := run(t, nil, "exec", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	text := strings.Join(strings.Fields(got.stdout), " ")
	for _, want := range []string{
		"It ends when the container stops or is replaced by a deployment",
		"not part of the log of the container",
		"is not part of the release, and counts against the resource limits",
		"is lost when the container is replaced",
		"cannot stop the command",
		"is drift, which is reported and not corrected",
		"It takes no lock",
		"Each reaches the container as one argument, and no shell interprets them",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}

// The command ends with the exit status of the command in the container,
// which is no error of starshift, and otherwise with the error that
// carries the exit class.
//
// Cases TSK-021-6 and TSK-023-3.
//
// Spec: TSK-021, TSK-023, CLI-023, CLI-028, CLI-030
func TestExec_End(t *testing.T) {
	status := func(n int) *int { return &n }
	unknown := &exit.StructuredError{Class: exit.Partial, Code: exit.ExecOutcomeUnknown, Message: "the outcome is not known", Cause: "the connection was lost", Observed: "the command may run", Next: []exit.Action{{Action: "look"}}}
	cut := &exit.StructuredError{Class: exit.Failed, Code: exit.ExecInputIncomplete, Message: "a part of the input", Cause: "the read failed", Observed: "the command ended", Next: []exit.Action{{Action: "correct the input"}}}
	validators := schemaValidators(t)
	ended := func(n int) operations.ExecResult {
		return operations.ExecResult{Service: "web", Server: "web1", Container: "c", Class: exit.Class(n), Outcome: output.OutcomeExited, Run: deploy.ExecRun{Outcome: audit.Exited, ExitStatus: status(n)}}
	}
	tests := []struct {
		name   string
		result operations.ExecResult
		class  exit.Class
		status bool
		code   exit.Code
		line   string
	}{
		{name: "status_0", result: ended(0), line: "exec in web on web1: exited with status 0"},
		{name: "status_4_which_equals_an_exit_class", result: ended(4), class: 4, status: true, line: "exec in web on web1: exited with status 4"},
		{
			name: "outcome_that_is_not_known",
			result: operations.ExecResult{
				Service: "web", Server: "web1", Container: "c", Class: exit.Partial, Outcome: output.OutcomeUnknown,
				Run: deploy.ExecRun{Outcome: audit.Unknown}, Errors: []*exit.StructuredError{unknown},
			},
			class: exit.Partial, code: exit.ExecOutcomeUnknown, line: "exec in web on web1: outcome unknown",
		},
		{
			name: "status_0_after_a_part_of_the_input",
			result: operations.ExecResult{
				Service: "web", Server: "web1", Container: "c", Class: exit.Failed, Outcome: output.OutcomeFailed,
				Run: deploy.ExecRun{Outcome: audit.Exited, ExitStatus: status(0)}, Errors: []*exit.StructuredError{cut},
			},
			class: exit.Failed, code: exit.ExecInputIncomplete, line: "exec in web on web1: exited with status 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			done := (&app{}).executed(tt.result)
			if got := exit.ClassOf(done.err); got != tt.class || done.final.Class != tt.class || done.final.Outcome != tt.result.Outcome {
				t.Errorf("end: got the exit status %d and the final values %+v, want %d and %s", got, done.final, tt.class, tt.result.Outcome)
			}
			var asStatus *exit.StatusError
			if errors.As(done.err, &asStatus) != tt.status {
				t.Errorf("error: got %v, want the exit status of the command: %t", done.err, tt.status)
			}
			if tt.code != "" && codeOf(done.err) != string(tt.code) {
				t.Errorf("error: got the code %q, want %s", codeOf(done.err), tt.code)
			}
			if len(done.notices) != 1 || done.notices[0] != tt.line {
				t.Errorf("final line: got %q, want %q", done.notices, tt.line)
			}
			// The document follows the schema file, and holds an error
			// exactly where the exit status is not that of the command.
			now := func() time.Time { return time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC) }
			presented := output.NewRun(output.RunSetup{Header: output.Header{Command: commandExec}, Stdout: io.Discard, Stderr: io.Discard, Now: now})
			for _, reported := range tt.result.Errors {
				presented.Emit(output.Errored{Err: reported})
			}
			summary, err := presented.Finish(done.final)
			if err != nil {
				t.Fatalf("Finish: got %v, want no error", err)
			}
			var written strings.Builder
			if err := output.WriteDocument(&written, done.document(summary)); err != nil {
				t.Fatalf("WriteDocument: got %v, want no error", err)
			}
			checkDocument(t, validators, result{stdout: written.String(), class: tt.class})
		})
	}
}

// The standard input reaches the command byte for byte until its end, and
// a read that waits for a person ends when the input is closed.
//
// Spec: TSK-023
func TestOpenInput(t *testing.T) {
	content := strings.Repeat("a line of the input\n", 5000)
	got, err := io.ReadAll((&app{inv: Invocation{Stdin: strings.NewReader(content)}}).input())
	if err != nil || string(got) != content {
		t.Errorf("input: got %d bytes and %v, want the %d bytes of the stream", len(got), err, len(content))
	}
	if got, err := io.ReadAll((&app{}).input()); err != nil || len(got) != 0 {
		t.Errorf("input without a stream: got %q and %v, want its end", got, err)
	}
	waiting, held := io.Pipe()
	defer func() { _ = held.Close() }()
	input := (&app{inv: Invocation{Stdin: waiting}}).input()
	ended := make(chan error, 1)
	go func() {
		_, err := input.Read(make([]byte, 1))
		ended <- err
	}()
	if err := input.Close(); err != nil {
		t.Fatalf("Close: got %v, want no error", err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, io.EOF) {
			t.Errorf("read that waited: got %v, want the end of the input", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("read that waited: got no end after the input was closed, want one")
	}
}
