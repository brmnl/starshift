// Package remote runs the fixed scripts of package script on a server,
// over the shared connection of package transport. A Runner is the
// script.Runner and the script.StreamRunner of one server, and so its
// lock.Runner.
//
// # How a script reaches the server
//
// Every script is one session of the shared connection. The remote command
// of the session is one constant text, the shell of script.Shell, which
// reads its commands from standard input. The text of the script and its
// values follow on standard input. Nothing of a script or of a value is
// ever part of the remote command, and the session has no terminal.
//
// # What the outcome of a script says
//
// A script that ended with an exit status has run to its end, whatever the
// status is. Every other outcome is an error, and the script may still
// have taken effect, or may take effect later: the server does not end a
// remote command whose session has ended. An error that wraps a
// *transport.ConnectionLostError states that the connection ended while
// the script was in progress, and a *DeadlineError that the script did not
// end within its deadline. In both cases the outcome on the server is not
// known.
//
// The OpenSSH client reports a remote command that a signal ended with the
// status 255. No fixed script ends with that status by itself, so the
// caller of a script reads it as a failure of the shell.
package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/transport"
)

// maxOutput is the number of bytes that a Runner keeps of each output
// stream of a script. A script writes one line.
const maxOutput = 64 << 10

// drainLimit is the time that the output streams of a session have to end
// after the session itself has ended. They end at once while the connection
// lives. On a connection that passes no data any more they stay open, and
// what they hold then is all that arrives.
const drainLimit = 2 * time.Second

// Runner runs the fixed scripts on the server of one shared connection.
// It is safe for use by several goroutines: every script is a session of
// its own, and the connection bounds the number of sessions that are open
// at the same time.
type Runner struct {
	connection *transport.Connection
	command    transport.Command
	server     string
}

// New returns the Runner of the server of the connection. The connection
// stays with its owner, who closes it after the last script has ended.
func New(connection *transport.Connection) (*Runner, error) {
	if connection == nil {
		return nil, errors.New("remote: the runner has no connection")
	}
	command, err := transport.NewCommand(script.RemoteCommand)
	if err != nil {
		return nil, fmt.Errorf("remote: the command of the fixed scripts: %w", err)
	}
	return &Runner{connection: connection, command: command, server: connection.Server()}, nil
}

// NewRoot returns the Runner that runs the fixed scripts as root on the
// server of the connection: its remote command is the shell of the fixed
// scripts under "sudo -n", which never asks for a password and fails
// where it would need one. Only "server setup --apply" uses it, for the
// setup script and for the probe that learns whether the account may
// (docs/spec/02-servers-and-ssh.md, HST-036, HST-048). An account that
// is root needs no such Runner: New runs its scripts as root.
func NewRoot(connection *transport.Connection) (*Runner, error) {
	if connection == nil {
		return nil, errors.New("remote: the runner has no connection")
	}
	command, err := transport.NewCommand(script.RootCommand)
	if err != nil {
		return nil, fmt.Errorf("remote: the command of the fixed scripts as root: %w", err)
	}
	return &Runner{connection: connection, command: command, server: connection.Server()}, nil
}

// Server returns the name of the server of the Runner.
func (r *Runner) Server() string {
	return r.server
}

// Run runs a script as one session of the connection: it sends the text
// and the values, closes the input, reads both output streams to their
// end and waits for the shell. Without a deadline in ctx, the deadline of
// a fixed script applies.
//
// A script that ended with a status is no error, whatever the status is.
// An error means that the script did not run to its end as far as this
// machine can tell: no session could be started, the connection ended, in
// which case the error wraps a *transport.ConnectionLostError, the
// deadline passed, in which case it is a *DeadlineError, or ctx was
// cancelled. After a lost connection, a passed deadline and a
// cancellation, the script may still run on the server and take effect.
func (r *Runner) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	if _, limited := ctx.Deadline(); !limited {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, script.Deadline)
		defer cancel()
	}
	begin := time.Now()
	session, err := r.connection.Start(ctx, r.command)
	if err != nil {
		return script.Output{}, failure(ctx, r.server, s.Name(), begin, err)
	}

	var stdout, stderr capture
	var streams sync.WaitGroup
	streams.Go(func() { send(session.Stdin(), s.Input(values)) })
	streams.Go(func() { stdout.fill(session.Stdout()) })
	streams.Go(func() { stderr.fill(session.Stderr()) })
	drained := make(chan struct{})
	go func() {
		streams.Wait()
		close(drained)
	}()

	outcome := session.Wait()
	settled(drained, drainLimit)
	// Close frees the streams, which ends every goroutine that still reads
	// or writes one.
	closeErr := session.Close()
	<-drained

	out := script.Output{Stdout: stdout.bytes(), Stderr: stderr.bytes()}
	if status, ended := statusOf(outcome); ended {
		// The script ran to its end. A failure to free the streams of this
		// machine changes nothing about what the script did and does not
		// replace its result.
		out.Status = status
		return out, nil
	}
	return out, errors.Join(failure(ctx, r.server, s.Name(), begin, outcome), closeErr)
}

