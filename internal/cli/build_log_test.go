package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
)

// loggedEvent is an event of the operation log as a test reads it.
type loggedEvent struct {
	Type  string  `json:"type"`
	Level string  `json:"level"`
	Phase *string `json:"phase"`
	Step  *string `json:"step"`
	Data  struct {
		Line      *string  `json:"line"`
		Outcome   *string  `json:"outcome"`
		Kind      string   `json:"kind"`
		Arguments []string `json:"arguments"`
	} `json:"data"`
}

// readLog returns the events of an operation log file.
func readLog(t *testing.T, path string) []loggedEvent {
	t.Helper()
	content, err := os.ReadFile(path) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("read the operation log: got error %v, want the file", err)
	}
	var events []loggedEvent
	for line := range strings.Lines(string(content)) {
		var event loggedEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode an event of the operation log: got error %v, want a JSON object in %q", err, line)
		}
		events = append(events, event)
	}
	return events
}

// stepOf returns the events of a step of the operation log, each as its
// type followed by its line or its outcome.
func stepOf(events []loggedEvent, step output.Step) []string {
	var found []string
	for _, event := range events {
		if event.Step == nil || *event.Step != string(step) {
			continue
		}
		entry := event.Type
		switch {
		case event.Data.Line != nil:
			entry += " " + *event.Data.Line
		case event.Data.Outcome != nil:
			entry += " " + *event.Data.Outcome
		}
		found = append(found, entry)
	}
	return found
}

// commandsOf returns the commands that the operation log records as
// started, each as its words joined with spaces.
func commandsOf(events []loggedEvent) []string {
	var found []string
	for _, event := range events {
		if event.Type == "debug" && event.Data.Kind == "command" {
			found = append(found, strings.Join(event.Data.Arguments, " "))
		}
	}
	return found
}

// knownForms returns forms of a value that the filter of SCT-028
// recognises: the value, its base64 encodings in both alphabets with and
// without padding, and its percent-encoded form.
func knownForms(value string) []string {
	raw := []byte(value)
	return []string{
		value,
		base64.StdEncoding.EncodeToString(raw),
		base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw),
		base64.RawURLEncoding.EncodeToString(raw),
		url.QueryEscape(value),
	}
}

// heldForms returns the forms of the value that the text holds.
func heldForms(text, value string) []string {
	var held []string
	for _, form := range knownForms(value) {
		if strings.Contains(text, form) {
			held = append(held, form)
		}
	}
	return held
}

