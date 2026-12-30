package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/transport"
)

// The remote command is a constant of package script, and the shell of
// the fixed scripts is a function of that package. The two cannot drift
// apart without this test failing.
//
// Spec: HST-036, SEC-015
func TestShell(t *testing.T) {
	words := script.Shell()
	if got := strings.Join(words, " "); got != script.RemoteCommand {
		t.Errorf("remote command: got %q from script.Shell, want the constant %q", got, script.RemoteCommand)
	}
	// The login shell of the account splits the text into words again. It
	// gives back the words of script.Shell only when no word holds a
	// character that a shell acts on.
	for _, word := range words {
		if word == "" {
			t.Errorf("word of the shell: got an empty word, want none")
		}
		for _, c := range word {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
				t.Errorf("word %q of the shell: got the character %q, want letters, digits and hyphens only", word, c)
			}
		}
	}
	command, err := transport.NewCommand(script.RemoteCommand)
	if err != nil {
		t.Fatalf("NewCommand: got %v, want the constant accepted", err)
	}
	if got := command.String(); got != script.RemoteCommand {
		t.Errorf("text of the command: got %q, want %q", got, script.RemoteCommand)
	}
}

func TestNew_NoConnection(t *testing.T) {
	runner, err := New(nil)
	if err == nil || runner != nil {
		t.Errorf("New without a connection: got %v and %v, want no runner and an error", runner, err)
	}
}

// A *Runner is what the packages script and lock ask for.
func TestRunner_Interfaces(*testing.T) {
	var runner *Runner
	var _ script.Runner = runner
	var _ script.StreamRunner = runner
	var _ lock.Runner = runner
	var _ script.Stream = (*Stream)(nil)
}

// Spec: HST-041
func TestStatusOf(t *testing.T) {
	tests := []struct {
		name    string
		outcome error
		status  int
		ended   bool
	}{
		{name: "status_zero", outcome: nil, status: 0, ended: true},
		{name: "status_of_a_result_line", outcome: &transport.CommandError{Status: 80}, status: 80, ended: true},
		{name: "status_255", outcome: &transport.CommandError{Status: 255}, status: 255, ended: true},
		{name: "wrapped_status", outcome: fmt.Errorf("session: %w", &transport.CommandError{Status: 2}), status: 2, ended: true},
		{name: "lost_connection", outcome: &transport.ConnectionLostError{Server: "web1"}},
		{name: "deadline", outcome: fmt.Errorf("the session was ended: %w", context.DeadlineExceeded)},
		{name: "cancelled", outcome: fmt.Errorf("the session was ended: %w", context.Canceled)},
		{name: "closed_connection", outcome: transport.ErrConnectionClosed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, ended := statusOf(tt.outcome)
			if status != tt.status || ended != tt.ended {
				t.Errorf("statusOf(%v): got %d and %t, want %d and %t", tt.outcome, status, ended, tt.status, tt.ended)
			}
		})
	}
}

// Spec: HST-038, HST-041
func TestFailure(t *testing.T) {
	begin := time.Now()
	expired, cancelExpired := context.WithDeadline(context.Background(), begin.Add(-time.Second))
	defer cancelExpired()
	limited, cancelLimited := context.WithDeadline(context.Background(), begin.Add(30*time.Second))
	defer cancelLimited()
	cancelled, cancel := context.WithCancel(limited)
	cancel()

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), begin.Add(30*time.Millisecond))
		defer cancel()
		<-ctx.Done()
		err := failure(ctx, "web1", "state-write", begin, fmt.Errorf("the session was ended: %w", context.DeadlineExceeded))
		var deadline *DeadlineError
		if !errors.As(err, &deadline) {
			t.Fatalf("got %v, want a DeadlineError", err)
		}
		if deadline.Server != "web1" || deadline.Script != "state-write" || deadline.Limit != 30*time.Millisecond {
			t.Errorf("got %+v, want the server web1, the script state-write and the deadline 30ms", deadline)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v, want an error that wraps context.DeadlineExceeded", err)
		}
		for _, part := range []string{"web1", "state-write", "30ms"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("message: got %q, want it to name %q", err.Error(), part)
			}
		}
	})

	lost := &transport.ConnectionLostError{Server: "web1"}
	tests := []struct {
		name  string
		ctx   context.Context //nolint:containedctx // the context is the input of the case
		cause error
		is    error
		lost  bool
	}{
		{name: "lost_connection", ctx: limited, cause: lost, is: lost, lost: true},
		{name: "lost_connection_after_the_deadline", ctx: expired, cause: lost, is: lost, lost: true},
		{name: "cancelled", ctx: cancelled, cause: fmt.Errorf("the session was ended: %w", context.Canceled), is: context.Canceled},
		{name: "closed_connection", ctx: limited, cause: transport.ErrConnectionClosed, is: transport.ErrConnectionClosed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := failure(tt.ctx, "web1", "state-write", begin, tt.cause)
			var deadline *DeadlineError
			if errors.As(err, &deadline) {
				t.Errorf("got the DeadlineError %v, want none", err)
			}
			if !errors.Is(err, tt.is) {
				t.Errorf("got %v, want an error that wraps %v", err, tt.is)
			}
			var found *transport.ConnectionLostError
			if got := errors.As(err, &found); got != tt.lost {
				t.Errorf("lost connection: got %t from errors.As, want %t", got, tt.lost)
			}
			// The cause names the server; the caller of a script names
			// the script.
			if err.Error() != tt.cause.Error() {
				t.Errorf("message: got %q, want the cause as it is, %q", err.Error(), tt.cause.Error())
			}
		})
	}
}

