package hook

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/subprocess"
)

// Options holds what a Runner needs of one invocation.
type Options struct {
	// Directory is the folder that contains the configuration file, as
	// an absolute path. It is the working directory of every entry
	// (HKS-005).
	Directory string
	// Lookup returns the value of an environment variable of the
	// starshift process and whether it is set, as os.LookupEnv does, and
	// Environ returns the environment of the starshift process as
	// os.Environ does. The package reads the environment through them
	// only, when an entry starts, and takes from it only what HKS-006
	// permits. A nil Lookup sets no variable.
	Lookup  func(name string) (value string, set bool)
	Environ func() []string
	// Definitions holds the definitions of the secrets of the effective
	// configuration, as secret.Definitions returns them. A variable that
	// one of them names as its source reaches no entry from the
	// environment of starshift (HKS-006).
	Definitions []secret.Definition
	// Secret returns the value of a resolved secret by its name, and
	// false for a secret that has no value, as the method Value of a
	// secret.Resolver does. An entry receives the secrets of its list
	// secrets and no others (HKS-008). The package resolves nothing.
	Secret func(name string) (value secret.Value, resolved bool)
	// Emit receives the events of the entries: the start and the end of
	// each entry and every line that it writes (HKS-022). The events of
	// one Runner arrive one at a time and in their order. A nil Emit
	// receives nothing.
	Emit func(output.Event)
	// Filter returns the writer that stands before the lines of one
	// entry: the Runner writes the output of the entry to it as the
	// bytes arrive, closes it at the end of the output, and makes the
	// lines from what it passes on to out. The caller places the filter
	// for known secret values here, with the set of the invocation
	// (HKS-023):
	//
	//	func(out io.Writer) io.WriteCloser { return secret.NewFilter(out, known) }
	//
	// STARSHIFT_ERROR_MESSAGE passes through such a writer as well. A nil
	// Filter leaves the output as the entry wrote it.
	Filter func(out io.Writer) io.WriteCloser
	// Now is the clock of the operator machine. A nil Now is time.Now.
	Now func() time.Time
}

// Runner runs the hook entries of one invocation on the operator
// machine. It runs one entry at a time: its methods are not called at the
// same time.
type Runner struct {
	options Options
	// sources holds the variables that a defined secret names as its
	// source environment.
	sources map[string]bool
	// killDelay is the time between the two signals that end an entry.
	killDelay time.Duration
	// after returns a channel that receives when a timeout has passed,
	// and the function that releases it.
	after func(timeout time.Duration) (expired <-chan time.Time, stop func())
}

// New returns the runner of an invocation. It reads nothing and starts
// nothing.
func New(options Options) *Runner {
	r := &Runner{options: options, sources: map[string]bool{}, killDelay: killDelay, after: after}
	for _, definition := range options.Definitions {
		if definition.Kind == secret.SourceEnvironment {
			r.sources[definition.Source] = true
		}
	}
	return r
}

// after starts the timer of a timeout.
func after(timeout time.Duration) (<-chan time.Time, func()) {
	timer := time.NewTimer(timeout)
	return timer.C, func() { timer.Stop() }
}

// KillDelay returns the time between the two signals that end an entry
// (HKS-014). A time limit that covers the termination of an entry ends
// the context of the entry that much earlier (HKS-013).
func KillDelay() time.Duration { return killDelay }

// reason is why the run of an entry was ended.
type reason int

const (
	// byItself: the entry was not ended.
	byItself reason = iota
	// byTimeout: the timeout of the entry has passed.
	byTimeout
	// byContext: the context of the caller has ended.
	byContext
)

// RunPoint runs the entries of one hook point on the operator machine, as
// Each runs them: every entry through RunEntry.
//
// variables holds what the command knows at this hook point, and place
// is the place of the events. The result holds one Result for each entry.
func (r *Runner) RunPoint(ctx context.Context, point Point, entries []Entry, variables Variables, place output.Place) PointResult {
	return r.Each(ctx, point, entries, place, func(entry Entry) Result {
		return r.RunEntry(ctx, point, entry, variables, place)
	})
}

// Each passes the entries of one hook point to run, one after another in
// the order of the list; no two entries run at the same time (HKS-005).
// An entry that does not succeed stops the hook point: the entries after
// it do not run and have StatusNotRun (HKS-011). The same holds for the
// entries that have not started when ctx ends or when the invocation
// ends at once. The end of an entry that did not run is reported as that
// of every other entry (HKS-016). A hook point without entries does
// nothing and emits nothing (HKS-001).
func (r *Runner) Each(ctx context.Context, point Point, entries []Entry, place output.Place, run func(Entry) Result) PointResult {
	result := PointResult{Point: point, Entries: make([]Result, 0, len(entries))}
	stopped := false
	for _, entry := range entries {
		if stopped || ctx.Err() != nil {
			result.Entries = append(result.Entries, r.NotRun(point, entry, place))
			continue
		}
		one := run(entry)
		result.Entries = append(result.Entries, one)
		switch one.Status {
		case StatusSucceeded, StatusSkipped, StatusAlreadyCompleted:
		default:
			stopped = true
		}
	}
	return result
}

