package output

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Header identifies an invocation. The first event of the operation log
// and the header of the final summary are written from it.
type Header struct {
	// ToolVersion is the version of starshift.
	ToolVersion string
	// Command is the command, such as "deploy" or "service restart".
	Command string
	// Arguments is the command line with secret values redacted. When
	// the command was reached through an alias, it is the expanded
	// command line, and Alias names the alias.
	Arguments []string
	Alias     string
	// Project and Environment are those of the loaded configuration.
	Project     string
	Environment string
	// Platform is the operating system and the processor architecture
	// of the program.
	Platform string
	// Operation is the operation identifier or, for a command that only
	// reads, an identifier of the invocation.
	Operation string
}

// RunSetup is what a Run is created from.
type RunSetup struct {
	Header Header
	// Settings is the presentation of the invocation.
	Settings Settings
	// Stdout receives the final summary. It is nil when the result is a
	// JSON document, which the command writes itself.
	Stdout io.Writer
	// Stderr receives progress, notices, warnings, errors and questions.
	Stderr io.Writer
	// Logs are the destinations of the operation log: the local log file
	// of the invocation and the file that --log-file names. The caller
	// opens them before and closes them after the Run. LogFile is the
	// path of the local log file, which the summary names.
	Logs    []LogSink
	LogFile string
	// Now is the clock of the operator machine. Started is the start of
	// the invocation; left zero, it is the time at which the Run is
	// created.
	Now     func() time.Time
	Started time.Time
	// Width returns the number of columns of the terminal of standard
	// error. It is asked only for live progress.
	Width func() int
}

// Final is what a command states when it ends.
type Final struct {
	// Class is the exit class that the process ends with.
	Class exit.Class
	// Outcome is the outcome of the command. Left empty, it is the
	// outcome that the class has without a further distinction.
	Outcome Outcome
	// StateAfter states what is being served after the command.
	StateAfter StateAfter
	// Next holds the next actions that the summary names, such as the
	// commands that settle a mixed state.
	Next []exit.Action
	// Write writes the result of the command to standard output, in place
	// of the final summary of a run that has a standard output. Nil means
	// that the command has no result of its own.
	Write func(Summary) error
	// Unwritten returns the error of a result or a summary that could not
	// be written to standard output. The run reports it, and a command that
	// had succeeded ends with its class. Nil means that such a failure
	// changes nothing.
	Unwritten func(cause error) *exit.StructuredError
}

// Run presents one invocation that works: it takes the events of the
// command, shows them on standard error as live progress or as plain
// lines, records them in the operation log as they occur, and writes the
// final summary to standard output.
//
// A command creates one Run, gives it every event with Emit, calls Tick
// about once a second while it works, and ends with Finish. All methods
// are safe for use by several goroutines. No write error of a stream
// stops the command: Finish returns what failed.
type Run struct {
	mu sync.Mutex

	header   Header
	settings Settings
	stdout   io.Writer
	stderr   io.Writer
	now      func() time.Time
	width    func() int
	started  time.Time
	logFile  string
	log      *operationLog

	// live states that progress is redrawn in place.
	live bool
	// suspended states that a question is open: nothing is redrawn.
	suspended bool
	finished  bool
	// region holds the lines that are drawn below the ordinary lines.
	region []string

	release  string
	version  string
	servers  []string
	services []string
	phases   []*phaseState
	rows     map[string]*serverState
	work     []*workItem
	stateful []StatefulResult
	warnings []WarningEntry
	failures []*exit.StructuredError

	stdoutErr error
	stderrErr error
}

// phaseState is what the run knows about a phase.
type phaseState struct {
	name    Phase
	running bool
	state   State
	started time.Time
	spent   time.Duration
}

// serverState is what the run knows about a server.
type serverState struct {
	name     string
	started  time.Time
	running  bool
	finished bool
	batch    int
	batches  int
	result   ServerFinished
	spent    time.Duration
	services []ServiceResult
}

// workKind is the kind of a piece of work in progress.
type workKind int

const (
	workStep workKind = iota
	workHook
	workService
)

