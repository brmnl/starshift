package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// maxCommandLength limits the text of a remote command.
	maxCommandLength = 4096
	// clientFailure is the exit status with which the client reports a
	// failure of its own. A remote command can end with the same status.
	clientFailure = 255
)

// constantText is the type of the text of a remote command. It is not
// exported, so a caller outside this package can pass only a constant of
// its own source code: a value that is computed while the program runs
// has the type string and is refused by the compiler.
type constantText string

// Command is a remote command: the constant text that a session of a
// shared connection asks the server to run. The text is the same for
// every invocation of a release. Values never become part of it; they
// reach the remote command on its standard input.
type Command struct {
	text string
}

// NewCommand returns the remote command with the given text. The text is
// a constant of the calling package, written in printable ASCII
// characters: 1 to 4096 of them, the first and the last no space.
func NewCommand(text constantText) (Command, error) {
	if text == "" || len(text) > maxCommandLength || text[0] == ' ' || text[len(text)-1] == ' ' {
		return Command{}, errors.New("transport: the text of a remote command is 1 to 4096 characters long and neither begins nor ends with a space")
	}
	for i := range len(text) {
		if text[i] < ' ' || text[i] > '~' {
			return Command{}, errors.New("transport: the text of a remote command consists of printable ASCII characters")
		}
	}
	return Command{text: string(text)}, nil
}

// String returns the text of the command.
func (c Command) String() string {
	return c.text
}

// CommandError reports that a remote command ran and ended with a status
// other than zero.
type CommandError struct {
	// Status is the exit status of the remote command, from 1 to 255. The
	// status 255 also stands for a remote command that a signal ended.
	Status int
}

// Error states the status.
func (e *CommandError) Error() string {
	return "the remote command ended with the status " + strconv.Itoa(e.Status)
}

// Session is one remote command that runs over the shared connection of a
// server, with its three streams. A session takes one of the eight places
// of its connection from Start until its client process has ended.
type Session struct {
	connection *Connection
	// placed states that the session holds one of the places of its
	// connection.
	placed bool
	cmd    *exec.Cmd
	cancel context.CancelFunc
	// forget ends the note of the client process as a child process of
	// the invocation.
	forget func()
	log    string

	stdin  *os.File
	stdout *os.File
	stderr *os.File

	// ended is closed when the client process has ended and the outcome
	// is known.
	ended   chan struct{}
	outcome error
	// startErr is a failure to close the ends of the streams that the
	// client process holds.
	startErr error

	closeOnce sync.Once
	closeErr  error
}

// Start runs a remote command as a session of the connection. When eight
// sessions are open, it waits for a free place; it does not fail for
// want of one. Values are written to the standard input of the session
// and never become part of the command.
//
// The context is the deadline of the session: when it ends, the client
// process is ended, and Wait returns an error that wraps the error of the
// context. The remote command may then still run and take effect.
//
// The caller reads both output streams to their end, calls Wait for the
// outcome and Close to free the streams.
func (c *Connection) Start(ctx context.Context, command Command) (*Session, error) {
	if command.text == "" {
		return nil, errors.New("transport: the session has no remote command")
	}
	select {
	case <-c.done:
		return nil, ErrConnectionClosed
	case <-c.lost:
		return nil, &ConnectionLostError{Server: c.server}
	default:
	}
	select {
	case c.places <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for a free session of the server %s: %w", c.server, ctx.Err())
	case <-c.done:
		return nil, ErrConnectionClosed
	case <-c.lost:
		return nil, &ConnectionLostError{Server: c.server}
	}
	session, err := c.start(ctx, command, true)
	if err != nil {
		<-c.places
		return nil, err
	}
	return session, nil
}

// StartBeyond runs a remote command as a session that takes none of the
// eight places of the connection and waits for none. It exists for the
// one check that counts how many sessions the SSH service of a server
// permits on a connection, which opens more than eight at once
// (docs/spec/02-servers-and-ssh.md, HST-044, ssh.sessions). Nothing else
// uses it: the limit of HST-039 holds for every other session. A session
// that the server refuses ends with the error of the code
// ssh.session_limit, as a session of Start does.
func (c *Connection) StartBeyond(ctx context.Context, command Command) (*Session, error) {
	if command.text == "" {
		return nil, errors.New("transport: the session has no remote command")
	}
	select {
	case <-c.done:
		return nil, ErrConnectionClosed
	case <-c.lost:
		return nil, &ConnectionLostError{Server: c.server}
	default:
	}
	return c.start(ctx, command, false)
}