// Start starts a script as one session of the connection, sends the text
// and the values and leaves the input open. The session has no deadline:
// it lasts until the shell ends, until Kill, or until ctx is cancelled,
// which ends it as Kill does. An error means that no shell runs for the
// caller; it wraps a *transport.ConnectionLostError when the connection
// has ended. The returned Stream is a *Stream.
func (r *Runner) Start(ctx context.Context, s script.Script, values []byte) (script.Stream, error) {
	session, err := r.connection.Start(ctx, r.command)
	if err != nil {
		return nil, err
	}
	stream := &Stream{
		server:  r.server,
		script:  s.Name(),
		session: session,
		read:    make(chan struct{}),
	}
	go func() {
		defer close(stream.read)
		stream.stderr.fill(session.Stderr())
	}()
	// The text and the values are shorter than the buffer of a pipe. A
	// write that fails means that the session has closed the far end of its
	// input: it has ended or is ending, and its outcome says why.
	if _, err := io.Copy(session.Stdin(), s.Input(values)); err != nil {
		sendErr := fmt.Errorf("send the fixed script %s to the server %s: %w", s.Name(), r.server, err)
		// That the input is closed already is the wanted state.
		_ = stream.CloseInput()
		_, waitErr := stream.Wait()
		return nil, errors.Join(sendErr, waitErr)
	}
	return stream, nil
}

// Sessions opens the wanted number of sessions on the connection at the
// same time, each with the script that states that its session is open
// and then waits, and returns how many of them the server opened
// (docs/spec/02-servers-and-ssh.md, HST-044, ssh.sessions). The sessions
// take none of the places of the connection, so the caller uses the
// connection for nothing else meanwhile. Every session is ended before
// Sessions returns.
//
// A session that the server refuses, and one that prints something else
// than its line, counts as not opened. An error means that the count is
// not known: a session could not be started on this machine, the
// connection ended, in which case the error wraps a
// *transport.ConnectionLostError, or ctx ended. Without a deadline in
// ctx, the deadline of a fixed script applies.
func (r *Runner) Sessions(ctx context.Context, wanted int) (int, error) {
	if _, limited := ctx.Deadline(); !limited {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, script.Deadline)
		defer cancel()
	}
	probe := script.SessionProbe()
	sessions := make([]*transport.Session, 0, wanted)
	opened := make(chan bool, wanted)
	var streams sync.WaitGroup
	var startErr error
	for range wanted {
		session, err := r.connection.StartBeyond(ctx, r.command)
		if err != nil {
			startErr = err
			break
		}
		sessions = append(sessions, session)
		// The text is shorter than the buffer of a pipe. The input stays
		// open: the script waits for its end.
		streams.Go(func() { _, _ = io.Copy(session.Stdin(), probe.Input(nil)) })
		streams.Go(func() {
			var stderr capture
			stderr.fill(session.Stderr())
		})
		streams.Go(func() {
			var stdout capture
			line := firstLine(session.Stdout())
			_, isOpen := script.ParseProbe(line)
			opened <- isOpen
			// What follows is read to its end, so that the remote command
			// never waits for a reader.
			stdout.fill(session.Stdout())
		})
	}
	count := 0
	for range sessions {
		if <-opened {
			count++
		}
	}
	// Every session that is open has printed its line by now, and every
	// other has ended. The end of the input ends the open ones.
	var lost error
	for _, session := range sessions {
		_ = session.Stdin().Close()
	}
	for _, session := range sessions {
		var connection *transport.ConnectionLostError
		if outcome := session.Wait(); errors.As(outcome, &connection) {
			lost = outcome
		}
	}
	drained := make(chan struct{})
	go func() {
		streams.Wait()
		close(drained)
	}()
	settled(drained, drainLimit)
	for _, session := range sessions {
		_ = session.Close()
	}
	<-drained
	switch {
	case startErr != nil:
		return 0, failure(ctx, r.server, probe.Name(), time.Now(), startErr)
	case lost != nil:
		return 0, lost
	case ctx.Err() != nil:
		return 0, fmt.Errorf("the sessions of the server %s were ended: %w", r.server, context.Cause(ctx))
	}
	return count, nil
}

// firstLine reads a stream up to its first line feed and returns the
// line with it, or what the stream held when it ended before one. It
// reads at most a few bytes beyond what the line of the probe holds.
func firstLine(stream io.Reader) string {
	const limit = 64
	line := make([]byte, 0, limit)
	one := make([]byte, 1)
	for len(line) < limit {
		n, err := stream.Read(one)
		if n == 1 {
			line = append(line, one[0])
			if one[0] == '\n' {
				break
			}
		}
		if err != nil {
			break
		}
	}
	return string(line)
}

// failure returns the error of a script of Run that did not end with a
// status, for the cause that the transport states. ctx is the context of
// the script, and begin the moment at which the script was started. Every
// cause but a passed deadline is returned as it is: it names the server,
// and the caller of a script names the script.
func failure(ctx context.Context, server, name string, begin time.Time, cause error) error {
	deadline, limited := ctx.Deadline()
	if limited && errors.Is(cause, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &DeadlineError{
			Server: server,
			Script: name,
			Limit:  deadline.Sub(begin).Round(time.Millisecond),
		}
	}
	return cause
}