// The output of a build reaches the operation log at every verbosity as
// the lines of the step build_image, in their order, after the filter of
// the known secret values: also the last line without a line break, and
// also the output of a build that fails. Standard error shows the lines
// at the normal level and not with --quiet (case CLI-035-1). The
// commands of the docker program and of git that the build needs are
// recorded as well.
//
// Spec: CLI-021, CLI-025, CLI-035, SCT-028
func TestBuild_OutputInTheLog(t *testing.T) {
	const value = "token-value-5e6f7a8b"
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	printed := "#1 [internal] load build definition from Dockerfile\n" +
		"#5 0.1 " + value + "\n" +
		"#5 0.2 the token is " + encoded + "\r\n" +
		"#6 DONE 0.3s"
	tests := []struct {
		name    string
		quiet   bool
		failure error
		outcome string
	}{
		{name: "normal", outcome: "done"},
		{name: "quiet", quiet: true, outcome: "done"},
		{name: "build_that_fails", quiet: true, failure: errors.New("exit status 1"), outcome: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := secretSite(t, "[token]", `finally: [{run: "true"}]`)
			s.env["SHOP_TOKEN"] = value
			logFile := filepath.Join(t.TempDir(), "build.jsonl")
			args := []string{"build", "--log-file", logFile}
			if tt.quiet {
				args = append(args, "--quiet")
			}
			in := invocation{args: args}
			in.build = func(_ context.Context, request buildRequest) (string, error) {
				// The output arrives in parts that divide the value.
				for _, part := range []string{printed[:20], printed[20:31], printed[31:]} {
					if _, err := request.Output.Write([]byte(part)); err != nil {
						return "", err
					}
				}
				return builtImage, tt.failure
			}
			got := s.run(in)
			wantClass := exit.Success
			if tt.failure != nil {
				wantClass = exit.Failed
			}
			if got.class != wantClass {
				t.Fatalf("build: got the class %d and the code %q, want %d\n%s", got.class, codeOf(got.err), wantClass, got.stderr)
			}
			events := readLog(t, logFile)
			want := []string{
				"step.started",
				"step.output #1 [internal] load build definition from Dockerfile",
				"step.output #5 0.1 [redacted]",
				"step.output #5 0.2 the token is [redacted]",
				"step.output #6 DONE 0.3s",
				"step.finished " + tt.outcome,
			}
			if steps := stepOf(events, output.StepBuildImage); !slices.Equal(steps, want) {
				t.Errorf("events of the step build_image:\n got %q\nwant %q", steps, want)
			}
			content, err := os.ReadFile(logFile) //nolint:gosec // A file of the test.
			if err != nil {
				t.Fatalf("read the operation log: got error %v, want the file", err)
			}
			if held := heldForms(string(content), value); len(held) > 0 {
				t.Errorf("operation log: got the forms %q of the secret value, want none", held)
			}
			if held := heldForms(got.stderr+got.stdout, value); len(held) > 0 {
				t.Errorf("output: got the forms %q of the secret value, want none", held)
			}
			if shown := strings.Contains(got.stderr, "#6 DONE 0.3s"); shown == tt.quiet {
				t.Errorf("standard error: got the output of the build shown %t, want %t\n%s", shown, !tt.quiet, got.stderr)
			}
			commands := commandsOf(events)
			if !slices.Contains(commands, "docker "+infoKey()) || !slices.ContainsFunc(commands, func(command string) bool {
				return strings.HasPrefix(command, "git -C ") && strings.HasSuffix(command, " rev-parse --is-inside-work-tree --show-toplevel")
			}) {
				t.Errorf("commands in the operation log: got %q, want the query of the docker program and the lookup of the work tree by git", commands)
			}
		})
	}
}

// The commands of the docker program are recorded with their end, and a
// known form of a secret value in an argument or in the outcome is
// replaced (SCT-028). The arguments of the program hold no secret value;
// the filter stands behind that rule.
//
// Spec: CLI-025, CLI-035, SCT-028
func TestCommandLog_Filtered(t *testing.T) {
	const value = "label-value-3c4d5e6f"
	known := &secret.Set{}
	known.Add("token", secret.New([]byte(value)))
	var log bytes.Buffer
	run := output.NewRun(output.RunSetup{
		Header:   output.Header{ToolVersion: "1.4.0", Command: commandBuild, Operation: "20270102-101500-8b1f4e7a"},
		Settings: output.Settings{Level: output.Quiet, Progress: output.PlainLines},
		Stderr:   &bytes.Buffer{},
		Logs:     []output.LogSink{{Name: "log", Writer: &log}},
		Now:      time.Now,
	})
	recorder := commandLog{events: run, known: known}
	command := []string{"docker", "buildx", "build", "--label", "note=" + value, "--", "/context"}
	recorder.Started(command)
	recorder.Ended(command, "exit status 1: \"ERROR: "+base64.StdEncoding.EncodeToString([]byte(value))+"\"", 2*time.Second)
	if held := heldForms(log.String(), value); len(held) > 0 {
		t.Errorf("operation log: got the forms %q of the secret value, want none\n%s", held, log.String())
	}
	if !strings.Contains(log.String(), `"note=[redacted]"`) || !strings.Contains(log.String(), `ERROR: [redacted]`) {
		t.Errorf("operation log: got\n%s\nwant the start and the end of the command with the value replaced", log.String())
	}
	if !strings.Contains(log.String(), `"kind":"command.ended"`) {
		t.Errorf("operation log: got\n%s\nwant the end of the command", log.String())
	}
}