// workItem is a step, a hook entry or a service that is being worked on.
type workItem struct {
	kind    workKind
	place   Place
	name    string
	started time.Time
	// reported is the time of the last line about the item.
	reported time.Time
	waits    string
	limit    time.Duration
	detail   string
	// last holds the last lines that a hook entry wrote.
	last []string
}

// NewRun returns the presentation of an invocation and writes the first
// event of the operation log.
func NewRun(setup RunSetup) *Run {
	return newRun(setup, defaultLogLimits())
}

// newRun returns a run whose operation log has the given size limits.
func newRun(setup RunSetup, limits logLimits) *Run {
	now := setup.Now
	if now == nil {
		now = time.Now
	}
	started := setup.Started
	if started.IsZero() {
		started = now()
	}
	r := &Run{
		header:   setup.Header,
		settings: setup.Settings,
		stdout:   setup.Stdout,
		stderr:   setup.Stderr,
		now:      now,
		width:    setup.Width,
		started:  started,
		logFile:  setup.LogFile,
		log:      newOperationLog(setup.Logs, limits),
		live:     setup.Settings.Progress == LiveProgress,
		rows:     map[string]*serverState{},
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logHeader(now())
	r.showRaised(now())
	return r
}

// Emit takes an event of the command: it is shown as the settings state
// and recorded in the operation log. After Finish, an event has no
// effect.
func (r *Run) Emit(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return
	}
	at := r.now()
	// The event is taken first, so that a step that ends now writes its
	// end and no line that says that it is waited for.
	lines := r.apply(e, at)
	r.show(append(r.beats(at), lines...), at)
	r.showRaised(at)
}

// EmitLast takes the event that ends the invocation at once: a second
// signal, or the limit of the orderly stop. Its line, and no other, is
// written to w, because standard error is shut for the command by then,
// and the event is recorded in the operation log. After Finish the line is
// written as well: the process ends at once all the same.
func (r *Run) EmitLast(e Event, w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stderr := r.stderr
	r.stderr = w
	defer func() { r.stderr = stderr }()
	at := r.now()
	if !r.finished {
		r.show(r.apply(e, at), at)
		return
	}
	switch e := e.(type) {
	case SignalReceived:
		r.show([]line{{always: true, after: signalText(e, r.header.Operation, true)}}, at)
	case StopLimitReached:
		r.show([]line{{always: true, after: stopLimitText(e, r.header.Operation, true)}}, at)
	}
}

// Tick lets the time pass: live progress is redrawn with the elapsed
// times, and with plain line output every step that has written no line
// for 30s writes one. A command calls it about once a second while it
// works.
func (r *Run) Tick() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return
	}
	at := r.now()
	r.show(r.beats(at), at)
}

// Confirm asks for a confirmation through the streams of the run, as
// AskContext states, and records it with its answer. While the question
// is open, nothing is redrawn, and the run is not blocked for events. The
// command proceeds exactly when the error is nil. An error is a
// structured error with exit class 4, or, for a question that the end of
// ctx ended before it was answered, an error that wraps the cause of
// ctx: nothing was confirmed then.
func (r *Run) Confirm(ctx context.Context, c Confirmation, stdin io.Reader) (Answer, error) {
	r.mu.Lock()
	r.suspended = true
	r.show(nil, r.now())
	stderr := r.stderr
	r.mu.Unlock()
	if stderr == nil {
		stderr = io.Discard
	}

	answer, err := AskContext(ctx, c, r.settings.Interactive, stdin, stderr)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.suspended = false
	if answer.Confirms() && err != nil {
		// Standard error could not be written. That stops no command:
		// Finish returns the error.
		if r.stderrErr == nil {
			r.stderrErr = err
		}
		err = nil
	}
	if r.finished {
		return answer, err
	}
	at := r.now()
	r.show(r.apply(Confirmed{Question: c.Question, Answer: answer}, at), at)
	r.showRaised(at)
	return answer, err
}

