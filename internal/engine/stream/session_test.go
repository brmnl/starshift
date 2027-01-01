package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/transport"
)

// noDocker is what the relay writes to its standard error on a server
// without the docker program.
const noDocker = "env: 'docker': No such file or directory\n"

// endedSession is a session whose remote command reads no input any more:
// every write fails as a write to a pipe without a reader does, after
// accepted bytes were taken. Its output ends when the session has ended.
type endedSession struct {
	accepted    int
	diagnostics string
	// ended is closed when the session ends, and outcome is its outcome.
	ended   chan struct{}
	outcome error
}

// errPipe is the error of a write to a pipe that nobody reads.
func errPipe() error {
	return &os.PathError{Op: "write", Path: "|1", Err: syscall.EPIPE}
}

func (s *endedSession) Stdin() io.WriteCloser { return deafInput{s} }
func (s *endedSession) Stdout() io.Reader     { return endedOutput{s} }
func (s *endedSession) Stderr() io.Reader     { return strings.NewReader(s.diagnostics) }
func (s *endedSession) Close() error          { return nil }

func (s *endedSession) Wait() error {
	<-s.ended
	return s.outcome
}

type deafInput struct{ session *endedSession }

func (i deafInput) Write(p []byte) (int, error) { return min(i.session.accepted, len(p)), errPipe() }
func (deafInput) Close() error                  { return nil }

type endedOutput struct{ session *endedSession }

func (o endedOutput) Read([]byte) (int, error) {
	<-o.session.ended
	return 0, io.EOF
}

// gone returns a session that has ended with the outcome.
func gone(outcome error) *endedSession {
	s := &endedSession{diagnostics: noDocker, ended: make(chan struct{}), outcome: outcome}
	close(s.ended)
	return s
}

// A write to a relay that has ended returns the reason for which it ended,
// as a read does, and the error of the pipe only where no reason is known.
// The number of bytes that the pipe took is kept.
//
// Spec: HST-032
func TestSessionStream_WriteAfterTheEnd(t *testing.T) {
	t.Parallel()
	lost := &transport.ConnectionLostError{Server: "web1"}
	tests := []struct {
		name     string
		outcome  error
		received bool
		want     error
	}{
		{name: "status", outcome: &transport.CommandError{Status: 127}, want: &RelayError{Server: "web1", Status: 127, Output: noDocker}},
		{name: "status_after_a_part_of_the_answer", outcome: &transport.CommandError{Status: 1}, received: true, want: errPipe()},
		{name: "connection_lost", outcome: lost, want: lost},
		{name: "closed_on_this_machine", outcome: transport.ErrConnectionClosed, want: errStreamClosed},
		{name: "ended_in_order", want: errPipe()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			session := gone(tt.outcome)
			session.accepted = 2
			s := newSessionStream("web1", session, func() {})
			s.received.Store(tt.received)
			n, err := s.Write([]byte("GET"))
			if n != 2 || fmt.Sprintf("%T %v", err, err) != fmt.Sprintf("%T %v", tt.want, tt.want) {
				t.Errorf("Write: got %d bytes and %v, want 2 and %v", n, err, tt.want)
			}
		})
	}
}

// A request whose relay ended before the request was written states the
// status of the relay and what it wrote. It is a request without an
// answer: that nothing of it reached the engine is not stated.
//
// Spec: HST-032
func TestEngine_RelayEndedBeforeTheRequest(t *testing.T) {
	t.Parallel()
	e, err := New(func(context.Context) (Stream, error) {
		return &unread{sessionStream: newSessionStream("web1", gone(&transport.CommandError{Status: 127}), func() {}), closed: make(chan struct{})}, nil
	})
	if err != nil {
		t.Fatalf("New: got %v, want an engine", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	_, err = e.Info(t.Context())
	var unanswered *engine.NoAnswerError
	var relay *RelayError
	if !errors.As(err, &unanswered) || !errors.As(err, &relay) || relay.Status != 127 || relay.Output != noDocker {
		t.Errorf("Info: got %v, want a NoAnswerError with the status 127 of the relay and its output", err)
	}
}

// unread is a stream whose read waits until the stream is closed, so that
// the write of a request is always the first to fail.
type unread struct {
	*sessionStream
	closed chan struct{}
}

func (u *unread) Read([]byte) (int, error) {
	<-u.closed
	return 0, errStreamClosed
}

func (u *unread) Close() error {
	close(u.closed)
	return u.sessionStream.Close()
}

// The search for the reason delays a failed write by no more than its
// limit, and not at all once the stream is closed.
//
// Spec: HST-032
func TestSessionStream_WriteIsBounded(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed_%t", closed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				session := &endedSession{ended: make(chan struct{}), outcome: context.Canceled}
				end := func() { close(session.ended) }
				s := newSessionStream("web1", session, end)
				want, limit := errPipe(), endWait
				if closed {
					want, limit = errStreamClosed, time.Second
					time.AfterFunc(limit, func() { _ = s.Close() })
				}
				begin := time.Now()
				_, err := s.Write([]byte("GET"))
				if took := time.Since(begin); err.Error() != want.Error() || took != limit {
					t.Errorf("Write: got %v after %v, want %v after %v", err, took, want, limit)
				}
				if err := s.Close(); err != nil {
					t.Errorf("Close: got %v, want no error", err)
				}
			})
		})
	}
}