// start starts the client process of a session. placed states that the
// caller holds a place for it, which the session gives back when it ends.
func (c *Connection) start(ctx context.Context, command Command, placed bool) (*Session, error) {
	// A master that has ended removes its socket. Without the socket the
	// client would attempt a connection of its own.
	if !c.dialer.runtime.has(c.name) {
		c.markLost()
		return nil, &ConnectionLostError{Server: c.server}
	}
	pipes, err := newPipes()
	if err != nil {
		return nil, fmt.Errorf("opening the streams of a session of the server %s: %w", c.server, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.Join(ErrConnectionClosed, pipes.closeAll())
	}
	c.sequence++
	log := c.name + ".s" + strconv.Itoa(c.sequence) + logSuffix

	ctx, cancel := context.WithCancel(ctx)
	cmd := command.client(ctx, c, log)
	cmd.Stdin = pipes.stdinRead
	cmd.Stdout = pipes.stdoutWrite
	cmd.Stderr = pipes.stderrWrite
	forget, err := start(ctx, cmd)
	if err != nil {
		cancel()
		return nil, errors.Join(fmt.Errorf("starting a session of the server %s: %w", c.server, err), pipes.closeAll())
	}
	session := &Session{
		connection: c,
		placed:     placed,
		cmd:        cmd,
		cancel:     cancel,
		forget:     forget,
		log:        log,
		stdin:      pipes.stdinWrite,
		stdout:     pipes.stdoutRead,
		stderr:     pipes.stderrRead,
		ended:      make(chan struct{}),
		// The ends that the client process holds are closed here, so that
		// a stream ends when the process and the master have closed
		// theirs. Close reports a failure to do so.
		startErr: errors.Join(pipes.stdinRead.Close(), pipes.stdoutWrite.Close(), pipes.stderrWrite.Close()),
	}
	c.sessions[session] = struct{}{}
	c.work.Go(func() { session.run(ctx) })
	return session, nil
}

// client prepares the client process of a session with the command.
func (c Command) client(ctx context.Context, connection *Connection, log string) *exec.Cmd {
	dialer := connection.dialer
	cmd := command(ctx, dialer.client.Path, connection.sessionArguments(log, c), dialer.environment.Client(false, false))
	cmd.Dir = dialer.runtime.Path()
	return cmd
}

// pipes holds the two ends of each stream of a session.
type pipes struct {
	stdinRead, stdinWrite   *os.File
	stdoutRead, stdoutWrite *os.File
	stderrRead, stderrWrite *os.File
}

func newPipes() (*pipes, error) {
	var p pipes
	var err error
	if p.stdinRead, p.stdinWrite, err = os.Pipe(); err != nil {
		return nil, err
	}
	if p.stdoutRead, p.stdoutWrite, err = os.Pipe(); err != nil {
		return nil, errors.Join(err, p.closeAll())
	}
	if p.stderrRead, p.stderrWrite, err = os.Pipe(); err != nil {
		return nil, errors.Join(err, p.closeAll())
	}
	return &p, nil
}

func (p *pipes) closeAll() error {
	var problems []error
	for _, file := range []*os.File{p.stdinRead, p.stdinWrite, p.stdoutRead, p.stdoutWrite, p.stderrRead, p.stderrWrite} {
		if file != nil {
			problems = append(problems, file.Close())
		}
	}
	return errors.Join(problems...)
}

// run waits for the client process, determines the outcome of the session
// and gives its place back.
func (s *Session) run(ctx context.Context) {
	err := s.cmd.Wait()
	s.forget()
	s.outcome = s.classify(ctx, err)
	s.cancel()

	c := s.connection
	// The log of a session holds a few lines at most; a file that cannot
	// be removed goes with the runtime directory.
	_ = c.dialer.runtime.removeFile(s.log)
	c.mu.Lock()
	delete(c.sessions, s)
	c.mu.Unlock()
	if s.placed {
		<-c.places
	}
	close(s.ended)
}

// classify turns the end of the client process into the outcome of the
// session. The client ends with the status of the remote command, and
// with the status 255 when it failed itself; what it wrote to its log,
// and whether the master still runs, tell the two apart.
func (s *Session) classify(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	c := s.connection
	state := s.cmd.ProcessState
	if state == nil {
		return fmt.Errorf("waiting for a session of the server %s: %w", c.server, err)
	}
	status := state.ExitCode()
	if status > 0 && status != clientFailure {
		return &CommandError{Status: status}
	}
	if ctx.Err() != nil {
		select {
		case <-c.done:
			return ErrConnectionClosed
		default:
		}
		return fmt.Errorf("the session of the server %s was ended: %w", c.server, ctx.Err())
	}
	if status != clientFailure {
		return fmt.Errorf("the client process of a session of the server %s was ended from outside: %w", c.server, err)
	}
	content, readErr := c.dialer.runtime.readFile(s.log, clientTextLimit)
	if readErr != nil {
		return fmt.Errorf("reading the log of a session of the server %s: %w", c.server, readErr)
	}
	text := parseClientText(content)
	if text.says(textRefusedPeer) {
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SSHSessionLimit,
			Message:  fmt.Sprintf("the server %s refused a session", c.server),
			Scope:    exit.Scope{Server: c.server},
			Cause:    fmt.Sprintf("the SSH service of the server permits fewer sessions on one connection than the %d that are needed", MaxSessions),
			Observed: "the remote command of the refused session did not run",
			Next:     []exit.Action{{Action: fmt.Sprintf("set MaxSessions of the SSH service of the server to %d or more", MaxSessions)}},
		}
	}
	// The question outlives the context of the session, which may end at
	// any moment.
	if !c.alive(context.WithoutCancel(ctx)) {
		return &ConnectionLostError{Server: c.server}
	}
	if len(text.messages) > 0 {
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SSHUnclassified,
			Message:  fmt.Sprintf("a session of the server %s failed for a reason that is not recognised", c.server),
			Scope:    exit.Scope{Server: c.server},
			Cause:    "the OpenSSH client failed and printed: " + text.shown(),
			Observed: "the connection to the server is still open; whether the remote command ran is not known",
			Next:     []exit.Action{{Action: "read the text of the OpenSSH client in the cause, then run the command again"}},
		}
	}
	return &CommandError{Status: clientFailure}
}

