package cli

import (
	"context"
	"fmt"
	"io"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
)

// commandExec is the command that runs a command in the current container
// of a service.
const commandExec = "exec"

// The options of the command exec that no other command has
// (docs/spec/10-tasks-and-commands.md, TSK-021).
const (
	optionUser    = "user"
	optionWorkdir = "workdir"
)

func execCommand() command {
	return command{
		name:     commandExec,
		group:    groupEveryday,
		purpose:  "Run a command in the running container of a service",
		synopsis: "starshift exec <service> [--servers <selection>] [--interactive] [--user <user>] [--workdir <path>] [--timeout <duration>] [--environment <name>] [--config <file>] [--log-file <file>] [--output text|json] -- <command> [<argument>...]",
		description: "Runs a command in the current container of an application service or of\n" +
			"a stateful service, which has to be in the state running. The words\n" +
			"after -- are the command and its arguments. Each reaches the container\n" +
			"as one argument, and no shell interprets them: name one to use one, as\n" +
			"in -- sh -c '<command>'. To run a command in a new container, use run.\n" +
			"\n" +
			"The command acts on one container on one server. For a service that\n" +
			"runs on several servers, --servers has to select one of them.\n" +
			"\n" +
			"It shows the output of the command as it is produced, standard output\n" +
			"on standard output and standard error on standard error, and ends with\n" +
			"the exit status of the command: the final line on standard error\n" +
			"states the service, the server and the outcome. With --interactive the\n" +
			"command reads the standard input of starshift until its end. The\n" +
			"command resolves no secret, so the value of a secret that the output\n" +
			"holds is not recognised and not replaced.\n" +
			"\n" +
			"The command runs as the user of the container, or as the one that\n" +
			"--user names, with the environment of the container and with no more\n" +
			"privileges than the container has. It creates and starts no container\n" +
			"and changes no release. It takes no lock: it works while a deployment\n" +
			"runs and while a freeze is set. The audit log of the server records\n" +
			"that the command was used, and not what was run.\n" +
			"\n" +
			"Limits: the command is not the main process of the container. It ends\n" +
			"when the container stops or is replaced by a deployment, which it does\n" +
			"not delay. Its output is not part of the log of the container. It is\n" +
			"not restarted, is not part of the release, and counts against the\n" +
			"resource limits of the container. What it changes in the file system\n" +
			"of the container is lost when the container is replaced, and what a\n" +
			"person changes through it is drift, which is reported and not\n" +
			"corrected. starshift cannot stop the command: after a signal, at the\n" +
			"limit of --timeout and after a lost connection it may run on in the\n" +
			"container, and nothing runs it again.\n" +
			"\n" +
			"This version has no terminal, no raw output and no variables for one\n" +
			"command: these options are refused before a server is contacted.",
		options: []option{
			{name: optionInteractive, short: "i", kind: kindSwitch, def: "off", meaning: "Send standard input to the command until its end"},
			{name: optionTTY, short: "t", kind: kindSwitch, def: "off", meaning: "Allocate a terminal"},
			{name: optionRaw, kind: kindSwitch, def: "off", meaning: "Write the output byte for byte, without redaction"},
			{name: optionEnv, kind: kindList, value: "name=value", def: "none", meaning: "Set a variable for this command; may be repeated"},
			{name: optionEnvFromSecret, kind: kindList, value: "name=secret", def: "none", meaning: "Fill a variable from a declared secret; may be repeated"},
			{name: optionUser, kind: kindValue, value: "user", def: "the user of the container", meaning: "Run as this user of the container"},
			{name: optionWorkdir, kind: kindValue, value: "path", def: "that of the container", meaning: "Working directory in the container"},
		},
		globalDefaults: map[string]string{optionServers: "the server of the service, where it runs on one"},
		maxArguments:   1,
		passes:         true,
		examples: []string{
			"starshift exec web -- cat /etc/os-release",
			"starshift exec web --servers web2 -- sh -c 'ls -l /tmp'",
			"starshift exec web --user root -- id",
			"starshift exec db --interactive -- psql -U postgres shop < query.sql",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The command exited with the status 0"},
			{class: exit.Failed, when: "The command could not be started in the container, or it ended with the status 0 although the standard input of starshift could not be read to its end. Any other command that ran to its end gives its own exit status, 0 to 255, in the place of an exit class"},
			{class: exit.Usage, when: "The command line is not valid: no service or no command is named, the service is not defined, or not exactly one of its servers is selected"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before the command was started: the service is not in the state running on the server, or is disabled; the server cannot be reached or fails a check; or a part that this version does not hold yet"},
			{class: exit.Partial, when: "The outcome of the command is not known: the connection was lost, the limit of --timeout was reached, or the container was removed while the command ran"},
		}, signalClasses("the work on the command, which may run on in the container")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runExec,
	}
}

// execOptions is what the command line asks of the command exec.
type execOptions struct {
	service     string
	arguments   []string
	user        string
	workdir     string
	interactive bool
	// unbuilt names the options of the command line that select a part
	// which this version does not hold yet.
	unbuilt []string
}

// readExecOptions reads the arguments and the options of the command and
// reports the usage errors that need no configuration.
func readExecOptions(a *app, cmd *cobra.Command) (execOptions, error) {
	var o execOptions
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	for name, part := range map[string]string{
		optionTTY: "a terminal",
		optionRaw: "raw output",
	} {
		if flag(name) {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	for name, part := range map[string]string{
		optionEnv:           "a variable for one command",
		optionEnvFromSecret: "a variable for one command that a secret fills",
	} {
		if len(a.line.given[name]) > 0 {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	slices.Sort(o.unbuilt)
	if len(o.unbuilt) > 0 {
		return o, nil
	}
	missing := func(message, cause string) error {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageMissingArgument,
			Message:  message,
			Cause:    cause,
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	own := a.line.arguments[:len(a.line.arguments)-len(a.line.passed)]
	if len(own) == 0 {
		return o, missing("exec needs the name of a service", "the command line names none before the options and before --")
	}
	o.service, o.arguments = own[0], slices.Clone(a.line.passed)
	if len(o.arguments) == 0 {
		return o, missing("exec needs a command for the service "+o.service, "no command follows after --")
	}
	last := func(name string) (string, bool) {
		values := a.line.given[name]
		if len(values) == 0 {
			return "", false
		}
		return values[len(values)-1], true
	}
	var given bool
	if o.user, given = last(optionUser); given && o.user == "" {
		return o, invalidValue(a.line.command, "the value of --"+optionUser+" is empty", "the option takes a user of the container, by its name or its number")
	}
	if o.workdir, given = last(optionWorkdir); given && !path.IsAbs(o.workdir) {
		return o, invalidValue(a.line.command, quote(o.workdir)+" is not a value of --"+optionWorkdir, "the option takes an absolute path in the container")
	}
	o.interactive = flag(optionInteractive)
	return o, nil
}

// execNotBuilt returns the refusal of a command line that needs a part
// which this version does not hold yet. No server was contacted.
func execNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ExecNotBuilt,
		Message:  "the command needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line, or use a later version of starshift"}},
	}
}

func runExec(a *app, cmd *cobra.Command) error {
	options, err := readExecOptions(a, cmd)
	if err != nil {
		return err
	}
	if len(options.unbuilt) > 0 {
		return execNotBuilt(options.unbuilt)
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		server, err := options.target(a, r)
		if err != nil {
			return err
		}
		// The command connects to the one server and to no other.
		r.servers = []inventory.Server{server}
		return a.operate(ctx, r, operating{
			command: commandExec,
			output:  true,
			run: func(ctx context.Context, s *session) finished {
				shown := a.taskOutput(false, redactor(s.known))
				streams := shown.of(server.Name)
				if options.interactive {
					streams.Stdin = a.input()
				}
				// The command is followed to its end also when nobody takes
				// its output any more.
				defer stop.KeepPipes()()
				result := operations.Exec(ctx, operations.ExecRequest{
					Operation:   s.operation,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Service:     options.service,
					Server:      server,
					Arguments:   options.arguments,
					User:        options.user,
					WorkingDir:  options.workdir,
					Operator:    a.operatorOf(),
					ToolVersion: a.inv.Build.Version,
					Reach:       s.reached,
					Events:      s.presentation,
					Engines:     s.engines,
					Streams:     streams,
					Written:     func() error { return shown.finish(server.Name) },
				})
				return a.executed(result)
			},
		})
	})
}

// target returns the one server whose container the command runs in
// (TSK-022): the service has to be defined and enabled, and exactly one of
// its servers selected. No server is contacted.
func (o execOptions) target(a *app, r *remote) (inventory.Server, error) {
	service, defined := r.inventory.Service(o.service)
	if !defined {
		names := make([]string, 0, len(r.inventory.Services))
		for _, known := range r.inventory.Services {
			names = append(names, known.Name)
		}
		if len(names) == 0 {
			names = []string{"none"}
		}
		return inventory.Server{}, &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageUnknownTarget,
			Message:  quote(o.service) + " names no service of the environment " + r.environment,
			Cause:    "the services are: " + strings.Join(names, ", "),
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	if !service.Enabled {
		// The selection of the inventory states the refusal of a disabled
		// service for every command.
		if _, err := r.inventory.SelectServices([]string{o.service}, nil); err != nil {
			return inventory.Server{}, err
		}
		return inventory.Server{}, fmt.Errorf("the service %s is disabled and has no server", o.service)
	}
	var selected []inventory.Server
	var names []string
	for _, server := range r.servers {
		if slices.Contains(service.Servers, server.Name) {
			selected, names = append(selected, server), append(names, server.Name)
		}
	}
	switch {
	case len(selected) == 1:
		return selected[0], nil
	case len(selected) == 0:
		return inventory.Server{}, &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageEmptySelection,
			Message:  fmt.Sprintf("--%s selects no server on which %s runs", optionServers, o.service),
			Cause:    "the service runs on " + strings.Join(service.Servers, ", "),
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	return inventory.Server{}, &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageServerRequired,
		Message:  fmt.Sprintf("exec acts on one server, and %d servers of %s are selected: %s", len(names), o.service, strings.Join(names, ", ")),
		Cause:    "a command runs in exactly one container on exactly one server",
		Observed: nothingDone,
		Next:     []exit.Action{{Action: "select one of the servers with --" + optionServers, Command: "starshift exec " + o.service + " --" + optionServers + " " + names[0] + " -- <command> [<argument>...]"}},
	}
}

// executed returns how the command exec ended: with its final line, with
// the exit status of the command where it ran to its end, and otherwise
// with the error that carries the exit class (TSK-021).
func (a *app) executed(result operations.ExecResult) finished {
	done := finished{
		standing: ranStanding(result.Class, result.Outcome),
		final:    output.Final{Class: result.Class, Outcome: result.Outcome, StateAfter: output.AfterUnchanged},
		document: func(summary output.Summary) any {
			return operations.NewExecDocument(a.inv.Build.Version, summary, result)
		},
	}
	if line := result.Line(); line != "" {
		done.notices = append(done.notices, line)
	}
	switch {
	case result.Outcome == output.OutcomeExited && result.Class == exit.Success:
	case result.Outcome == output.OutcomeExited:
		done.err = &exit.StatusError{Status: int(result.Class)}
	case len(result.Errors) > 0:
		done.err = &reportedError{err: result.Errors[0], class: result.Class}
	default:
		done.err = fmt.Errorf("the command ended with the exit class %d and without its error", result.Class)
	}
	return done
}

// input returns the standard input of starshift for a command in a
// container. It can be closed while a read waits for the next bytes.
func (a *app) input() io.ReadCloser {
	return &openInput{from: a.inv.Stdin, parts: make(chan inputPart), closed: make(chan struct{})}
}

// openInput reads a stream whose read cannot be interrupted, such as the
// standard input of a process, so that Close ends a Read that waits. The
// goroutine that reads the stream ends with the next bytes, or with the
// process.
type openInput struct {
	from   io.Reader
	begin  sync.Once
	end    sync.Once
	parts  chan inputPart
	closed chan struct{}
	rest   inputPart
}

// inputPart is what one read of the stream returned.
type inputPart struct {
	content []byte
	err     error
}

// Read returns the next bytes of the stream, and io.EOF after Close.
func (i *openInput) Read(p []byte) (int, error) {
	if i.from == nil {
		return 0, io.EOF
	}
	i.begin.Do(func() { go i.copy() })
	if len(i.rest.content) == 0 && i.rest.err == nil {
		select {
		case i.rest = <-i.parts:
		case <-i.closed:
			return 0, io.EOF
		}
	}
	n := copy(p, i.rest.content)
	i.rest.content = i.rest.content[n:]
	if len(i.rest.content) == 0 && i.rest.err != nil {
		return n, i.rest.err
	}
	return n, nil
}

// copy hands the parts of the stream to Read until its end.
func (i *openInput) copy() {
	for {
		content := make([]byte, 32*1024)
		n, err := i.from.Read(content)
		select {
		case i.parts <- inputPart{content: content[:n], err: err}:
		case <-i.closed:
			return
		}
		if err != nil {
			return
		}
	}
}

// Close ends a Read that waits. It closes nothing of the stream.
func (i *openInput) Close() error {
	i.end.Do(func() { close(i.closed) })
	return nil
}

var _ io.ReadCloser = (*openInput)(nil)
