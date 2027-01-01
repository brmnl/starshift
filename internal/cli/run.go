package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// commandRun is the command that runs a task or an ad hoc command in a
// new container.
const commandRun = "run"

// The options of the command run
// (docs/spec/10-tasks-and-commands.md, TSK-005).
const (
	optionRelease         = "release"
	optionNoVolumes       = "no-volumes"
	optionNoSecrets       = "no-secrets"
	optionKeep            = "keep"
	optionAllowConcurrent = "allow-concurrent"
	optionEnv             = "env"
	optionEnvFromSecret   = "env-from-secret"
	optionInteractive     = "interactive"
	optionTTY             = "tty"
	optionRaw             = "raw"
	optionDetach          = "detach"
	optionRunList         = "list"
	optionRunStatus       = "status"
	optionRunLogs         = "logs"
	optionRunWait         = "wait"
	optionRunCancel       = "cancel"
	optionRunRemove       = "remove"
)

func runCommand() command {
	return command{
		name:     commandRun,
		group:    groupEveryday,
		purpose:  "Run a task or a command in a new container",
		synopsis: "starshift run <task> [--servers <selection>] [--release <id>] [--timeout <duration>] [--no-volumes] [--no-secrets] [--keep] [--allow-concurrent] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--log-file <file>] [--output text|json] [-- <argument>...]\n       starshift run <service> [options] -- <command> [<argument>...]",
		description: "Runs a named task of the configuration, or an ad hoc command, once in\n" +
			"a new container that is based on a service: the first argument names a\n" +
			"task or a service. For a task the arguments after -- are added to the\n" +
			"end of its command, and for a service they are the command and its\n" +
			"arguments. Each reaches the container as one argument, and no shell\n" +
			"interprets them.\n" +
			"\n" +
			"The container has the image that the base service runs on the server,\n" +
			"at its exact digest, or that of the release that --release names, and\n" +
			"the settings of the base service as the configuration on this machine\n" +
			"states them: its environment, its secrets, its volumes, its user and\n" +
			"its limits, without its routes, its published ports and its exceptions\n" +
			"to the safety settings. Without --servers the command creates exactly\n" +
			"one container on one server: the server of the task, otherwise the\n" +
			"first server of the base service. With --servers it runs on the\n" +
			"selected servers of the base service at the same time, and each line\n" +
			"of output begins with the name of its server.\n" +
			"\n" +
			"The command changes a server: it creates and starts a container. It\n" +
			"prints the server, the image, the mounts and the names of the secrets\n" +
			"before it does so, takes the lock only to create and start the\n" +
			"container, and asks for no confirmation. It then shows the output of\n" +
			"the command as it is produced, standard output on standard output and\n" +
			"standard error on standard error, with the values of secrets replaced,\n" +
			"and ends with the exit status of the command: the final line on\n" +
			"standard error states the run identifier, the server and the outcome.\n" +
			"A run whose output could not be read on a server, because of the\n" +
			"logging driver there, is refused before its task starts.\n" +
			"A container is removed after the exit status 0, unless --keep is\n" +
			"given or a part of the output is missing, and kept after every other\n" +
			"one. At the time limit and on the\n" +
			"first interrupt or termination signal the task is stopped, its\n" +
			"container removed and the last lines of its log kept. Stopping a task\n" +
			"part-way can leave its work half done: a task that changes data should\n" +
			"get a limit with a wide margin. Every invocation is a new run, and\n" +
			"nothing starts a task a second time.\n" +
			"\n" +
			"This version waits for every run. The forms that act on an earlier\n" +
			"run, a detached and an interactive run, raw output, the variables for\n" +
			"one command and the image of a version are refused before a server is\n" +
			"contacted, and the error names the option.",
		options: []option{
			{name: optionRelease, kind: kindValue, value: "id", def: "the release of the image that the base service runs", meaning: "Use the image of this release"},
			{name: optionVersion, kind: kindValue, value: "version", def: "none", meaning: "Use the image of this version"},
			{name: optionEnv, kind: kindList, value: "name=value", def: "none", meaning: "Set a variable for this run; may be repeated"},
			{name: optionEnvFromSecret, kind: kindList, value: "name=secret", def: "none", meaning: "Fill a variable from a declared secret; may be repeated"},
			{name: optionNoVolumes, kind: kindSwitch, def: "off", meaning: "Mount no volume and no bind mount"},
			{name: optionNoSecrets, kind: kindSwitch, def: "off", meaning: "Deliver no secret"},
			{name: optionInteractive, short: "i", kind: kindSwitch, def: "off", meaning: "Keep standard input open"},
			{name: optionTTY, short: "t", kind: kindSwitch, def: "off", meaning: "Allocate a terminal"},
			{name: optionRaw, kind: kindSwitch, def: "off", meaning: "Write the output byte for byte, without redaction"},
			{name: optionDetach, short: "d", kind: kindSwitch, def: "off", meaning: "Start the task and return"},
			{name: optionKeep, kind: kindSwitch, def: "off", meaning: "Keep the container after a successful run"},
			{name: optionAllowConcurrent, kind: kindSwitch, def: "off", meaning: "Start a named task although an earlier run of it is running"},
			{name: optionRunList, kind: kindSwitch, def: "off", meaning: "List the task containers of the project and environment"},
			{name: optionRunStatus, kind: kindValue, value: "id", def: "none", meaning: "Show the state of an earlier run"},
			{name: optionRunLogs, kind: kindValue, value: "id", def: "none", meaning: "Print the log of an earlier run"},
			{name: optionRunWait, kind: kindValue, value: "id", def: "none", meaning: "Wait for an earlier run"},
			{name: optionRunCancel, kind: kindValue, value: "id", def: "none", meaning: "Stop an earlier run and remove its container"},
			{name: optionRunRemove, kind: kindValue, value: "id", def: "none", meaning: "Remove the container of a finished run"},
		},
		globalDefaults: map[string]string{
			optionServers: "the server of the task, otherwise the first server of the base service",
			optionTimeout: "that of the task, or 10m for an ad hoc command",
		},
		globalMeanings: map[string]string{optionTimeout: "Limit the time of the task; 0s means no limit"},
		globalChecks:   map[string]func(value string) string{optionTimeout: checkTaskLimit},
		maxArguments:   1,
		passes:         true,
		examples: []string{
			"starshift run migrate",
			"starshift run migrate --timeout 30m -- --step 3",
			"starshift run web -- bin/console --version",
			"starshift run web --servers web1,web2 --output json -- bin/check",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The command of the task exited with the status 0; with several servers, every command did"},
			{class: exit.Failed, when: "The time limit expired, or the container could not be created or started; with several servers, a command exited with another status. A command that ran to its end on one server gives its own exit status, 0 to 255, in the place of an exit class"},
			{class: exit.Usage, when: "The command line is not valid: the first argument names neither a task nor a service, a service is named without a command, or a selected server does not run the base service"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before a container was created: the base service is not deployed on the server, the release is not kept there, a held lock, a freeze, a server that cannot be reached or fails a check, a secret that cannot be resolved, storage that is missing or in use, an earlier run of the task that is running, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "The outcome of a run is not known: the connection or the lock was lost after the container may have been started"},
		}, signalClasses("the run: its task was cancelled")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runRun,
	}
}

