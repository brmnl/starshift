package secret

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// maxReaders is the number of sources other than commands that one call
// of Resolve reads at the same time.
const maxReaders = 8

// Options holds what a Resolver needs of one invocation. The definitions
// come from the configuration of the operator machine and from nowhere
// else: nothing that a server holds supplies a command, a path or the
// name of a variable (SCT-015).
type Options struct {
	// Definitions holds the definitions of the secrets of the effective
	// configuration, in the order of the configuration. Definitions
	// returns them.
	Definitions []Definition
	// Root is the folder of the configuration file: the project root.
	// A relative path of a file source is resolved against it, and it is
	// the working directory of a secret command.
	Root string
	// Home is the home directory of the user who runs starshift, as an
	// absolute path. A leading "~/" of a file source stands for it.
	Home string
	// Lookup returns the value of an environment variable of the
	// starshift process and whether it is set, as os.LookupEnv does. The
	// package reads the environment through it only, at the time a
	// secret is resolved. A nil Lookup sets no variable.
	Lookup func(name string) (value string, set bool)
	// Environ returns the environment of the starshift process as
	// entries of the form "name=value", as os.Environ does. Only the
	// names are taken from it, for a selection of pass_environment that
	// ends with "*"; every value is read through Lookup.
	Environ func() []string
	// Project and Environment are the project name and the environment
	// name, and Operation is the identifier of the invocation. A secret
	// command receives them as STARSHIFT_PROJECT, STARSHIFT_ENVIRONMENT
	// and STARSHIFT_OPERATION_ID (SCT-005).
	Project     string
	Environment string
	Operation   string
	// Known is the set of the secret values of the invocation, which the
	// filters of relayed output share. Every resolved value is added to
	// it before the value can be obtained (SCT-028). A nil Known means a
	// set of the resolver alone.
	Known *Set
}

// Resolver resolves the secrets of one invocation on the operator
// machine, each only when a call names it and at most once (SCT-011): the
// value is held in memory only, every consumer receives the same value,
// and a source is not read again, also not after it failed. A Resolver
// writes nothing: no log, no output and no file. It is safe for
// concurrent use.
type Resolver struct {
	options Options
	// positions maps the name of a secret to its place in secrets.
	positions map[string]int
	// secrets holds the state of each defined secret, in the order of
	// the configuration.
	secrets []*resolution
	// sources holds the variables that a defined secret names as its
	// source environment. No command receives one (SCT-005).
	sources map[string]bool
	// oneCommand is held while a secret command runs: one command runs
	// at a time (SCT-004).
	oneCommand chan struct{}
	// killDelay is the time between the two signals that end a command.
	killDelay time.Duration
}

// resolution is the state of one secret in an invocation.
type resolution struct {
	definition Definition
	// origin is the read of the source of the secret. Secrets with
	// identical sources share one (SCT-008).
	origin *reading

	// mu guards the fields below.
	mu sync.Mutex
	// done is true when the content of the source was processed: the
	// secret then has its value or its fault for the rest of the
	// invocation.
	done bool
	// sealed is the value of the secret.
	sealed Value
	failed *fault
}

// reading is one read of a source.
type reading struct {
	// first is the first definition with this source.
	first Definition
	// turn is held by the one call that reads the source or looks at the
	// result. The fields below belong to its holder.
	turn chan struct{}
	// done is true when the source was read: content or failed then
	// holds the result for the rest of the invocation.
	done bool
	// content is what the source supplied. It is never changed.
	content []byte
	failed  *fault
}

// identical is what makes two sources the same read (SCT-008): two
// commands with equal command strings, pass_environment lists and
// timeouts, two files that resolve to the same path, and two references
// to the same variable.
type identical struct {
	kind    SourceKind
	source  string
	passed  string
	timeout time.Duration
}

// Failure is one failed resolution: the error of SCT-014 and the secrets
// that it applies to.
type Failure struct {
	// Secrets names the secrets of the call that have no value because
	// of the failure, in the order of the configuration. A failed read
	// of a source that several secrets share is one Failure (SCT-008).
	Secrets []string
	// Err is the error. It names the secrets and their source and holds
	// no value, no part of what was read and no output of a command. As
	// the error of a command it has the exit class 4.
	Err *exit.StructuredError
}

