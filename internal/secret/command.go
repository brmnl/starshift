package secret

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
)

// shell is the program that runs a secret command: SCT-004 names it by
// this path, and its one argument after "-c" is the command string.
const shell = "/bin/sh"

// killDelay is the time between the SIGTERM and the SIGKILL that end the
// process group of a secret command (SCT-004).
const killDelay = 5 * time.Second

// groupPoll is the interval at which the process group of a command that
// is being ended is looked at.
const groupPoll = 10 * time.Millisecond

// errCommandTimeout is the cause with which the run of a command ends
// when its own timeout has passed.
var errCommandTimeout = errors.New("the timeout of the secret command has passed")

// errOutputLimit is the cause with which the run of a command ends when
// it wrote more than the limit to its standard output.
var errOutputLimit = errors.New("the secret command wrote more than the limit")

// captured is what was read from the standard output of a command.
type captured struct {
	content []byte
	// over is true when the command wrote more than the limit.
	over bool
	err  error
}

// command returns a secret command that is ready to start: the shell with
// the command string as its one argument after "-c", unchanged, the given
// environment and nothing else of the environment of starshift, the
// folder of the configuration file as its working directory, and a new
// session, so that it has no terminal and leads a process group of its
// own (SCT-004). Its standard input and its standard error are the null
// device.
//
// The command is not ended through ctx by the package os/exec, which
// would signal the shell alone: runCommand ends the whole process group.
func command(ctx context.Context, text, directory string, environment []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shell, "-c", text) //nolint:gosec // A secret command is a declared command: its text is passed to the shell as the loaded configuration writes it (SCT-004, SEC-015).
	cmd.Env = environment
	cmd.Dir = directory
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// runCommand reads the source command (SCT-004): it runs the command
// string and returns what the command wrote to its standard output. The
// output is complete when every process that holds it has closed it, as
// for a command substitution of the shell.
//
// The run ends when the timeout of the command has passed, when ctx is
// done or when the command wrote more than 1 MiB. The process group then
// receives SIGTERM and, where it still exists after the kill delay,
// SIGKILL, and what was captured is discarded. A command that ended by
// itself is not signalled: a process that it left behind and that does
// not hold its standard output keeps running.
//
// The error is that of ctx when ctx was cancelled: the source then counts
// as not read. Every other outcome is final: the content, or a fault.
func (r *Resolver) runCommand(ctx context.Context, definition Definition) ([]byte, *fault, error) {
	timeout := definition.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	limited, cancel := context.WithTimeoutCause(ctx, timeout, errCommandTimeout)
	defer cancel()
	run, stop := context.WithCancelCause(limited)
	defer stop(nil)

	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, notStarted(definition, err), nil
	}
	cmd := command(context.WithoutCancel(ctx), definition.Source, r.options.Root, r.commandEnvironment(definition))
	cmd.Stdout = writer
	err = cmd.Start()
	// The command holds its own end of the pipe.
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return nil, notStarted(definition, err), nil
	}
	group := -cmd.Process.Pid

	output := make(chan captured, 1)
	go func() {
		result := readOutput(reader)
		if result.over {
			stop(errOutputLimit)
		}
		output <- result
	}()
	exited := make(chan error, 1)
	wait := func() { exited <- cmd.Wait() }

	var result captured
	var waitErr error
	ended, complete := false, false
	select {
	case result = <-output:
		complete = true
		go wait()
		select {
		case waitErr = <-exited:
		case <-run.Done():
			select {
			case waitErr = <-exited:
			default:
				ended = true
				// The shell closed its output and still runs.
				_ = syscall.Kill(group, syscall.SIGTERM)
				waitErr = r.endGroup(group, exited)
			}
		}
	case <-run.Done():
		ended = true
		// The shell is not waited for yet, so its process group cannot
		// be that of another process.
		_ = syscall.Kill(group, syscall.SIGTERM)
		go wait()
		waitErr = r.endGroup(group, exited)
	}
	// The reader ends at the end of the output or when the pipe is
	// closed.
	_ = reader.Close()
	if !complete {
		result = <-output
	}

	failed := commandFault(ctx, run, definition, timeout, result, ended, waitErr)
	switch {
	case failed != nil:
		clear(result.content)
		return nil, failed, nil
	case ended:
		// The cancellation of ctx ended the run.
		clear(result.content)
		return nil, nil, ctx.Err()
	}
	return result.content, nil, nil
}

