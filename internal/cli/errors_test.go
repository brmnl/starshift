package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// failure is one invocation that ends with an error.
type failure struct {
	name string
	args []string
	env  map[string]string
	// files holds the files of the directory in which the invocation
	// runs. It is nil for an invocation that reads no file and runs in
	// the directory of the test.
	files map[string]string
	// diagnostics states that the diagnostics of the configuration stand
	// before the error on standard error.
	diagnostics bool
	// ownDocument states that the command writes its own document for
	// the failure, and not one of the kind error.
	ownDocument bool
	// stdoutFailsOnce makes the first write to standard output fail.
	stdoutFailsOnce bool
	// jsonByOption selects the JSON form with --output json. The default
	// is the variable STARSHIFT_OUTPUT, which leaves the command line as
	// it is.
	jsonByOption bool
	wantCode     exit.Code
}

// failures returns invocations that reach every place at which the program
// creates an error.
func failures() []failure {
	return []failure{
		{name: "no_command", args: nil, wantCode: "usage.unknown_command"},
		{name: "unknown_command", args: []string{"plan"}, wantCode: "usage.unknown_command"},
		{name: "unknown_command_with_a_close_name", args: []string{"versoin"}, wantCode: "usage.unknown_command"},
		{name: "unknown_option", args: []string{"version", "--all"}, wantCode: "usage.unknown_option"},
		{name: "unknown_option_with_a_close_name", args: []string{"version", "--shrot"}, wantCode: "usage.unknown_option"},
		{name: "unknown_short_form", args: []string{"version", "-x"}, wantCode: "usage.unknown_option"},
		{name: "option_of_a_command_before_the_command", args: []string{"--short", "version"}, wantCode: "usage.unknown_option"},
		{name: "missing_value", args: []string{"version", "--output"}, wantCode: "usage.invalid_value"},
		{name: "invalid_value", args: []string{"version", "--output", "xml"}, wantCode: "usage.invalid_value"},
		{name: "value_for_a_switch", args: []string{"version", "--short=1"}, wantCode: "usage.invalid_value"},
		{name: "argument_that_the_command_does_not_take", args: []string{"version", "extra"}, wantCode: "usage.invalid_value"},
		{name: "different_values", args: []string{"version", "--output", "text", "--output", "json"}, wantCode: "usage.conflicting_options"},
		{name: "quiet_with_verbose", args: []string{"version", "--quiet", "--verbose"}, wantCode: "usage.conflicting_options"},
		{name: "short_with_json", args: []string{"version", "--short", "--output", "json"}, wantCode: "usage.conflicting_options"},
		{name: "option_that_does_not_apply", args: []string{"version", "--servers", "web-1"}, wantCode: "usage.option_not_applicable"},
		{name: "invalid_environment_variable", args: []string{"version"}, env: map[string]string{"STARSHIFT_OUTPUT": "xml"}, jsonByOption: true, wantCode: "usage.invalid_environment_variable"},
		{name: "invalid_environment_variable_of_a_setting_that_the_command_does_not_use", args: []string{"version"}, env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, wantCode: "usage.invalid_environment_variable"},
		{name: "result_that_cannot_be_written", args: []string{"version"}, stdoutFailsOnce: true, wantCode: "internal.unexpected"},
		{name: "no_subcommand", args: []string{"config"}, wantCode: "usage.unknown_command"},
		{name: "unknown_subcommand", args: []string{"config", "render"}, wantCode: "usage.unknown_command"},
		{name: "unknown_subcommand_with_a_close_name", args: []string{"config", "vlidate"}, wantCode: "usage.unknown_command"},
		{name: "unknown_option_of_a_subcommand", args: []string{"config", "validate", "--strikt"}, wantCode: "usage.unknown_option"},
		{name: "option_of_a_subcommand_before_it", args: []string{"config", "--strict", "validate"}, wantCode: "usage.unknown_option"},
		{name: "argument_that_a_subcommand_does_not_take", args: []string{"config", "validate", "starshift.yaml"}, wantCode: "usage.invalid_value"},
		{name: "option_that_does_not_apply_to_a_subcommand", args: []string{"config", "validate", "--servers", "web-1"}, wantCode: "usage.option_not_applicable"},
		{name: "no_configuration_file", args: []string{"config", "validate"}, files: map[string]string{}, wantCode: "config.invalid"},
		{
			name: "ambiguous_configuration_file", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": validConfiguration, "starshift.yml": validConfiguration}, wantCode: "config.invalid",
		},
		{
			name: "configuration_file_that_does_not_exist", args: []string{"config", "validate", "--config", "missing.yaml"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.invalid",
		},
		{
			name: "configuration_file_named_by_the_variable_that_does_not_exist", args: []string{"config", "validate"}, env: map[string]string{"STARSHIFT_CONFIG": "missing.yaml"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.invalid",
		},
		{
			name: "empty_path_of_the_configuration_file", args: []string{"config", "validate", "--config="},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.invalid",
		},
		{
			name: "template_file", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml.tmpl": validConfiguration}, wantCode: "config.invalid",
		},
		{
			name: "configuration_that_is_not_valid", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": brokenConfiguration}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "configuration_with_a_variable_that_is_not_set", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "configuration_with_a_warning_and_strict", args: []string{"config", "validate", "--strict", "--allow-unset"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "format_version_that_is_not_supported", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"}, diagnostics: true, ownDocument: true, wantCode: "config.unsupported_version",
		},
		{
			name: "environment_that_is_not_declared", args: []string{"config", "validate", "--environment", "qa"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "usage.unknown_environment",
		},
		{name: "more_arguments_than_a_subcommand_takes", args: []string{"config", "show", "servers", "services"}, wantCode: "usage.invalid_value"},
		{name: "no_configuration_file_to_show", args: []string{"config", "show"}, files: map[string]string{}, wantCode: "config.invalid"},
		{
			name: "configuration_to_show_that_is_not_valid", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": brokenConfiguration}, diagnostics: true, wantCode: "config.invalid",
		},
		{
			name: "environment_to_show_with_a_variable_that_is_not_set", args: []string{"config", "show", "--environment", "production"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, wantCode: "config.invalid",
		},
		{
			name: "format_version_to_show_that_is_not_supported", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"}, diagnostics: true, wantCode: "config.unsupported_version",
		},
		{
			name: "no_environment_selected", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": productionVariable}, wantCode: "usage.environment_required",
		},
		{
			name: "environment_to_show_that_is_not_declared", args: []string{"config", "show", "--environment", "qa"},
			files: map[string]string{"starshift.yaml": productionVariable}, wantCode: "usage.unknown_environment",
		},
		{
			name: "key_path_that_does_not_exist", args: []string{"config", "show", "services.wbe"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "usage.invalid_value",
		},
	}
}

// enter makes the directory with the files of the invocation the current
// working directory of the test. The runs of one invocation share the
// directory, so that they name the same paths.
func (f failure) enter(t *testing.T) {
	t.Helper()
	if f.files != nil {
		enter(t, f.files)
	}
}

// diagnosticLines matches the lines that stand before an error of the
// configuration on standard error: one for each diagnostic, and the
// summary line.
func diagnosticLines() *regexp.Regexp {
	return regexp.MustCompile(`^(?:[^\n:]+(?::[0-9]+){0,2}: (?:error|warning): [^\n]+\n)+[0-9]+ errors?, [0-9]+ warnings?\n$`)
}

// run runs the invocation, with text output or with JSON output.
func (f failure) run(t *testing.T, asJSON bool) result {
	t.Helper()
	env := maps.Clone(f.env)
	args := f.args
	switch {
	case asJSON && f.jsonByOption:
		args = slices.Concat([]string{"--output", "json"}, args)
	case asJSON:
		if env == nil {
			env = map[string]string{}
		}
		env["STARSHIFT_OUTPUT"] = "json"
	}
	var stdout standardOutput = &bytes.Buffer{}
	if f.stdoutFailsOnce {
		stdout = &failsOnce{}
	}
	return runTo(t, env, stdout, args...)
}

// failsOnce is a standard output whose first write fails.
type failsOnce struct {
	bytes.Buffer
	failed bool
}

func (w *failsOnce) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, os.ErrClosed
	}
	return w.Buffer.Write(p)
}

// layout returns the text form of an error from its JSON form, in the
// layout of the example of the specification.
func layout(t *testing.T, element map[string]any) string {
	t.Helper()
	text := func(object map[string]any, member string) string {
		value, ok := object[member].(string)
		if !ok {
			t.Fatalf("member %s: got %v, want a string", member, object[member])
		}
		return value
	}
	var b strings.Builder
	b.WriteString("Error: " + text(element, "message") + " (" + text(element, "code") + ")\n")

	scope, ok := element["scope"].(map[string]any)
	if !ok || len(scope) != 5 {
		t.Fatalf("member scope: got %v, want an object with 5 members", element["scope"])
	}
	var parts []string
	for _, member := range []string{"server", "service", "release", "operation", "phase"} {
		value, present := scope[member]
		if !present {
			t.Fatalf("member scope.%s: got none, want a string or null", member)
		}
		if value != nil {
			parts = append(parts, member+" "+text(scope, member))
		}
	}
	if len(parts) > 0 {
		b.WriteString("  Scope:     " + strings.Join(parts, ", ") + "\n")
	}
	b.WriteString("  Cause:     " + text(element, "cause") + "\n")

	observed, ok := element["observed"].(map[string]any)
	if !ok {
		t.Fatalf("member observed: got %v, want an object", element["observed"])
	}
	b.WriteString("  Observed:  " + text(observed, "summary") + "\n")

	next, ok := element["next"].([]any)
	if !ok {
		t.Fatalf("member next: got %v, want a list", element["next"])
	}
	for i, entry := range next {
		action, ok := entry.(map[string]any)
		if !ok || len(action) != 2 {
			t.Fatalf("entry of next: got %v, want an object with action and command", entry)
		}
		label := "  Next:      "
		if i > 0 {
			label = "             "
		}
		b.WriteString(label + text(action, "action") + "\n")
		command, present := action["command"]
		if !present {
			t.Fatalf("member command of an entry of next: got none, want a string or null")
		}
		if command != nil {
			b.WriteString("               " + text(action, "command") + "\n")
		}
	}
	return b.String()
}

// Spec: CLI-030
// Spec: CLI-031
func TestEveryErrorIsComplete(t *testing.T) {
	form := regexp.MustCompile(`^[a-z][a-z_]*\.[a-z][a-z_]*$`)
	reported := map[exit.Code]bool{}
	for _, f := range failures() {
		t.Run(f.name, func(t *testing.T) {
			f.enter(t)
			asText, asJSON := f.run(t, false), f.run(t, true)
			if asText.err == nil || asJSON.err == nil {
				t.Fatalf("Run: got the errors %v and %v, want an error with text output and with JSON output", asText.err, asJSON.err)
			}
			e := structured(asText.err)
			reported[e.Code] = true

			if e.Code != f.wantCode {
				t.Errorf("code: got %q, want %q", e.Code, f.wantCode)
			}
			if !form.MatchString(string(e.Code)) {
				t.Errorf("code: got %q, want the form <area>.<condition>", e.Code)
			}
			declaration, declared := exit.LookupCode(e.Code)
			if !declared {
				t.Errorf("code: got %q, which is not declared, want a declared code", e.Code)
			}
			if !slices.Contains(declaration.Classes, e.Class) || e.Class != asText.class {
				t.Errorf("class: got %d with the exit class %d, want one of the declared classes %v as the exit class", e.Class, asText.class, declaration.Classes)
			}
			if e.Message == "" || e.Cause == "" || e.Observed == "" {
				t.Errorf("message, cause and observed state: got %q, %q and %q, want none empty", e.Message, e.Cause, e.Observed)
			}
			if len(e.Next) == 0 {
				t.Errorf("next actions: got none, want one or more")
			}
			for _, next := range e.Next {
				if next.Action == "" {
					t.Errorf("next action: got an entry without a sentence, want one in %v", e.Next)
				}
			}

			// The JSON form holds the same error, and the text form shows
			// every member of it.
			doc := decode(t, asJSON.stdout)
			if isError := doc["schema"] == "error/v1"; isError == f.ownDocument {
				t.Errorf("schema of the document: got %v, want the kind error exactly for a failure before the document of the command: %t", doc["schema"], !f.ownDocument)
			}
			if doc["exit_class"] != float64(asJSON.class) || asJSON.class != asText.class {
				t.Errorf("exit class: got %v in the document, %d with JSON output and %d with text output, want the same", doc["exit_class"], asJSON.class, asText.class)
			}
			errs, _ := doc["errors"].([]any)
			if len(errs) != 1 {
				t.Fatalf("errors of the document: got %d entries, want 1", len(errs))
			}
			element, ok := errs[0].(map[string]any)
			if !ok || len(element) != 7 {
				t.Fatalf("error of the document: got %v, want an object with the 7 fields of a structured error", errs[0])
			}
			if element["class"] != float64(e.Class) || element["code"] != string(e.Code) {
				t.Errorf("class and code of the document: got %v and %v, want %d and %q", element["class"], element["code"], e.Class, e.Code)
			}
			want := layout(t, element)
			if e.Class == exit.Usage {
				want += "Usage: " + synopsisOf(f.args) + "\n"
			}
			before, isLast := strings.CutSuffix(asJSON.stderr, want)
			if !isLast || (before != "") != f.diagnostics || (before != "" && !diagnosticLines().MatchString(before)) {
				t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the diagnostics of the configuration: %t", asJSON.stderr, want, f.diagnostics)
			}
			// A write that fails is another write in each form, so the
			// cause of that failure differs between the two.
			if !f.stdoutFailsOnce && asText.stderr != asJSON.stderr {
				t.Errorf("standard error with text output:\n got %q\nwant the same as with JSON output, %q", asText.stderr, asJSON.stderr)
			}
		})
	}
	waiting := notYetReachable()
	for _, declaration := range exit.Codes() {
		t.Run("reported_"+string(declaration.Code), func(t *testing.T) {
			issue, waits := waiting[declaration.Code]
			switch {
			case waits && reported[declaration.Code]:
				t.Errorf("failures that report %q: got one, want the code removed from the list of codes that no command reaches yet (%s)", declaration.Code, issue)
			case !waits && !reported[declaration.Code]:
				t.Errorf("failures that report %q: got none, want one or more in the test", declaration.Code)
			}
		})
	}
	for code, issue := range waiting {
		t.Run("waiting_"+string(code), func(t *testing.T) {
			if _, declared := exit.LookupCode(code); !declared {
				t.Errorf("code %q of the list of codes that no command reaches yet: got no declaration, want the entry removed", code)
			}
			if !regexp.MustCompile(`^#[1-9][0-9]*$`).MatchString(issue) {
				t.Errorf("issue of %q: got %q, want the number of the issue that makes the code reachable", code, issue)
			}
		})
	}
}

// notYetReachable returns the declared codes that no command line can
// reach yet, each with the issue whose work makes it reachable. A package
// can report a condition before a command uses the package. The list only
// shrinks: the test fails when a listed code is reported by a failure of
// this file, and when a listed code is no longer declared. A code that is
// not listed needs a failure that reports it.
func notYetReachable() map[exit.Code]string {
	return map[exit.Code]string{
		// internal/transport reports these codes. The first command that
		// contacts a server reaches them.
		exit.RuntimeDirectory:     "#25",
		exit.SSHAuthentication:    "#25",
		exit.SSHClientMissing:     "#25",
		exit.SSHClientUnsupported: "#25",
		exit.SSHClosedEarly:       "#25",
		exit.SSHConnectionLost:    "#25",
		exit.SSHControlSocket:     "#25",
		exit.SSHHostKeyChanged:    "#25",
		exit.SSHHostKeyRevoked:    "#25",
		exit.SSHHostKeyUnknown:    "#25",
		exit.SSHNameTemporary:     "#25",
		exit.SSHNameUnresolved:    "#25",
		exit.SSHRefused:           "#25",
		exit.SSHSessionLimit:      "#25",
		exit.SSHSharedAddress:     "#25",
		exit.SSHTimeout:           "#25",
		exit.SSHUnclassified:      "#25",
		exit.SSHUnreachable:       "#25",
		exit.TimeoutInvocation:    "#25",
		// internal/transport reports these codes for the trust records of
		// the project. The command that records trust reaches them.
		exit.TrustFile: "#25",
		exit.TrustLock: "#25",
		// internal/state reports the code for a state directory of a
		// later format. The first command that reads the state directory
		// reaches it.
		exit.StateUnsupportedFormat: "#35",
		// internal/lock reports these codes for a lock that cannot be
		// taken. The first command that takes a lock reaches them.
		exit.LockChangeInProgress: "#35",
		exit.LockFrozen:           "#35",
		exit.LockHeld:             "#35",
		exit.LockSessionFailed:    "#35",
		// internal/inventory reports these codes for a selection of
		// servers or services. The first command that evaluates a
		// selection reaches them.
		exit.ServiceDisabled:     "#26",
		exit.UsageEmptySelection: "#26",
		exit.UsageUnknownTarget:  "#26",
		// internal/deploy reports these codes for the procedures of one
		// service on one server. The first command that changes a service
		// reaches them.
		exit.ContainerNotRemoved: "#64",
		exit.ContainerNotStopped: "#64",
		exit.EngineRequestFailed: "#64",
		exit.MountInUse:          "#64",
		exit.NameCollision:       "#64",
		exit.RolloutCreateFailed: "#64",
		exit.RolloutNotReady:     "#64",
		exit.ServiceNotDeployed:  "#64",
		// internal/output reports these codes for a confirmation and for
		// the folder of the local log files. The first command that asks
		// for a confirmation or writes a local log file reaches them.
		exit.ConfirmationDeclined:   "#72",
		exit.ConfirmationRequired:   "#72",
		exit.LogDirectoryNotPrivate: "#72",
	}
}

// commandNamed returns the command with the name, such as "version" or
// "config validate".
func commandNamed(commands []command, name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

// synopsisOf returns the synopsis that a usage error of a command line of
// a test shows: that of the command that the command line names, otherwise
// that of the command with subcommands that it names, otherwise that of
// starshift. The command lines of the tests hold no value of an option that
// is the name of a command.
func synopsisOf(args []string) string {
	all := commands()
	for i, arg := range args {
		if cmd, ok := commandNamed(all, arg); ok {
			return cmd.synopsis
		}
		if len(subcommands(all, arg)) == 0 {
			continue
		}
		for _, next := range args[i+1:] {
			if cmd, ok := commandNamed(all, arg+" "+next); ok {
				return cmd.synopsis
			}
		}
		return "starshift [global options] " + arg + " <subcommand> [options] [arguments]"
	}
	return "starshift [global options] <command> [options] [arguments]"
}

// Spec: CLI-030
func TestWriteErrors_Layout(t *testing.T) {
	tests := []struct {
		name string
		err  *exit.StructuredError
		want string
	}{
		{
			name: "example_of_the_specification",
			err: &exit.StructuredError{
				Class:    exit.Failed,
				Code:     "rollout.not_ready",
				Message:  "the new container of web did not become ready",
				Scope:    exit.Scope{Server: "web-1", Service: "web", Release: "20261229-101502-8b1f4e7a", Phase: "rollout"},
				Cause:    "the readiness check failed 6 times in 30s: GET /up returned 503",
				Observed: "the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving",
				Next:     []exit.Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}},
			},
			want: "Error: the new container of web did not become ready (rollout.not_ready)\n" +
				"  Scope:     server web-1, service web, release 20261229-101502-8b1f4e7a, phase rollout\n" +
				"  Cause:     the readiness check failed 6 times in 30s: GET /up returned 503\n" +
				"  Observed:  the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving\n" +
				"  Next:      fix the cause and deploy again\n" +
				"               starshift deploy\n",
		},
		{
			name: "no_scope_and_two_next_actions",
			err: &exit.StructuredError{
				Class:    exit.Refused,
				Code:     "lock.held",
				Message:  "the lock is held",
				Cause:    "another operation holds the lock",
				Observed: "nothing was changed",
				Next: []exit.Action{
					{Action: "see who holds the lock", Command: "starshift lock status"},
					{Action: "run the command again when the other operation has ended"},
				},
			},
			want: "Error: the lock is held (lock.held)\n" +
				"  Cause:     another operation holds the lock\n" +
				"  Observed:  nothing was changed\n" +
				"  Next:      see who holds the lock\n" +
				"               starshift lock status\n" +
				"             run the command again when the other operation has ended\n",
		},
		{
			name: "usage_error_with_the_synopsis",
			err: &exit.StructuredError{
				Class:    exit.Usage,
				Code:     "usage.unknown_command",
				Message:  "no command was given",
				Cause:    "the command line names no command",
				Observed: "nothing was changed",
				Next:     []exit.Action{{Action: "see the list of commands", Command: "starshift --help"}},
			},
			want: "Error: no command was given (usage.unknown_command)\n" +
				"  Cause:     the command line names no command\n" +
				"  Observed:  nothing was changed\n" +
				"  Next:      see the list of commands\n" +
				"               starshift --help\n" +
				"Usage: starshift [global options] <command> [options] [arguments]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got bytes.Buffer
			if err := writeErrors(&got, []*exit.StructuredError{tt.err}, rootSynopsis, false); err != nil {
				t.Fatalf("writeErrors: got error %v, want none", err)
			}
			if got.String() != tt.want {
				t.Errorf("writeErrors:\n got %q\nwant %q", got.String(), tt.want)
			}
			document := mustJSON(t, output.ErrorOf(tt.err))
			var element map[string]any
			if err := json.Unmarshal([]byte(document), &element); err != nil {
				t.Fatalf("decode the JSON form: got error %v, want none", err)
			}
			want := strings.TrimSuffix(tt.want, "Usage: starshift [global options] <command> [options] [arguments]\n")
			if fromJSON := layout(t, element); fromJSON != want {
				t.Errorf("text form of the JSON form:\n got %q\nwant %q", fromJSON, want)
			}
		})
	}
}