// Report is the result of one call of Resolve.
type Report struct {
	// Failures holds every failure among the secrets of the call, not
	// only the first, in the order of the configuration (SCT-013).
	Failures []Failure
	// Unfiltered names the secrets of the call whose value, or a line of
	// it, is shorter than MinLength and is therefore not replaced in
	// relayed output. The caller warns once for each, by name (SCT-028).
	// A name is reported by one call only.
	Unfiltered []string
}

// NewResolver returns the resolver of an invocation. It reads nothing:
// no variable is examined, no file is looked at and no command runs
// before a call of Resolve names a secret. Of two definitions with the
// same name the first counts.
func NewResolver(options Options) *Resolver {
	r := &Resolver{
		options:    options,
		positions:  map[string]int{},
		sources:    map[string]bool{},
		oneCommand: make(chan struct{}, 1),
		killDelay:  killDelay,
	}
	if r.options.Known == nil {
		r.options.Known = &Set{}
	}
	readings := map[identical]*reading{}
	for _, definition := range options.Definitions {
		if _, defined := r.positions[definition.Name]; defined {
			continue
		}
		definition.PassEnvironment = slices.Clone(definition.PassEnvironment)
		if definition.Kind == SourceEnvironment {
			r.sources[definition.Source] = true
		}
		same := r.identityOf(definition)
		origin, shared := readings[same]
		if !shared {
			origin = &reading{first: definition, turn: make(chan struct{}, 1)}
			readings[same] = origin
		}
		r.positions[definition.Name] = len(r.secrets)
		r.secrets = append(r.secrets, &resolution{definition: definition, origin: origin})
	}
	return r
}

// identityOf returns what makes the source of a definition the same read
// as that of another definition.
func (r *Resolver) identityOf(definition Definition) identical {
	switch definition.Kind {
	case SourceCommand:
		timeout := definition.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		return identical{
			kind: SourceCommand, source: definition.Source, timeout: timeout,
			passed: strings.Join(definition.PassEnvironment, "\x00"),
		}
	case SourceFile:
		return identical{kind: SourceFile, source: r.identity(definition)}
	}
	return identical{kind: definition.Kind, source: definition.Source}
}

// Defined reports whether the configuration defines a secret with the
// name.
func (r *Resolver) Defined(name string) bool {
	_, defined := r.positions[name]
	return defined
}

// Value returns the value of a secret that a call of Resolve resolved.
// It reports false for a secret that was not resolved yet, that failed
// or that is not defined. It reads no source.
func (r *Resolver) Value(name string) (Value, bool) {
	position, defined := r.positions[name]
	if !defined {
		return Value{}, false
	}
	state := r.secrets[position]
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.done || state.failed != nil {
		return Value{}, false
	}
	return state.sealed, true
}

// Resolve resolves the named secrets: those that the running command
// needs at this time (SCT-012, SCT-013). A secret that an earlier call
// resolved, or failed to resolve, is not read again, and no source of a
// secret that is not named is touched: no command runs, no file is read
// and no variable is examined for it (SCT-011).
//
// Commands run one at a time, in the order of the secrets in the
// configuration; variables and files are read at the same time. Secrets
// with identical sources share one read. Each value is added to the set
// of known values before Value returns it.
//
// The report holds every failure of the call. A failure is final for the
// invocation, and a later call that names the secret reports it again.
// The error is an *UndefinedError for a name that the configuration does
// not define, in which case nothing was read for the call, and the error
// of ctx when ctx ended before every named secret was resolved. A command
// that was running when ctx was cancelled is ended with the processes
// that it started, and its secret counts as not resolved: a later call
// reads the source again. When the deadline of ctx ended a command, the
// secret has failed with secret.command_timeout, and the cause of the
// deadline, where ctx carries one, names the limit in the message.
func (r *Resolver) Resolve(ctx context.Context, names ...string) (Report, error) {
	var needed []int
	for _, name := range names {
		position, defined := r.positions[name]
		if !defined {
			return Report{}, &UndefinedError{Name: name}
		}
		needed = append(needed, position)
	}
	slices.Sort(needed)
	needed = slices.Compact(needed)

	// The secrets of each read, and the reads in the order of their
	// first secret.
	users := map[*reading][]*resolution{}
	var commands, others []*reading
	for _, position := range needed {
		state := r.secrets[position]
		if _, seen := users[state.origin]; !seen {
			if state.definition.Kind == SourceCommand {
				commands = append(commands, state.origin)
			} else {
				others = append(others, state.origin)
			}
		}
		users[state.origin] = append(users[state.origin], state)
	}

	c := &call{resolver: r, users: users}
	var readers sync.WaitGroup
	slots := make(chan struct{}, maxReaders)
	for _, origin := range others {
		readers.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
				c.resolve(ctx, origin)
			case <-ctx.Done():
			}
		})
	}
	for _, origin := range commands {
		c.resolve(ctx, origin)
	}
	readers.Wait()

	for _, position := range needed {
		state := r.secrets[position]
		state.mu.Lock()
		done := state.done
		state.mu.Unlock()
		if !done {
			// Only the end of ctx leaves a named secret unresolved.
			return c.report(needed), ctx.Err()
		}
	}
	return c.report(needed), nil
}

