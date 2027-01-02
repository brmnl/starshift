// Package localdocker starts the docker program on the operator machine,
// the machine on which starshift runs. It is the one package of the
// product that does so (CONTRIBUTING.md, "Rules specific to this
// project", rule 3). Docker Engine on a server is reached through
// internal/engine, and nothing in this package reaches a server.
//
// The program is looked up by its name in the absolute entries of the
// search path (docs/spec/16-security.md, SEC-014). It is started with an
// argument list and never through a shell (SEC-015), with an environment
// of its own, as a child process of the invocation (internal/stop), with
// a time limit for every start and a limit on the output that is kept.
//
// The package offers the queries of the command doctor
// (docs/spec/14-operations.md, OPR-024): Info reads the version of the
// program and of its Buildx plugin, whether the Docker Engine answers and
// which image store it uses, and Builders reads the builders of Buildx
// with their drivers and platforms. Every query only reads: none pulls,
// builds, creates or removes anything. Queries returns every argument
// list that the package can start.
package localdocker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/brmnl/starshift/internal/stop"
)

// Program is the name under which the docker program is looked up.
const Program = "docker"

const (
	// DefaultTimeout limits the time that one query has for its answer.
	DefaultTimeout = 30 * time.Second
	// outputLimit is the number of bytes kept of the standard output of a
	// query. A query that writes more has no result.
	outputLimit = 1 << 20
	// messageLimit is the number of bytes kept of the standard error of a
	// query, of which the first line is shown.
	messageLimit = 4096
	// waitDelay limits the wait for the output of a process that was
	// stopped at its deadline.
	waitDelay = time.Second
	// shownLimit is the number of bytes shown of a text of the program.
	shownLimit = 200
)

// The names of the environment variables that the package reads.
const (
	variablePath = "PATH"
	variableHome = "HOME"
)

// passed returns the names of the variables of the environment of
// starshift that the docker program receives besides PATH: the home
// directory, in which the program and Buildx keep their configuration,
// and the variables by which the operator selects that configuration,
// the Docker Engine and the builder. With them the program answers as it
// answers the operator, and the builder that Buildx selects by default
// is the one that a build of the operator uses
// (docs/spec/03-build-and-images.md, IMG-016).
func passed() []string {
	return []string{
		variableHome,
		"DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_HOST",
		"DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_API_VERSION",
		"BUILDX_BUILDER", "BUILDX_CONFIG",
	}
}

// Environment holds the variables of the environment of starshift that
// the package reads: the search path, and the variables that the docker
// program receives.
type Environment struct {
	// path is the value of PATH.
	path string
	// variables holds the variables of passed that have a value, each in
	// the form "name=value".
	variables []string
}

// NewEnvironment reads the variables of the package through getenv,
// which returns the empty string for a variable that is not set.
func NewEnvironment(getenv func(name string) string) Environment {
	env := Environment{path: getenv(variablePath)}
	for _, name := range passed() {
		if value := getenv(name); value != "" {
			env.variables = append(env.variables, name+"="+value)
		}
	}
	return env
}