// Stdin returns the standard input of the remote command. Closing it
// tells the remote command that its input has ended.
func (s *Session) Stdin() io.WriteCloser {
	return s.stdin
}

// Stdout returns the standard output of the remote command. It ends when
// the session has ended.
func (s *Session) Stdout() io.Reader {
	return s.stdout
}

// Stderr returns the standard error of the remote command. It ends when
// the session has ended. The client writes nothing of its own to it.
func (s *Session) Stderr() io.Reader {
	return s.stderr
}

// Wait waits until the session has ended and returns its outcome:
//
//   - nil when the remote command ended with the status zero;
//   - a *CommandError when it ended with another status;
//   - a *ConnectionLostError when the connection ended, so that the
//     outcome of the remote command is not known;
//   - a structured error with the code ssh.session_limit when the server
//     refused the session;
//   - an error that wraps the error of the context of Start when that
//     context ended the session;
//   - ErrConnectionClosed when the connection was closed meanwhile.
//
// Wait leaves the streams open, so that output that is still buffered can
// be read after it.
func (s *Session) Wait() error {
	<-s.ended
	return s.outcome
}

// Close ends the session when it still runs, waits for its end and closes
// its streams. A second call does nothing. Close after Wait frees the
// streams.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		<-s.ended
		problems := []error{s.startErr}
		for _, file := range []*os.File{s.stdin, s.stdout, s.stderr} {
			if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				problems = append(problems, err)
			}
		}
		s.closeErr = errors.Join(problems...)
	})
	return s.closeErr
}