// endGroup ends the process group of a command that received SIGTERM: it
// waits for the group to disappear and sends SIGKILL where the group
// still exists after the kill delay. It returns the result of the wait
// for the shell, which exited receives.
func (r *Resolver) endGroup(group int, exited <-chan error) error {
	timer := time.NewTimer(r.killDelay)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-exited:
	case <-timer.C:
		// The shell is not waited for yet, so the group is still its
		// own.
		_ = syscall.Kill(group, syscall.SIGKILL)
		return <-exited
	}
	// The shell has ended. A process that it started can remain in its
	// group, which exists for as long as it has a member.
	poll := time.NewTicker(groupPoll)
	defer poll.Stop()
	for syscall.Kill(group, 0) == nil {
		select {
		case <-timer.C:
			// The group is looked at again directly before the signal,
			// so that the signal reaches the group of the command only.
			if syscall.Kill(group, 0) == nil {
				_ = syscall.Kill(group, syscall.SIGKILL)
			}
			return waitErr
		case <-poll.C:
		}
	}
	return waitErr
}

// readOutput reads the standard output of a command up to the limit.
func readOutput(reader io.Reader) captured {
	content, err := io.ReadAll(io.LimitReader(reader, maxContent+1))
	if len(content) > maxContent {
		clear(content)
		return captured{over: true}
	}
	return captured{content: content, err: err}
}

// commandFault returns the fault of a run of a command, and nil for a
// command that ended with the status 0 and for a run that the
// cancellation of ctx ended.
func commandFault(ctx, run context.Context, definition Definition, timeout time.Duration, result captured, ended bool, waitErr error) *fault {
	var status *exec.ExitError
	switch {
	case result.over:
		return tooLarge(definition)
	case ended && errors.Is(context.Cause(run), errCommandTimeout):
		return &fault{
			code:    exit.SecretCommandTimeout,
			reason:  definition.origin() + " did not end within its timeout of " + duration.Format(timeout),
			cause:   "the command and the processes that it started were ended, and what it had written was discarded",
			next:    []exit.Action{{Action: "make sure that the command needs no input and no terminal, or give the secret a longer timeout"}},
			command: true,
		}
	case ended && errors.Is(ctx.Err(), context.DeadlineExceeded):
		limit := "a time limit of the operation"
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) {
			limit = cause.Error()
		}
		return &fault{
			code:    exit.SecretCommandTimeout,
			reason:  definition.origin() + " was ended by " + limit + ", before its timeout of " + duration.Format(timeout) + " had passed",
			cause:   "the command and the processes that it started were ended, and what it had written was discarded",
			next:    []exit.Action{{Action: "make sure that the command needs no input and no terminal"}},
			command: true,
		}
	case ended && ctx.Err() != nil:
		return nil
	case !ended && waitErr == nil && result.err == nil:
		return nil
	case !ended && errors.As(waitErr, &status):
		how := "ended with the exit status " + strconv.Itoa(status.ExitCode())
		if state, ok := status.Sys().(syscall.WaitStatus); ok && state.Signaled() {
			how = "was ended by the signal " + strconv.Itoa(int(state.Signal()))
		}
		return &fault{
			code:    exit.SecretCommandFailed,
			reason:  definition.origin() + " " + how,
			cause:   "a secret command succeeds with the exit status 0; its output is neither shown nor written to a log",
			next:    []exit.Action{{Action: "correct the command, or what it needs to run without input and without a terminal"}},
			command: true,
		}
	}
	return &fault{
		code:    exit.SecretCommandFailed,
		reason:  definition.origin() + " could not be run to its end",
		cause:   "the standard output of the command could not be read, or the command could not be waited for",
		next:    []exit.Action{{Action: "run the command again"}},
		command: true,
	}
}

// notStarted returns the fault of a command that could not be started.
// The cause is the message of the operating system, which names the
// shell or the working directory and nothing of the command.
func notStarted(definition Definition, err error) *fault {
	return &fault{
		code:   exit.SecretCommandFailed,
		reason: definition.origin() + " could not be started",
		cause:  err.Error(),
		next:   []exit.Action{{Action: "make sure that " + shell + " exists and that the folder of the configuration file can be entered"}},
	}
}