// checkTaskLimit is the rule of the value of --timeout for the command
// run: a duration, of which zero means no limit (TSK-011).
func checkTaskLimit(value string) string {
	_, reason := parseDuration(value)
	return reason
}

// runOptions is what the command line asks of the command run.
type runOptions struct {
	// name is the first argument: a task or a service.
	name string
	// arguments are the arguments after "--".
	arguments []string
	release   string
	// limit is the value of --timeout, or nil without the option.
	limit           *time.Duration
	noVolumes       bool
	noSecrets       bool
	keep            bool
	allowConcurrent bool
	// unbuilt names the options of the command line that select a part
	// which this version does not hold yet.
	unbuilt []string
}

// readRunOptions reads the arguments and the options of the command and
// reports the usage errors that need no configuration.
func readRunOptions(a *app, cmd *cobra.Command) (runOptions, error) {
	var o runOptions
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	for name, part := range map[string]string{
		optionRunList:     "the list of the task containers",
		optionInteractive: "an interactive run",
		optionTTY:         "a run with a terminal",
		optionRaw:         "raw output",
		optionDetach:      "a detached run",
	} {
		if flag(name) {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	for name, part := range map[string]string{
		optionRunStatus:     "the state of an earlier run",
		optionRunLogs:       "the log of an earlier run",
		optionRunWait:       "the wait for an earlier run",
		optionRunCancel:     "the end of an earlier run",
		optionRunRemove:     "the removal of the container of an earlier run",
		optionEnv:           "a variable for one command",
		optionEnvFromSecret: "a variable for one command that a secret fills",
		optionVersion:       "the image of a version, which is resolved through a registry",
	} {
		if len(a.line.given[name]) > 0 {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	slices.Sort(o.unbuilt)
	if len(a.line.given[optionRelease]) > 0 && len(a.line.given[optionVersion]) > 0 {
		return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", optionRelease, optionVersion),
			"a run uses the image of one release or of one version")
	}
	if len(o.unbuilt) > 0 {
		return o, nil
	}
	own := a.line.arguments[:len(a.line.arguments)-len(a.line.passed)]
	if len(own) == 0 {
		return o, &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageMissingArgument,
			Message:  "run needs the name of a task or of a service",
			Cause:    "the command line names none before the options and before --",
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	o.name, o.arguments = own[0], slices.Clone(a.line.passed)
	if values := a.line.given[optionRelease]; len(values) > 0 {
		o.release = values[len(values)-1]
		if !state.ValidRelease(o.release) {
			return o, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(o.release), optionRelease),
				"a release identifier has the form YYYYMMDD-HHMMSS-<8 hexadecimal characters>, such as 20261229-143015-3f9a1c2b; identifiers are not abbreviated")
		}
	}
	if values := a.line.given[optionTimeout]; len(values) > 0 {
		// The command line was checked before, so the option has one valid
		// value.
		limit, _ := parseDuration(values[0])
		o.limit = &limit
	}
	o.noVolumes, o.noSecrets, o.keep, o.allowConcurrent = flag(optionNoVolumes), flag(optionNoSecrets), flag(optionKeep), flag(optionAllowConcurrent)
	return o, nil
}

// runNotBuilt returns the refusal of a run that needs a part which this
// version does not hold yet. No server was contacted.
func runNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RunNotBuilt,
		Message:  "the run needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line, or use a later version of starshift"}},
	}
}