// AlreadyCompleted reports an entry that does not run because it is
// recorded as completed for the release, and returns its result
// (HKS-015).
func (r *Runner) AlreadyCompleted(point Point, entry Entry, place output.Place) Result {
	r.emit(output.HookFinished{Place: place, Point: string(point), Entry: entry.ID, State: output.StateDone, Status: output.HookAlreadyCompleted})
	return Result{Point: point, Entry: entry.ID, In: entry.In, Status: StatusAlreadyCompleted, Timeout: entry.Timeout}
}

// NotRun reports an entry that did not run, and returns its result.
func (r *Runner) NotRun(point Point, entry Entry, place output.Place) Result {
	r.emit(output.HookFinished{Place: place, Point: string(point), Entry: entry.ID, State: output.StateFailed, Status: output.HookNotRun})
	return Result{Point: point, Entry: entry.ID, In: entry.In, Status: StatusNotRun, Timeout: entry.Timeout}
}

// Refuse reports an entry that cannot run, and returns its result: the
// entry has StatusFailed with the cause. A command calls it for an entry
// whose secrets could not be resolved (HKS-013). The cause holds no value
// of a secret.
func (r *Runner) Refuse(point Point, entry Entry, cause string, place output.Place) Result {
	r.emit(output.HookFinished{Place: place, Point: string(point), Entry: entry.ID, State: output.StateFailed, Status: output.HookFailed})
	return Result{Point: point, Entry: entry.ID, In: entry.In, Status: StatusFailed, Timeout: entry.Timeout, Started: r.now(), Cause: cause}
}

// RunEntry runs one entry with in: local on the operator machine and
// returns its result (HKS-005). It returns when the entry has ended and
// every line of its output was handed on.
//
// The entry has ended when its shell has ended and every process that
// holds its output has closed it. A process that the entry left behind
// and that does not hold its output keeps running and is not signalled.
// When the timeout of the entry passes before that, the whole process
// group of the entry is ended as HKS-014 states, and the entry has
// StatusTimedOut (HKS-009). When ctx ends, the group is ended in the same
// way. The entry then has StatusCancelled where the work of the
// invocation ended, by a signal or at the limit of the option --timeout,
// which stops the work as a signal does (stop.Reason), and after any
// other cancellation. It has StatusTimedOut after another deadline of
// ctx, whose cause names the limit. An entry that has not started when
// ctx has ended does not run and has StatusNotRun.
//
// The entry is a child process of the invocation of ctx: when the
// invocation ends at once, on a second signal, its whole process group is
// killed without the kill delay, and no further entry starts (HKS-014,
// CLI-033). An entry whose shell a signal ended when ctx had ended has
// the status of the end of ctx, whoever sent the signal.
//
// An entry does not run, and has StatusFailed with a cause, when it has
// no timeout, when it does not run on the operator machine, and when a
// secret of its list has no value or cannot be an environment variable
// (HKS-008). No error of the package and no Result holds the value of a
// secret or a part of what an entry wrote.
func (r *Runner) RunEntry(ctx context.Context, point Point, entry Entry, variables Variables, place output.Place) Result {
	if ctx.Err() != nil {
		return r.NotRun(point, entry, place)
	}
	result := Result{Point: point, Entry: entry.ID, In: entry.In, Timeout: entry.Timeout, Started: r.now()}
	finish := func(status Status) Result {
		result.Status = status
		result.Duration = max(r.now().Sub(result.Started), 0)
		// The statuses that an entry can end with have the same words in
		// the event of its end (HKS-016, HKS-022).
		finished := output.HookFinished{Place: place, Point: string(point), Entry: entry.ID, State: output.StateFailed, Status: output.HookStatus(status)}
		if status == StatusSucceeded {
			finished.State = output.StateDone
		}
		if status == StatusSucceeded || status == StatusFailed {
			finished.Exited, finished.ExitCode = result.Exited, result.ExitStatus
		}
		r.emit(finished)
		return result
	}
	refuse := func(cause string) Result {
		result.Cause = cause
		return finish(StatusFailed)
	}

	switch {
	case entry.In != InLocal:
		return refuse("the entry has in: " + entry.In + " and does not run on the operator machine")
	case entry.Timeout <= 0:
		return refuse("the entry has no timeout, and no entry runs without one")
	}
	environment, cause := r.environment(point, entry, variables, result.Started)
	if cause != "" {
		return refuse(cause)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return refuse("the output of the entry could not be taken: " + err.Error())
	}

	// One pipe carries the standard output and the standard error, so
	// that the lines of both arrive in the order in which the entry
	// wrote them.
	cmd := command(context.WithoutCancel(ctx), entry.Run, r.options.Directory, environment)
	cmd.Stdout, cmd.Stderr = writer, writer
	r.emit(output.HookStarted{Place: place, Point: string(point), Entry: entry.ID, In: entry.In})
	expired, release := r.after(entry.Timeout)
	defer release()
	group, err := subprocess.Start(ctx, cmd)
	// The entry holds its own end of the pipe.
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		if errors.Is(err, stop.ErrEnded) {
			// The invocation has ended at once: nothing is started.
			return finish(StatusNotRun)
		}
		// The message of the operating system names the shell or the
		// working directory and nothing of the entry.
		return refuse("the entry could not be started: " + err.Error())
	}
	defer group.Leave()

	sink := output.NewLines(func(line string) {
		r.emit(output.HookOutput{Place: place, Point: string(point), Entry: entry.ID, Line: line})
	})
	relayed := make(chan struct{})
	go func() {
		defer close(relayed)
		if r.options.Filter == nil {
			relay(reader, sink)
		} else {
			filter := r.options.Filter(sink)
			relay(reader, filter)
			_ = filter.Close()
		}
		sink.Flush()
	}()

	// The output is complete first, as for every command whose output is
	// read: then the shell is waited for.
	ended := await(ctx, relayed, expired)
	if ended == byItself {
		ended = await(ctx, group.Done(), expired)
	}
	if ended != byItself {
		_ = group.End(r.killDelay)
		// A process that left the group can hold the output for ever.
		interrupt(reader)
	}
	<-relayed
	_ = reader.Close()
	result.Exited, result.ExitStatus, result.Signal, err = ending(group.Wait())

	switch {
	case ended == byTimeout:
		return finish(StatusTimedOut)
	case ended == byContext, result.Signal != 0 && ctx.Err() != nil:
		// The second case is an entry whose shell a signal ended after
		// ctx had ended and before the Runner ended the entry itself: the
		// end at once of the invocation kills an entry in this way.
		var status Status
		status, result.Limit = endedWith(ctx)
		return finish(status)
	case err != nil:
		return refuse("the end of the entry could not be observed: " + err.Error())
	case result.Exited && result.ExitStatus == 0:
		return finish(StatusSucceeded)
	}
	return finish(StatusFailed)
}