// call is one call of Resolve.
type call struct {
	resolver *Resolver
	// users holds the secrets of the call for each read.
	users map[*reading][]*resolution

	// mu guards unfiltered.
	mu sync.Mutex
	// unfiltered holds the places of the secrets for which this call
	// owes the warning of SCT-028.
	unfiltered []int
}

// resolve reads one source, unless an earlier call read it, and gives
// each secret of the call that uses it its value or its fault. It does
// nothing when ctx ends before the read is complete.
func (c *call) resolve(ctx context.Context, origin *reading) {
	r := c.resolver
	select {
	case origin.turn <- struct{}{}:
	case <-ctx.Done():
		return
	}
	if !origin.done {
		content, failed, err := r.read(ctx, origin.first)
		if err != nil {
			<-origin.turn
			return
		}
		origin.content, origin.failed, origin.done = content, failed, true
	}
	content, failed := origin.content, origin.failed
	<-origin.turn

	for _, state := range c.users[origin] {
		state.mu.Lock()
		if !state.done {
			state.failed = failed
			if failed == nil {
				var value []byte
				value, state.failed = process(state.definition, content)
				if state.failed == nil {
					state.sealed = New(value)
					if r.options.Known.Add(state.definition.Name, state.sealed) {
						c.mu.Lock()
						c.unfiltered = append(c.unfiltered, r.positions[state.definition.Name])
						c.mu.Unlock()
					}
				}
			}
			state.done = true
		}
		state.mu.Unlock()
	}
}

// read reads the source of a definition. The error is that of ctx, for a
// read that did not take place or that the cancellation of ctx ended.
func (r *Resolver) read(ctx context.Context, definition Definition) ([]byte, *fault, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	switch definition.Kind {
	case SourceCommand:
		select {
		case r.oneCommand <- struct{}{}:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		defer func() { <-r.oneCommand }()
		return r.runCommand(ctx, definition)
	case SourceEnvironment:
		content, failed := r.readVariable(definition)
		return content, failed, nil
	case SourceFile:
		content, failed := r.readFile(definition)
		return content, failed, nil
	}
	return nil, &fault{
		code:   exit.SecretSourceInvalid,
		reason: "its definition names no source",
		cause:  "a secret names exactly one source: command, environment or file",
		next:   []exit.Action{{Action: "correct the definition of the secret"}},
	}, nil
}

// report returns the failures and the warnings of a call for the secrets
// at the given places, which are in ascending order.
func (c *call) report(needed []int) Report {
	r := c.resolver
	var report Report
	// shared holds the failure of each read that failed, so that the
	// secrets that share the read share the failure.
	shared := map[*fault]int{}
	for _, position := range needed {
		state := r.secrets[position]
		state.mu.Lock()
		done, failed := state.done, state.failed
		state.mu.Unlock()
		if !done || failed == nil {
			continue
		}
		name := state.definition.Name
		if index, reported := shared[failed]; reported {
			report.Failures[index].Secrets = append(report.Failures[index].Secrets, name)
			continue
		}
		shared[failed] = len(report.Failures)
		report.Failures = append(report.Failures, Failure{Secrets: []string{name}})
	}
	for failed, index := range shared {
		report.Failures[index].Err = failed.failure(report.Failures[index].Secrets)
	}
	slices.Sort(c.unfiltered)
	for _, position := range c.unfiltered {
		report.Unfiltered = append(report.Unfiltered, r.secrets[position].definition.Name)
	}
	return report
}