func runRun(a *app, cmd *cobra.Command) error {
	options, err := readRunOptions(a, cmd)
	if err != nil {
		return err
	}
	if len(options.unbuilt) > 0 {
		return runNotBuilt(options.unbuilt)
	}
	// The option --timeout limits the task and not the invocation
	// (CLI-009): the work of the invocation has no limit of its own.
	return a.withServersWithin(cmd.Context(), timeLimit{}, func(ctx context.Context, r *remote) error {
		request, err := options.request(a, r)
		if err != nil {
			return err
		}
		if request.Run, err = deploy.NewRunID(); err != nil {
			return fmt.Errorf("create the run identifier: %w", err)
		}
		// The command connects to the servers of the run and to no other.
		r.servers = request.Servers
		return a.operate(ctx, r, operating{
			command: commandRun,
			output:  true,
			run: func(ctx context.Context, s *session) finished {
				shown := a.taskOutput(len(request.Servers) > 1, redactor(s.known))
				request.Operation = s.operation
				request.Reach, request.Events = s.reached, s.presentation
				request.Credentials = credentialsOf(r.effective, s.resolver)
				request.Secrets = resolved{resolver: s.resolver, messages: a.messages}
				request.Engines = s.engines
				request.Output, request.Written = shown.of, shown.finish
				// The task is followed to its end also when nobody takes its
				// output any more.
				defer stop.KeepPipes()()
				result := operations.Task(ctx, request)
				return a.ran(result)
			},
		})
	})
}

// ran returns how the command run ended: with the final line of each run
// (TSK-010), with the exit status of the command of the task where one
// run was waited for and its command ran to its end, and otherwise with
// the error that carries the exit class (TSK-012).
func (a *app) ran(result operations.TaskResult) finished {
	done := finished{
		standing: ranStanding(result.Class, result.Outcome),
		final:    output.Final{Class: result.Class, Outcome: result.Outcome, StateAfter: output.AfterUnchanged},
		document: func(summary output.Summary) any {
			return operations.NewTaskDocument(a.inv.Build.Version, summary, result)
		},
	}
	for _, run := range result.Runs {
		done.notices = append(done.notices, run.Line())
	}
	switch {
	case result.Class == exit.Success:
	case result.Outcome == output.OutcomeExited:
		done.err = &exit.StatusError{Status: int(result.Class)}
	case len(result.Errors) == 0:
		done.err = &exit.ClassError{Class: result.Class, Err: &exit.StructuredError{
			Class:    result.Class,
			Code:     exit.InternalUnexpected,
			Message:  "the run ended without its error",
			Cause:    "the result of the run states the exit class " + fmt.Sprint(int(result.Class)) + " and no error",
			Observed: "the final lines state what was observed of each run",
			Next:     []exit.Action{{Action: "report this with the output of starshift version"}},
		}}
	default:
		primary := result.Errors[0]
		for _, reported := range result.Errors {
			if reported.Class == result.Class {
				primary = reported
				break
			}
		}
		done.err = &reportedError{err: primary, class: result.Class}
	}
	return done
}