func TestCapture(t *testing.T) {
	t.Run("keeps_a_short_stream", func(t *testing.T) {
		var c capture
		c.fill(strings.NewReader("starshift done\n"))
		if got := string(c.bytes()); got != "starshift done\n" {
			t.Errorf("got %q, want the stream", got)
		}
	})
	t.Run("keeps_the_first_bytes_and_reads_to_the_end", func(t *testing.T) {
		content := bytes.Repeat([]byte("0123456789abcdef"), 3*maxOutput/16)
		reader := bytes.NewReader(content)
		var c capture
		c.fill(reader)
		if got := c.bytes(); !bytes.Equal(got, content[:maxOutput]) {
			t.Errorf("got %d bytes, want the first %d of the stream", len(got), maxOutput)
		}
		if reader.Len() != 0 {
			t.Errorf("got %d bytes left unread, want the stream read to its end", reader.Len())
		}
	})
	t.Run("keeps_what_arrived_before_a_failure", func(t *testing.T) {
		var c capture
		c.fill(io.MultiReader(strings.NewReader("begin"), failing{}))
		if got := string(c.bytes()); got != "begin" {
			t.Errorf("got %q, want what arrived before the failure", got)
		}
	})
}

// failing is a stream whose read fails.
type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the stream failed") }

// input records what was written to it and whether it was closed.
type input struct {
	bytes.Buffer

	closed bool
	fail   bool
}

func (i *input) Write(p []byte) (int, error) {
	if i.fail {
		return 0, errors.New("the far end is closed")
	}
	return i.Buffer.Write(p)
}

func (i *input) Close() error {
	i.closed = true
	return nil
}

// Spec: HST-036
func TestSend(t *testing.T) {
	framed := []byte("value one\x00value two\x00")
	for _, s := range script.Scripts() {
		t.Run(s.Name(), func(t *testing.T) {
			var got input
			send(&got, s.Input(framed))
			if want := s.Text() + string(framed); got.String() != want {
				t.Errorf("input of the session: got %d bytes, want the text followed by the values, %d bytes", got.Len(), len(want))
			}
			if !got.closed {
				t.Errorf("input of the session: got it open, want it closed after the values")
			}
		})
	}
	t.Run("closes_the_input_after_a_write_that_failed", func(t *testing.T) {
		got := input{fail: true}
		send(&got, strings.NewReader("text"))
		if !got.closed {
			t.Errorf("input of the session: got it open, want it closed")
		}
	})
}

func TestSettled(t *testing.T) {
	done := make(chan struct{})
	close(done)
	begin := time.Now()
	settled(done, time.Minute)
	if elapsed := time.Since(begin); elapsed > 10*time.Second {
		t.Errorf("closed channel: got a wait of %s, want none", elapsed)
	}
	begin = time.Now()
	settled(make(chan struct{}), 20*time.Millisecond)
	if elapsed := time.Since(begin); elapsed < 20*time.Millisecond {
		t.Errorf("open channel: got a wait of %s, want the limit of 20ms", elapsed)
	}
}