// statusOf returns the exit status that the outcome of a session states.
// It reports false for an outcome that is no end of the remote command
// with a status.
func statusOf(outcome error) (int, bool) {
	var ended *transport.CommandError
	switch {
	case outcome == nil:
		return 0, true
	case errors.As(outcome, &ended):
		return ended.Status, true
	default:
		return 0, false
	}
}

// DeadlineError reports that a fixed script did not end within its
// deadline. The session was ended on this machine. The script may still
// run on the server: an expired deadline does not prove that the script
// had no effect.
type DeadlineError struct {
	// Server is the name of the server.
	Server string
	// Script is the stable name of the script, which names the step.
	Script string
	// Limit is the deadline, as the time that the script had.
	Limit time.Duration
}

// Error names the server, the script and the deadline.
func (e *DeadlineError) Error() string {
	return fmt.Sprintf("the deadline of %s of the fixed script %s passed on the server %s; whether the script took effect is not known",
		e.Limit, e.Script, e.Server)
}

// Unwrap returns context.DeadlineExceeded.
func (e *DeadlineError) Unwrap() error {
	return context.DeadlineExceeded
}

// Stream is a fixed script that a Runner started with an open standard
// input: one session of the shared connection.
type Stream struct {
	server  string
	script  string
	session *transport.Session

	// stderr holds what the script wrote to standard error. The goroutine
	// that fills it closes read when the stream has ended.
	stderr capture
	read   chan struct{}

	closeInput sync.Once
	closeErr   error
}

// Write sends bytes to the standard input of the shell.
func (s *Stream) Write(p []byte) (int, error) {
	return s.session.Stdin().Write(p)
}

// Read reads from the standard output of the shell. It returns io.EOF when
// the session has closed the output, and after Kill.
func (s *Stream) Read(p []byte) (int, error) {
	n, err := s.session.Stdout().Read(p)
	if errors.Is(err, os.ErrClosed) {
		// Kill and Wait free the streams. Nothing follows on a stream that
		// was freed.
		return n, io.EOF
	}
	return n, err
}

// CloseInput closes the standard input of the session, so that the shell
// reads the end of its input.
func (s *Stream) CloseInput() error {
	s.closeInput.Do(func() { s.closeErr = s.session.Stdin().Close() })
	return s.closeErr
}

// Kill ends the session at once, without a further line to the shell, and
// frees its streams. It may be called at any time and more than once.
//
// Kill ends the session on this machine. No signal reaches the shell on
// the server, which has no terminal: the shell reads the end of its input
// and cannot write any more, as long as the connection still passes data.
// A lock session then ends by itself and frees its lock. On a connection
// that passes nothing, the shell learns nothing, and a lock session ends
// when its lifetime has passed without a heartbeat.
func (s *Stream) Kill() error {
	if err := s.session.Close(); err != nil {
		return fmt.Errorf("end the session of the fixed script %s on the server %s: %w", s.script, s.server, err)
	}
	return nil
}

// Wait waits for the session to end and returns the exit status of the
// shell and what it wrote to standard error. An error means that the shell
// did not end by itself with a status, as far as this machine can tell: it
// wraps a *transport.ConnectionLostError when the connection ended, and
// the error of the context when Kill or the context of Start ended the
// session.
func (s *Stream) Wait() (script.Output, error) {
	outcome := s.session.Wait()
	settled(s.read, drainLimit)
	// Close frees the streams, which ends the goroutine that reads the
	// standard error.
	closeErr := s.session.Close()
	<-s.read

	out := script.Output{Stderr: s.stderr.bytes()}
	if status, ended := statusOf(outcome); ended {
		// As in Run: the result of the shell stands.
		out.Status = status
		return out, nil
	}
	return out, errors.Join(outcome, closeErr)
}

// send writes the input of a script to a session and closes the input of
// the session.
func send(stdin io.WriteCloser, input io.Reader) {
	// A script that ends before it has read its input closes the far end,
	// and so does a session that ends for another reason. The write then
	// fails, and the outcome of the session says what happened. A script
	// that needs its whole input refuses a part of it.
	_, _ = io.Copy(stdin, input)
	// The input may be closed already, by the Close of the session.
	_ = stdin.Close()
}

// settled waits until done is closed, and no longer than the limit.
func settled(done <-chan struct{}, limit time.Duration) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// capture keeps the first maxOutput bytes of an output stream and drops
// the rest.
type capture struct {
	data []byte
}

// fill reads the stream to its end, so that the remote command never
// waits for a reader. A read that fails ends the stream as its end does:
// what arrived before is kept.
func (c *capture) fill(stream io.Reader) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := stream.Read(buffer)
		if room := maxOutput - len(c.data); room > 0 {
			c.data = append(c.data, buffer[:min(n, room)]...)
		}
		if err != nil {
			return
		}
	}
}

func (c *capture) bytes() []byte {
	return c.data
}