// Finish ends the presentation: it writes the result of the command, or
// the final summary, and then the last event of the operation log, which
// so holds the exit class that the command ends with. It returns the
// summary as it was written, or, after a failure that Unwritten turned into
// an error, as it is with this error. The error of Finish states what could
// not be written to standard output or standard error.
func (r *Run) Finish(f Final) (Summary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.now()
	summary := r.summary(f, at)
	if r.finished {
		return summary, errors.Join(r.stdoutErr, r.stderrErr)
	}
	r.finished = true
	r.show(nil, at)

	write := f.Write
	if write == nil && r.stdout != nil {
		write = func(s Summary) error {
			_, err := io.WriteString(r.stdout, s.Text(r.settings.Level, r.settings.StdoutColor))
			return err
		}
	}
	if write != nil {
		if err := write(summary); err != nil {
			r.stdoutErr = fmt.Errorf("write the result to standard output: %w", err)
			if f.Unwritten != nil {
				failure := f.Unwritten(err)
				r.show(r.apply(Errored{Err: failure}, at), at)
				if f.Class == exit.Success {
					f.Class, f.Outcome = failure.Class, ""
				}
				summary = r.summary(f, at)
			}
		}
	}

	level := levelInfo
	if f.Class != exit.Success {
		level = levelError
	}
	ev := r.logEvent(at, logOperationFinished, level, Place{}, "", "")
	r.log.finish(ev, logFinishedData{
		Outcome:    summary.Outcome,
		ExitClass:  f.Class,
		StateAfter: f.StateAfter,
		DurationMS: at.Sub(r.started).Milliseconds(),
	}, summary.Text(Verbose, false), "the command ended; the final summary does not fit into the log file")
	r.showRaised(at)
	return summary, errors.Join(r.stdoutErr, r.stderrErr)
}

// showRaised shows the warnings that the operation log raised. Showing
// one can raise another, when a destination of the log fails at that
// moment; each destination fails once, so the loop ends.
func (r *Run) showRaised(at time.Time) {
	for {
		raised := r.log.takeRaised()
		if len(raised) == 0 {
			return
		}
		var lines []line
		for _, w := range raised {
			lines = append(lines, r.warn(Warned{Code: w.code, Message: w.message}, at, !w.logged)...)
		}
		r.show(lines, at)
	}
}

// phase returns the state of a phase and adds the phase when it is new.
func (r *Run) phase(name Phase) *phaseState {
	for _, p := range r.phases {
		if p.name == name {
			return p
		}
	}
	p := &phaseState{name: name}
	r.phases = append(r.phases, p)
	return p
}

// server returns the state of a server and adds the server when it is
// not among the targets.
func (r *Run) server(name string) *serverState {
	if s, ok := r.rows[name]; ok {
		return s
	}
	s := &serverState{name: name}
	r.rows[name] = s
	r.servers = append(r.servers, name)
	return s
}

// find returns the position of a piece of work in progress, or -1.
func (r *Run) find(kind workKind, place Place, name string) int {
	for i, item := range r.work {
		if item.kind == kind && item.place == place && item.name == name {
			return i
		}
	}
	return -1
}

// begin adds a piece of work in progress. One that is in progress under
// the same name starts again.
func (r *Run) begin(item *workItem) {
	if i := r.find(item.kind, item.place, item.name); i >= 0 {
		r.work[i] = item
		return
	}
	r.work = append(r.work, item)
}

// end removes a piece of work in progress and returns the time spent on
// it. Work that was never started took no time.
func (r *Run) end(kind workKind, place Place, name string, at time.Time) time.Duration {
	i := r.find(kind, place, name)
	if i < 0 {
		return 0
	}
	spent := at.Sub(r.work[i].started)
	r.work = append(r.work[:i], r.work[i+1:]...)
	return spent
}

// finishedServers returns the number of servers with an outcome.
func (r *Run) finishedServers() int {
	n := 0
	for _, s := range r.rows {
		if s.finished {
			n++
		}
	}
	return n
}

// hookLabel returns how a hook entry is named in a line: its identifier
// when that names the hook point already, and the hook point with the
// name of the entry otherwise.
func hookLabel(point, entry string) string {
	if strings.HasPrefix(entry, point+"[") {
		return "hook " + entry
	}
	return "hook " + point + " " + entry
}