// request returns the run that the command line asks for, from the
// configuration: the task or the base service that the first argument
// names, and the servers of the run (TSK-005, TSK-006). No server is
// contacted.
func (o runOptions) request(a *app, r *remote) (operations.TaskRequest, error) {
	request := operations.TaskRequest{
		Effective:       r.effective,
		Inventory:       r.inventory,
		Arguments:       o.arguments,
		Release:         o.release,
		NoVolumes:       o.noVolumes,
		NoSecrets:       o.noSecrets,
		Limit:           o.limit,
		Keep:            o.keep,
		AllowConcurrent: o.allowConcurrent,
		Operator:        a.operatorOf(),
		ToolVersion:     a.inv.Build.Version,
		LockWait:        a.lockWait(),
	}
	tasks := valueAt(r.effective.Document, "tasks")
	_, isService := r.inventory.Service(o.name)
	switch {
	case valueAt(tasks, o.name) != nil:
		request.Task = o.name
	case isService && len(o.arguments) == 0:
		return request, &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageMissingArgument,
			Message:  "run needs a command for the service " + o.name,
			Cause:    "the first argument names a service, and no command follows after --",
			Observed: nothingDone,
			Next:     []exit.Action{{Action: "name the command and its arguments after --", Command: "starshift run " + o.name + " -- <command> [<argument>...]"}},
		}
	case isService:
		request.Service = o.name
	default:
		return request, o.unknownName(a, r, tasks)
	}
	place, err := definition.PlaceTask(r.effective, r.inventory, request.Task, request.Service)
	var invalid *definition.InputError
	switch {
	case errors.As(err, &invalid):
		return request, invalidValue(a.line.command, quote(o.name)+" has no container to be based on", invalid.Problem)
	case err != nil:
		return request, fmt.Errorf("read the task of the configuration: %w", err)
	case place.Stateful && o.release != "":
		return request, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given for the stateful service %s", optionRelease, place.Service),
			"a stateful service belongs to no release: a task of it runs the image of its container")
	}
	request.Servers, err = o.servers(a, r, place)
	return request, err
}

// unknownName returns the usage error of a first argument that names
// neither a task nor a service, with the tasks and the services that the
// configuration defines.
func (o runOptions) unknownName(a *app, r *remote, tasks *config.Node) *exit.StructuredError {
	var defined, services []string
	if tasks != nil {
		for _, entry := range tasks.Entries {
			defined = append(defined, entry.Key)
		}
	}
	for _, service := range r.inventory.Services {
		if service.Enabled {
			services = append(services, service.Name)
		}
	}
	list := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownTarget,
		Message:  quote(o.name) + " names neither a task nor a service of the environment " + r.environment,
		Cause:    "the defined tasks are: " + list(defined) + "; the services are: " + list(services),
		Observed: "no server was contacted, and nothing was changed",
		Next:     helpOf(a.line.command),
	}
}