// await waits until done is closed and returns byItself, or returns
// earlier with the reason for which the entry is to be ended. An entry
// that is done at the same moment is done.
func await(ctx context.Context, done <-chan struct{}, expired <-chan time.Time) reason {
	ended := byItself
	select {
	case <-done:
		return byItself
	case <-expired:
		ended = byTimeout
	case <-ctx.Done():
		ended = byContext
	}
	select {
	case <-done:
		return byItself
	default:
		return ended
	}
}

// endedWith returns the status of an entry that was ended because ctx
// ended, and the limit that ended it. The entry is cancelled where the
// work of the invocation ended, by a signal or at the limit of the option
// --timeout, which stops the work as a first signal does (CLI-009), and
// after any other cancellation. It is timed out at another deadline of
// ctx, such as the limit of the hook points on-failure and finally
// (HKS-013); the cause of the deadline names the limit.
func endedWith(ctx context.Context) (status Status, limit string) {
	if _, stopped := stop.Reason(ctx); stopped || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return StatusCancelled, ""
	}
	limit = "a time limit of the operation"
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) {
		limit = cause.Error()
	}
	return StatusTimedOut, limit
}

// ending returns how the shell of an entry ended, from the result of the
// wait for it: with an exit status, or by a signal. The error is one of
// a wait that failed for another reason.
func ending(waited error) (exited bool, status int, signal syscall.Signal, err error) {
	var ended *exec.ExitError
	switch {
	case waited == nil:
		return true, 0, 0, nil
	case !errors.As(waited, &ended):
		return false, 0, 0, waited
	}
	if state, ok := ended.Sys().(syscall.WaitStatus); ok && state.Signaled() {
		return false, 0, state.Signal(), nil
	}
	return true, ended.ExitCode(), 0, nil
}

// emit hands an event to the caller.
func (r *Runner) emit(event output.Event) {
	if r.options.Emit != nil {
		r.options.Emit(event)
	}
}

// now returns the time of the clock of the caller.
func (r *Runner) now() time.Time {
	if r.options.Now != nil {
		return r.options.Now()
	}
	return time.Now()
}

// redact returns a text as the writer of the caller passes it on: without
// the known secret values, where the caller placed the filter (HKS-023).
func (r *Runner) redact(text string) string {
	if r.options.Filter == nil || text == "" {
		return text
	}
	var passed bytes.Buffer
	filter := r.options.Filter(&passed)
	if _, err := io.WriteString(filter, text); err != nil {
		return ""
	}
	if err := filter.Close(); err != nil {
		return ""
	}
	return passed.String()
}
