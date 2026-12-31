package output

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// An invocation without a Run writes the lines of a signal through its
// messages, at every level: the first signal with the note that a second
// one ends starshift at once, and the second in one line that says that
// the state on servers can be incomplete and names the next actions.
//
// Spec: CLI-032
// Spec: CLI-033
func TestMessages_Stopping(t *testing.T) {
	const atOnce = "ending at once; the command changes no server; next: run the command again\n"
	tests := []struct {
		name      string
		event     Event
		operation string
		terminal  bool
		want      string
	}{
		{
			name:  "first_signal",
			event: SignalReceived{Signal: "SIGINT", Count: 1},
			want:  "SIGINT received: stopping in an orderly way; a second signal ends starshift at once\n",
		},
		{
			// An invocation without an operation identifier changes no
			// server.
			name:  "second_signal",
			event: SignalReceived{Signal: "SIGTERM", Count: 2},
			want:  "SIGTERM received again: " + atOnce,
		},
		{
			name:  "second_signal_of_an_operation",
			event: SignalReceived{Signal: "SIGINT", Count: 2}, operation: sampleOperation,
			want: "SIGINT received again: ending at once; the state on servers can be incomplete; operation " + sampleOperation +
				"; next: starshift status, starshift recover, or run the command again\n",
		},
		{
			name:  "limit_of_the_orderly_stop",
			event: StopLimitReached{Limit: 60 * time.Second},
			want:  "the orderly stop did not end within 60s: " + atOnce,
		},
		{
			// The current line of a terminal may hold a question or the
			// keys of the interrupt.
			name:  "first_signal_on_a_terminal",
			event: SignalReceived{Signal: "SIGINT", Count: 1}, terminal: true,
			want: "\nSIGINT received: stopping in an orderly way; a second signal ends starshift at once\n",
		},
		{name: "another_event", event: Notice{Text: "a notice"}, want: ""},
	}
	for _, tt := range tests {
		for _, level := range []Level{Quiet, Normal, Debug} {
			t.Run(tt.name+"/"+level.String(), func(t *testing.T) {
				var stderr bytes.Buffer
				m := NewMessages(&stderr, Settings{Level: level})
				if err := m.Stopping(tt.event, tt.operation, tt.terminal); err != nil {
					t.Fatalf("Stopping: got error %v, want none", err)
				}
				if got := stderr.String(); got != tt.want {
					t.Errorf("standard error: got %q, want %q", got, tt.want)
				}
			})
		}
	}
	t.Run("standard_error_that_cannot_be_written", func(t *testing.T) {
		m := NewMessages(failingStream{}, Settings{})
		if err := m.Stopping(SignalReceived{Signal: "SIGINT", Count: 1}, "", false); err == nil {
			t.Errorf("Stopping: got no error, want the failure of the write")
		}
	})
}

// failingStream is a standard stream that takes nothing.
type failingStream struct{}

func (failingStream) Write([]byte) (int, error) {
	return 0, errors.New("the stream is closed")
}

// A Run states the limit of the orderly stop in one line at every level,
// with the operation identifier and the next actions, and records it in
// the operation log.
//
// Spec: CLI-032
// Spec: CLI-033
func TestRun_StopLimitReached(t *testing.T) {
	var stderr, log bytes.Buffer
	run := NewRun(RunSetup{
		Header: sampleHeader(), Settings: Settings{Level: Quiet, Progress: PlainLines}, Stderr: &stderr, Now: sampleStart,
		Logs: []LogSink{{Name: "log", Writer: &log}},
	})
	run.Emit(StopLimitReached{Limit: 60 * time.Second})
	got := stderr.String()
	if strings.Count(got, "\n") != 1 {
		t.Errorf("standard error: got %q, want one line", got)
	}
	for _, want := range []string{"the orderly stop did not end within 60s", "the state on servers can be incomplete", sampleOperation, "starshift status", "starshift recover", "run the command again"} {
		if !strings.Contains(got, want) {
			t.Errorf("standard error: got %q, want it to name %q", got, want)
		}
	}
	if !strings.Contains(log.String(), "the orderly stop did not end within 60s") {
		t.Errorf("operation log: got %q, want the event of the limit", log.String())
	}
}

// heldAnswer is the standard input of a terminal on which nothing is
// typed. A read reports that the question waits and stays until the test
// lets it go.
type heldAnswer struct {
	waiting chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *heldAnswer) Read([]byte) (int, error) {
	h.once.Do(func() { close(h.waiting) })
	<-h.release
	return 0, io.EOF
}

// A question that waits for its answer ends when its context ends, as it
// does after a signal: nothing is confirmed, the line of the question is
// ended, and the error carries the cause of the context.
//
// Spec: CLI-032
// Spec: CLI-013
func TestAskContext(t *testing.T) {
	t.Run("context_ends_while_the_answer_is_awaited", func(t *testing.T) {
		ended := errors.New("the work was ended")
		ctx, end := context.WithCancelCause(context.Background())
		stdin := &heldAnswer{waiting: make(chan struct{}), release: make(chan struct{})}
		defer close(stdin.release)
		var stderr bytes.Buffer
		go func() {
			<-stdin.waiting
			end(ended)
		}()
		answer, err := AskContext(ctx, sampleConfirmation(), true, stdin, &stderr)
		if answer != AnswerAbsent || answer.Confirms() || !errors.Is(err, ended) {
			t.Errorf("AskContext: got the answer %q and the error %v, want no answer and the cause of the context", answer, err)
		}
		if want := sampleImpact + "Remove these services? [y/N] \n"; stderr.String() != want {
			t.Errorf("standard error: got %q, want %q", stderr.String(), want)
		}
	})
	t.Run("question_of_a_run", func(t *testing.T) {
		// The question that a run asks ends in the same way, and the
		// run records it without an answer.
		ended := errors.New("the work was ended")
		ctx, end := context.WithCancelCause(context.Background())
		stdin := &heldAnswer{waiting: make(chan struct{}), release: make(chan struct{})}
		defer close(stdin.release)
		var stderr, log bytes.Buffer
		run := NewRun(RunSetup{
			Header:   sampleHeader(),
			Settings: Settings{Progress: PlainLines, Interactive: true},
			Stderr:   &stderr,
			Logs:     []LogSink{{Name: "log", Writer: &log}},
			Now:      sampleStart,
		})
		go func() {
			<-stdin.waiting
			end(ended)
		}()
		answer, err := run.Confirm(ctx, sampleConfirmation(), stdin)
		if answer != AnswerAbsent || !errors.Is(err, ended) {
			t.Errorf("Confirm: got the answer %q and the error %v, want no answer and the cause of the context", answer, err)
		}
		events := decodeLog(t, log.String())
		if last := events[len(events)-1]; last.Type != logConfirmation || last.data(t)["answer"] != string(AnswerAbsent) {
			t.Errorf("last event of the operation log: got %s with the data %s, want the confirmation without an answer", last.Type, last.Data)
		}
	})
	t.Run("answer_before_the_context_ends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var stderr bytes.Buffer
		answer, err := AskContext(ctx, sampleConfirmation(), true, strings.NewReader("yes\n"), &stderr)
		if answer != AnswerYes || err != nil {
			t.Errorf("AskContext: got the answer %q and the error %v, want yes", answer, err)
		}
	})
}