// servers returns the servers of the run (TSK-006): without --servers
// the one server of the task, and with it the selected servers among
// those of the base service. A server that is named in full and on which
// the base service does not run is a usage error.
func (o runOptions) servers(a *app, r *remote, place definition.TaskPlace) ([]inventory.Server, error) {
	values := a.line.given[optionServers]
	if len(values) == 0 {
		server, found := r.inventory.Server(place.Server)
		if !found {
			return nil, fmt.Errorf("the inventory holds no server %s, which the task names", place.Server)
		}
		return []inventory.Server{server}, nil
	}
	for _, value := range values {
		for _, term := range strings.Split(value, ",") {
			if strings.HasPrefix(term, "-") {
				// An exclusion removes servers and names none to run on.
				continue
			}
			for _, name := range strings.Split(term, "+") {
				if _, declared := r.inventory.Server(name); declared && !slices.Contains(place.Servers, name) {
					return nil, &exit.StructuredError{
						Class:    exit.Usage,
						Code:     exit.UsageUnknownTarget,
						Message:  fmt.Sprintf("--%s names %s, on which %s does not run", optionServers, name, place.Service),
						Cause:    "a run is based on a service and runs on servers of that service: " + strings.Join(place.Servers, ", "),
						Observed: nothingDone,
						Next:     helpOf(a.line.command),
					}
				}
			}
		}
	}
	var servers []inventory.Server
	for _, server := range r.servers {
		if slices.Contains(place.Servers, server.Name) {
			servers = append(servers, server)
		}
	}
	if len(servers) == 0 {
		return nil, &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageEmptySelection,
			Message:  fmt.Sprintf("--%s selects no server on which %s runs", optionServers, place.Service),
			Cause:    "the base service runs on " + strings.Join(place.Servers, ", "),
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	return servers, nil
}

// taskOutput writes the output of the tasks of a run as it is produced
// (TSK-010): what a command writes to its standard output goes to the
// standard output of starshift, and with JSON output to its standard
// error, and what it writes to its standard error to standard error.
// Each line has every known form of a resolved secret replaced
// (docs/spec/12-secrets.md, SCT-028), and for a run on several servers it
// begins with the name of its server (TSK-007). The lines of several
// servers and of both streams are written one at a time.
type taskOutput struct {
	mu       sync.Mutex
	stdout   io.Writer
	stderr   io.Writer
	prefixed bool
	redact   func(text string) string
	lines    []*lineWriter
	// lost is the first error by which a part of the output of each server
	// could not be written.
	lost map[string]error
}

// taskOutput returns the writer of the output of the tasks of a run.
func (a *app) taskOutput(prefixed bool, redact func(text string) string) *taskOutput {
	shown := &taskOutput{stdout: a.inv.Stdout, stderr: a.inv.Stderr, prefixed: prefixed, redact: redact, lost: map[string]error{}}
	if a.form == outputJSON {
		// Standard output holds the result document alone.
		shown.stdout = a.inv.Stderr
	}
	return shown
}

// of returns the streams that take the output of the task on a server.
func (o *taskOutput) of(server string) engine.Streams {
	prefix := ""
	if o.prefixed {
		prefix = server + ": "
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	stdout := &lineWriter{shown: o, server: server, to: o.stdout, prefix: prefix}
	stderr := &lineWriter{shown: o, server: server, to: o.stderr, prefix: prefix}
	o.lines = append(o.lines, stdout, stderr)
	return engine.Streams{Stdout: stdout, Stderr: stderr}
}

// finish writes what is left of a last line of a server that has no line
// ending, and returns the first error by which a part of the output of the
// server could not be written, or nil.
func (o *taskOutput) finish(server string) error {
	o.mu.Lock()
	lines := slices.Clone(o.lines)
	o.mu.Unlock()
	for _, line := range lines {
		if line.server == server {
			line.flush()
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lost[server]
}

// maxOutputLine is the longest beginning of a line of the output of a
// task that is held back for its line ending. What a longer line holds
// is written as it arrives.
const maxOutputLine = 64 * 1024

// lineWriter writes one output stream of one task line by line.
type lineWriter struct {
	shown  *taskOutput
	server string
	to     io.Writer
	prefix string
	// held holds the beginning of a line whose ending has not arrived. One
	// goroutine writes to a lineWriter.
	held []byte
}

// Write takes the next part of the stream and writes every line that it
// completes. It never fails the copy of the log: a stream of starshift
// that takes nothing ends no task. finish returns the error.
func (l *lineWriter) Write(p []byte) (int, error) {
	l.held = append(l.held, p...)
	for {
		at := bytes.IndexByte(l.held, '\n')
		if at < 0 && len(l.held) < maxOutputLine {
			return len(p), nil
		}
		if at < 0 {
			at = len(l.held) - 1
		}
		l.line(l.held[:at+1])
		l.held = l.held[at+1:]
	}
}

// flush writes a last line without a line ending.
func (l *lineWriter) flush() {
	if len(l.held) > 0 {
		l.line(l.held)
		l.held = nil
	}
}

// line writes one line, with the forms of resolved secrets replaced.
func (l *lineWriter) line(text []byte) {
	shown := l.prefix + l.shown.redact(string(text))
	l.shown.mu.Lock()
	defer l.shown.mu.Unlock()
	if _, err := io.WriteString(l.to, shown); err != nil && l.shown.lost[l.server] == nil {
		l.shown.lost[l.server] = err
	}
}
