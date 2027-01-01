package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brmnl/starshift/internal/transport"
)

// relay is the remote command of an engine stream (HST-032; design,
// section 2, item 4): it passes its streams to the socket of the engine
// of the server and removes the variables of the account that could
// select another endpoint. It is a constant: no value becomes part of it.
const relay = "env -u DOCKER_HOST -u DOCKER_CONTEXT -u DOCKER_TLS -u DOCKER_TLS_VERIFY -u DOCKER_CERT_PATH -u DOCKER_CONFIG -u DOCKER_API_VERSION " +
	"docker --host unix:///var/run/docker.sock system dial-stdio"

const (
	// maxDiagnostics is the number of bytes that are kept of what the
	// relay wrote to its standard error.
	maxDiagnostics = 4 << 10

	// endWait is the time that a session has to end after its output has
	// ended or a write to it has failed. It ends at once while the connection lives.
	endWait = 2 * time.Second
)

// errStreamClosed is the error of a read or a write on a stream that was
// closed on this machine: by the end of the context of its request, or by Close.
var errStreamClosed = errors.New("the engine stream was closed")

// RelayError reports that the relay command of an engine stream ended with
// a status before one byte of the engine was read: the docker program is
// missing on the server, the engine does not answer on its socket, or the
// account may not use the socket. It is the cause of a NoAnswerError, and
// it does not state that the request stayed unsent: a part of it, or all
// of it, may have reached the engine before the relay ended.
type RelayError struct {
	// Server is the name of the server.
	Server string
	// Status is the exit status of the relay command.
	Status int
	// Output is what the relay wrote to its standard error, at most 4096
	// bytes. It comes from a server and is data.
	Output string
}

// Error names the server and the status and quotes the output.
func (e *RelayError) Error() string {
	return fmt.Sprintf("the relay to the engine of the server %s ended with the status %d: %s", e.Server, e.Status, strconv.Quote(e.Output))
}

// Over returns the dialler that opens engine streams on the shared
// connection of a server. Each stream is one session of the connection and
// holds one of its places until the stream is closed.
func Over(connection *transport.Connection) Dial {
	return func(ctx context.Context) (Stream, error) {
		if connection == nil {
			return nil, errors.New("stream: the engine stream has no connection")
		}
		command, err := transport.NewCommand(relay)
		if err != nil {
			return nil, err
		}
		// The stream lasts until it is closed, whatever ends the context
		// of the call that opens it. That context bounds the opening
		// only, which includes the wait for a free session.
		life, end := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(ctx, end)
		session, err := connection.Start(life, command)
		if err != nil {
			stop()
			end()
			if cause := context.Cause(ctx); cause != nil {
				return nil, cause
			}
			return nil, err
		}
		if !stop() {
			end()
			return nil, errors.Join(context.Cause(ctx), session.Close())
		}
		return newSessionStream(connection.Server(), session, end), nil
	}
}

// relaySession is the session that runs the relay, as the stream uses it:
// a *transport.Session.
type relaySession interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	Wait() error
	Close() error
}

// newSessionStream returns the stream of a session that was started. end
// ends the context of the session.
func newSessionStream(server string, session relaySession, end context.CancelFunc) *sessionStream {
	s := &sessionStream{
		server:  server,
		session: session,
		end:     end,
		read:    make(chan struct{}),
		ended:   make(chan struct{}),
	}
	// The relay writes its diagnostics to standard error. They are read to
	// their end, so that the relay never waits for a reader. Both
	// goroutines end when the session has ended, and Close waits for them.
	go func() {
		defer close(s.read)
		s.diagnostics.fill(session.Stderr())
	}()
	go func() {
		defer close(s.ended)
		s.outcome = session.Wait()
	}()
	return s
}

// sessionStream is the engine stream of one session.
type sessionStream struct {
	server  string
	session relaySession
	end     context.CancelFunc

	// received states that at least one byte of the engine was read.
	received atomic.Bool
	// diagnostics holds what the relay wrote to its standard error. The
	// goroutine that fills it closes read at the end of that stream.
	diagnostics capture
	read        chan struct{}
	// ended is closed when the session has ended, and outcome is then
	// what the transport states about its end.
	ended   chan struct{}
	outcome error

	closeOnce sync.Once
	closeErr  error
}

// Read reads what the engine sent. At the end of the stream it returns
// the reason where the stream did not end in order: the error of the
// transport when the connection was lost or the session was refused, a
// *RelayError when the relay ended with a status before one byte was
// read, and an error of its own when the stream was closed on this
// machine.
func (s *sessionStream) Read(p []byte) (int, error) {
	n, err := s.session.Stdout().Read(p)
	if n > 0 {
		s.received.Store(true)
	}
	if err == nil || n > 0 {
		return n, nil
	}
	return 0, s.failed(err)
}

// failed returns the error of a read or a write that failed with err: the
// reason why the session ended, where there is one, and err otherwise.
func (s *sessionStream) failed(err error) error {
	if errors.Is(err, os.ErrClosed) {
		return errStreamClosed
	}
	if reason := s.reason(); reason != nil {
		return reason
	}
	return err
}

// reason returns why the session ended, or nil for a session that ended
// in order or has not ended within its time. It waits no longer than
// endWait, and a stream that is closed meanwhile ends the wait.
func (s *sessionStream) reason() error {
	limit, cancel := context.WithTimeout(context.Background(), endWait)
	defer cancel()
	select {
	case <-s.ended:
	case <-limit.Done():
		return nil
	}
	var status *transport.CommandError
	switch {
	case s.outcome == nil:
		return nil
	case errors.As(s.outcome, &status):
		if s.received.Load() {
			// The relay passed the answer, or a part of it, before it
			// ended: the HTTP client decides whether the answer is
			// complete.
			return nil
		}
		select {
		case <-s.read:
		case <-limit.Done():
		}
		return &RelayError{Server: s.server, Status: status.Status, Output: s.diagnostics.text()}
	case errors.Is(s.outcome, context.Canceled), errors.Is(s.outcome, transport.ErrConnectionClosed):
		// The stream or its connection was closed on this machine. What
		// was read is no complete answer for that reason alone.
		return errStreamClosed
	default:
		return s.outcome
	}
}

// Write sends bytes to the engine. A write fails when the relay has ended,
// and returns the reason as Read does: the error of the pipe states only
// that nobody reads any more. The number of bytes is that of the pipe. It
// does not state what the engine received.
func (s *sessionStream) Write(p []byte) (int, error) {
	n, err := s.session.Stdin().Write(p)
	if err != nil {
		return n, s.failed(err)
	}
	return n, nil
}

// CloseWrite ends the standard input of the relay, which then ends the
// direction to the engine.
func (s *sessionStream) CloseWrite() error {
	if err := s.session.Stdin().Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// Close ends the session, waits for the end of its client process and
// frees its place on the connection.
func (s *sessionStream) Close() error {
	s.closeOnce.Do(func() {
		s.end()
		s.closeErr = s.session.Close()
		<-s.read
		<-s.ended
	})
	return s.closeErr
}

// capture keeps the first maxDiagnostics bytes of a stream and drops the
// rest.
type capture struct {
	mu   sync.Mutex
	data []byte
}

// fill reads the stream to its end. A read that fails ends it as its end
// does.
func (c *capture) fill(stream io.Reader) {
	buffer := make([]byte, 4<<10)
	for {
		n, err := stream.Read(buffer)
		c.mu.Lock()
		if room := maxDiagnostics - len(c.data); room > 0 {
			c.data = append(c.data, buffer[:min(n, room)]...)
		}
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (c *capture) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.data)
}