// searchPath returns the entries of PATH in which programs are looked up:
// the absolute ones, in their order. Relative and empty entries name the
// current directory or a folder below it and are left out.
func (e Environment) searchPath() []string {
	var entries []string
	for _, entry := range filepath.SplitList(e.path) {
		if filepath.IsAbs(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}

// process returns the complete environment of a docker process: PATH
// with its absolute entries, so that the program and what it starts find
// no program through the current directory, and the variables of passed
// that have a value. No other variable of the environment of starshift
// reaches the program. The result is never nil: a nil environment would
// make the process inherit the environment of starshift.
func (e Environment) process() []string {
	variables := make([]string, 0, len(e.variables)+1)
	if path := strings.Join(e.searchPath(), string(os.PathListSeparator)); path != "" {
		variables = append(variables, variablePath+"="+path)
	}
	return append(variables, e.variables...)
}

// ErrNotFound reports that no absolute entry of the search path holds
// the docker program.
var ErrNotFound = errors.New("the program docker was not found in an absolute entry of PATH")

// QueryError reports a query whose answer could not be obtained: the
// program did not start, did not answer in time, or printed what the
// package does not understand.
type QueryError struct {
	// Query is the command line of the query, such as "docker info
	// --format {{json .}}".
	Query string
	// Reason states why there is no answer, in a form that is safe to
	// show.
	Reason string
}

// Error states the query and the reason.
func (e *QueryError) Error() string {
	return e.Query + ": " + e.Reason
}

// Recorder receives each start of the docker program and its end, so
// that the invocation records every command that it ran in its operation
// log (docs/spec/15-cli-and-output.md, CLI-035). It receives the
// argument list alone: never the environment and never the standard
// input, which carry the values of build secrets and the credential of
// the local registry. A Recorder is called from the goroutine that
// called the method of the Client.
type Recorder interface {
	// Started is called before the program starts, with the program name
	// and its arguments.
	Started(command []string)
	// Ended is called once the program has ended, or could not be
	// started, with the same command, how it ended in words and the
	// time since it was started.
	Ended(command []string, outcome string, spent time.Duration)
}

// Client starts the docker program of the operator machine.
type Client struct {
	env     Environment
	timeout time.Duration
	// recorder receives every start and end, or is nil.
	recorder Recorder
}

// Recording returns a copy of the Client that hands every start of the
// program and its end to the recorder.
func (c *Client) Recording(recorder Recorder) *Client {
	copied := *c
	copied.recorder = recorder
	return &copied
}

// New returns a Client that looks the program up in the search path of
// env and gives every query the time timeout. A timeout of zero or less
// stands for DefaultTimeout.
func New(env Environment, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{env: env, timeout: timeout}
}

// Path looks the docker program up in the absolute entries of the search
// path and returns its absolute path. It starts nothing.
func (c *Client) Path() (string, bool) {
	return lookPath(c.env.searchPath(), Program)
}

// Queries returns the argument list of every query that the package can
// start, without the program. Each is a constant: no value of the
// configuration, of the command line or of the environment is part of an
// argument.
func Queries() [][]string {
	return [][]string{infoQuery(), buildersQuery()}
}

// lookPath returns the path of the first executable regular file with the
// given name in the directories. The directories are absolute, so the
// result never depends on the current directory.
func lookPath(directories []string, name string) (string, bool) {
	for _, directory := range directories {
		candidate := filepath.Join(directory, name)
		info, err := os.Stat(candidate)
		if err != nil {
			// An entry of the search path that does not hold the program,
			// or that cannot be read, is passed over as a shell does.
			continue
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, true
		}
	}
	return "", false
}

// command prepares one start of the docker program: the program by the
// absolute path that the lookup found, an argument list and the
// environment of Environment.process. No shell takes part. The caller
// gives ctx its deadline. The error is ErrNotFound.
func (c *Client) command(ctx context.Context, arguments []string) (*exec.Cmd, error) {
	program, found := lookPath(c.env.searchPath(), Program)
	if !found {
		return nil, ErrNotFound
	}
	cmd := exec.CommandContext(ctx, program, arguments...) //nolint:gosec // The program is the one found through the absolute entries of the search path, and the arguments are a constant argument list of this package.
	cmd.Env = c.env.process()
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

// answer is what a query printed and how the program ended.
type answer struct {
	// query is the command line of the query, for a QueryError.
	query string
	// stdout holds the standard output, and message the first line of the
	// standard error, in a form that is safe to show.
	stdout  string
	message string
	// failed states that the program ended with another exit status than
	// zero.
	failed bool
}

// misunderstood returns the error of an answer that the package does not
// understand.
func (a answer) misunderstood() error {
	return &QueryError{Query: a.query, Reason: "the output was not understood: it begins with " + shown(a.stdout)}
}

// invocation is one start of the docker program.
type invocation struct {
	// arguments is the argument list, without the program.
	arguments []string
	// stdin is the standard input of the program, or nil for none.
	stdin io.Reader
	// replaced holds variables in the form "name=value" that take the
	// place of the variables of the same name in the environment of the
	// program, or are added to it.
	replaced []string
	// timeout is the time limit of the start. Zero means the timeout of
	// the Client.
	timeout time.Duration
	// shown is the command line that an error names, where the arguments
	// are not to be shown. Empty means the program and the arguments.
	shown string
	// output receives the standard output and the standard error as they
	// are produced, in place of the buffer of the answer; the first line
	// of the standard error is still kept for a failure.
	output io.Writer
}

// query runs the docker program with the arguments and returns what it
// printed. A program that ends with another exit status than zero is no
// error: the answer states it.
//
// The error is ErrNotFound for a program that the search path does not
// hold, a QueryError for a program that did not start, gave no answer in
// time, was ended by a signal or printed more than the limit, the error
// stop.ErrEnded after the invocation has ended at once, and an error
// that wraps the cause of ctx when the caller ended the query.
func (c *Client) query(ctx context.Context, arguments []string) (answer, error) {
	return c.run(ctx, invocation{arguments: arguments})
}

// run starts the docker program as the invocation states and returns
// what it printed. Its errors are those of query.
func (c *Client) run(ctx context.Context, in invocation) (answer, error) {
	a := answer{query: in.shown}
	if a.query == "" {
		a.query = Program + " " + strings.Join(in.arguments, " ")
	}
	timeout := in.timeout
	if timeout <= 0 {
		timeout = c.timeout
	}
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := c.command(limited, in.arguments)
	if err != nil {
		return a, err
	}
	cmd.Env = replace(cmd.Env, in.replaced)
	if in.stdin != nil {
		cmd.Stdin = in.stdin
	}
	stdout, stderr := &limitedBuffer{limit: outputLimit}, &limitedBuffer{limit: messageLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// A program whose output is shown as it is produced, such as a build,
	// writes its progress to standard error and its failure last: the end
	// of standard error is kept for the message.
	tail := &tailBuffer{limit: messageLimit}
	if in.output != nil {
		cmd.Stdout, cmd.Stderr = in.output, io.MultiWriter(in.output, tail)
	}
	record := c.record(append([]string{Program}, in.arguments...))
	forget, err := stop.Start(limited, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	switch {
	case errors.Is(err, stop.ErrEnded):
		record("not started: the invocation has ended")
		return a, err
	case err != nil:
		reason := "the program could not be started: " + shown(err.Error())
		record("not started: " + reason)
		return a, &QueryError{Query: a.query, Reason: reason}
	}
	defer forget()
	err = cmd.Wait()
	a.stdout, a.message = stdout.String(), firstLine(stderr.String())
	if in.output != nil {
		a.message = failureLine(string(tail.data))
	}
	record(outcome(cmd.ProcessState, ctx.Err() != nil, limited.Err() != nil, timeout, a.message))
	var status *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return a, fmt.Errorf("%s: %w", a.query, context.Cause(ctx))
	case limited.Err() != nil:
		return a, &QueryError{Query: a.query, Reason: fmt.Sprintf("no answer within %s", timeout)}
	case stdout.dropped:
		return a, &QueryError{Query: a.query, Reason: fmt.Sprintf("more than %d bytes of output", outputLimit)}
	case err == nil:
		return a, nil
	case errors.As(err, &status) && status.Exited():
		a.failed = true
		return a, nil
	default:
		return a, &QueryError{Query: a.query, Reason: "the program did not run to its end: " + shown(err.Error())}
	}
}

// record hands the start of a command to the recorder of the Client and
// returns the function that hands on its end. Without a recorder both do
// nothing.
func (c *Client) record(command []string) func(outcome string) {
	if c.recorder == nil {
		return func(string) {}
	}
	started := time.Now()
	c.recorder.Started(command)
	return func(outcome string) {
		c.recorder.Ended(command, outcome, time.Since(started))
	}
}

// outcome states in words how a program ended: its exit status or the
// signal that ended it, why it was ended, and the line of its standard
// error that a failure names.
func outcome(state *os.ProcessState, cancelled, expired bool, timeout time.Duration, message string) string {
	text := "ended"
	if state != nil {
		text = state.String()
	}
	switch {
	case cancelled:
		text += ", ended by the invocation"
	case expired:
		text += fmt.Sprintf(", no answer within %s", timeout)
	}
	if state != nil && state.ExitCode() != 0 && message != "" {
		text += ": " + message
	}
	return text
}

// replace returns the environment with the replaced variables in the
// place of those of the same name, and the others added.
func replace(environment, replaced []string) []string {
	if len(replaced) == 0 {
		return environment
	}
	names := map[string]bool{}
	for _, variable := range replaced {
		name, _, _ := strings.Cut(variable, "=")
		names[name] = true
	}
	result := make([]string, 0, len(environment)+len(replaced))
	for _, variable := range environment {
		if name, _, _ := strings.Cut(variable, "="); !names[name] {
			result = append(result, variable)
		}
	}
	return append(result, replaced...)
}

// failure returns the error of an answer of a program that ended with
// another exit status than zero, with the first line of its standard
// error.
func (a answer) failure() error {
	reason := "the program failed"
	if a.message != "" {
		reason += ": " + a.message
	}
	return &QueryError{Query: a.query, Reason: reason}
}

// tailBuffer keeps the last bytes written to it, up to its limit.
type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if extra := len(b.data) - b.limit; extra > 0 {
		b.data = append(b.data[:0], b.data[extra:]...)
	}
	return len(p), nil
}

// failureLine returns the line of the end of a standard error that states
// a failure, in a form that is safe to show: the last line that begins
// with "ERROR", as Buildx writes its failure (F-1108), or else the last
// line that is not empty.
func failureLine(text string) string {
	var failure, last string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		last = line
		if strings.HasPrefix(line, "ERROR") {
			failure = line
		}
	}
	if failure == "" {
		failure = last
	}
	return shownOrEmpty(failure)
}

// shownOrEmpty returns shown(text), or the empty text for an empty one.
func shownOrEmpty(text string) string {
	if text == "" {
		return ""
	}
	return shown(text)
}

// limitedBuffer keeps the first bytes written to it, up to its limit, and
// accepts and drops the rest.
type limitedBuffer struct {
	limit int
	data  []byte
	// dropped states that bytes were dropped.
	dropped bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.data)
	if room < len(p) {
		b.dropped = true
	}
	if room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return string(b.data)
}

// firstLine returns the first line of a text of the program that is not
// empty, in a form that is safe to show, or the empty string.
func firstLine(text string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			return shown(line)
		}
	}
	return ""
}

// shown returns free text of the program in a form that is safe to show:
// shortened, and quoted with every control character escaped.
func shown(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > shownLimit {
		text = strings.ToValidUTF8(text[:shownLimit], "") + "..."
	}
	return strconv.Quote(text)
}

// word returns a name or a version that the program stated in a form
// that is safe to show: shortened, without the surrounding space, and
// with every character that cannot be printed replaced.
func word(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > shownLimit {
		text = text[:shownLimit]
	}
	return strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(text, "?"))
}
