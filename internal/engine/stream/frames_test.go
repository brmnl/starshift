package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// header returns the header of a frame that states the given length.
func header(stream byte, length uint32) string {
	return string(binary.BigEndian.AppendUint32([]byte{stream, 0, 0, 0}, length))
}

func TestDemultiplex(t *testing.T) {
	long := strings.Repeat("x", 70_000)
	tests := []struct {
		name   string
		input  string
		stdout string
		stderr string
		// reason is a part of the reason of the FrameError, or empty for
		// a stream that is read to its end.
		reason string
	}{
		{name: "empty"},
		{name: "one_frame", input: frame(frameStdout, "out\n"), stdout: "out\n"},
		{name: "both_streams", input: frame(frameStdout, "a") + frame(frameStderr, "b") + frame(frameStdout, "c"), stdout: "ac", stderr: "b"},
		{name: "frame_without_content", input: frame(frameStdout, "") + frame(frameStderr, "e"), stderr: "e"},
		{name: "standard_input_as_output", input: frame(frameStdin, "tty"), stdout: "tty"},
		{name: "frame_longer_than_one_piece", input: frame(frameStdout, long), stdout: long},
		{name: "frame_of_the_highest_length", input: frame(frameStderr, strings.Repeat("y", maxFrame)), stderr: strings.Repeat("y", maxFrame)},
		{name: "header_above_the_limit", input: frame(frameStdout, "kept") + header(frameStdout, maxFrame+1) + "x", stdout: "kept", reason: "more than"},
		{name: "header_of_four_gibibytes", input: header(frameStdout, 0xffffffff), reason: "more than"},
		{name: "cut_header", input: frame(frameStdout, "kept") + header(frameStderr, 3)[:5], stdout: "kept", reason: "inside the header"},
		{name: "cut_content", input: header(frameStdout, 10) + "half", stdout: "half", reason: "inside a frame"},
		{name: "unknown_stream", input: frame(7, "content"), reason: "the stream 7"},
		{name: "text_that_is_no_frame", input: "HTTP/1.1 200 OK\r\n\r\n", reason: "more than"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := demultiplex(&stdout, &stderr, strings.NewReader(test.input))
			var broken *FrameError
			switch {
			case test.reason == "" && err != nil:
				t.Errorf("demultiplex: got %v, want no error", err)
			case test.reason != "" && (!errors.As(err, &broken) || !strings.Contains(broken.Reason, test.reason)):
				t.Errorf("demultiplex: got %v, want a FrameError whose reason holds %q", err, test.reason)
			}
			if stdout.String() != test.stdout || stderr.String() != test.stderr {
				t.Errorf("output: got %d and %d bytes, want %d and %d", stdout.Len(), stderr.Len(), len(test.stdout), len(test.stderr))
			}
		})
	}
}

// A message of the engine about the stream ends the read with that
// message, of which a bounded part is kept.
func TestDemultiplex_MessageOfTheEngine(t *testing.T) {
	var stdout bytes.Buffer
	err := demultiplex(&stdout, io.Discard, strings.NewReader(frame(frameStdout, "before")+frame(frameError, strings.Repeat("m", 3*maxStreamMessage))+frame(frameStdout, "after")))
	var told *streamError
	if !errors.As(err, &told) || len(told.text) != maxStreamMessage {
		t.Errorf("demultiplex: got %v, want the message of the engine, cut to %d bytes", err, maxStreamMessage)
	}
	if stdout.String() != "before" {
		t.Errorf("output: got %q, want what came before the message", stdout.String())
	}
}

// failing is a writer that fails.
type failing struct {
	err error
}

func (f failing) Write([]byte) (int, error) { return 0, f.err }

// An error of a writer and an error of the source end the read and are
// returned as they are.
func TestDemultiplex_Errors(t *testing.T) {
	cause := errors.New("the writer is full")
	if err := demultiplex(failing{cause}, io.Discard, strings.NewReader(frame(frameStdout, "content"))); !errors.Is(err, cause) {
		t.Errorf("demultiplex with a writer that fails: got %v, want the error of the writer", err)
	}
	lost := errors.New("the connection ended")
	if err := demultiplex(io.Discard, io.Discard, iotest.ErrReader(lost)); !errors.Is(err, lost) {
		t.Errorf("demultiplex with a source that fails: got %v, want the error of the source", err)
	}
	source := io.MultiReader(strings.NewReader(header(frameStdout, 100)+"part"), iotest.ErrReader(lost))
	if err := demultiplex(io.Discard, io.Discard, source); !errors.Is(err, lost) {
		t.Errorf("demultiplex with a source that fails inside a frame: got %v, want the error of the source", err)
	}
}

// limited is a writer that counts what it receives and the longest piece.
type limited struct {
	total   int
	longest int
}

func (l *limited) Write(p []byte) (int, error) {
	l.total += len(p)
	l.longest = max(l.longest, len(p))
	return len(p), nil
}

// FuzzDemultiplex reads arbitrary bytes as a stream of frames. Whatever
// the bytes are, the read ends, writes no more than it was given, never
// passes on a piece above the highest length of a frame, ends with one of
// its own errors, and gives the same result when the bytes arrive one at
// a time.
func FuzzDemultiplex(f *testing.F) {
	for _, seed := range []string{
		"",
		frame(frameStdout, "out\n"),
		frame(frameStdout, "a") + frame(frameStderr, "b") + frame(frameStdin, "c"),
		frame(frameError, "error from the daemon in the stream"),
		header(frameStdout, 0xffffffff),
		header(frameStdout, maxFrame+1) + "x",
		header(frameStderr, 10) + "half",
		frame(frameStdout, "kept") + header(frameStderr, 3)[:5],
		frame(9, "content"),
		"HTTP/1.1 101 UPGRADED\r\n\r\n",
		"exec command 0d3f has already run\r\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		var stdout, stderr bytes.Buffer
		var counter limited
		err := demultiplex(io.MultiWriter(&stdout, &counter), io.MultiWriter(&stderr, &counter), bytes.NewReader(input))
		var broken *FrameError
		var told *streamError
		if err != nil && !errors.As(err, &broken) && !errors.As(err, &told) {
			t.Errorf("demultiplex: got the error %v, want none, a FrameError or a message of the engine", err)
		}
		if counter.total > len(input) {
			t.Errorf("output: got %d bytes from an input of %d bytes, want no more than the input", counter.total, len(input))
		}
		if counter.longest > maxFrame {
			t.Errorf("output: got a piece of %d bytes, want none above %d", counter.longest, maxFrame)
		}
		var slowOut, slowErr bytes.Buffer
		slow := demultiplex(&slowOut, &slowErr, iotest.OneByteReader(bytes.NewReader(input)))
		if (err == nil) != (slow == nil) || !bytes.Equal(stdout.Bytes(), slowOut.Bytes()) || !bytes.Equal(stderr.Bytes(), slowErr.Bytes()) {
			t.Errorf("demultiplex of the bytes one at a time: got %v with %d and %d bytes, want %v with %d and %d bytes",
				slow, slowOut.Len(), slowErr.Len(), err, stdout.Len(), stderr.Len())
		}
	})
}

// A stream that the end of the context closes reads as its end, as the
// channel of an SSH connection does. The copy is then reported as cut
// short by the deadline, not as complete.
//
// Spec: HST-038
func TestCutShort(t *testing.T) {
	ended, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ended.Done()
	running, stop := context.WithCancel(context.Background())
	defer stop()
	closed := strings.NewReader(header(frameStdout, 6) + "first\n")
	failed := errors.New("the stream failed")
	tests := []struct {
		name  string
		ended bool
		err   error
		want  error
	}{
		{"closed_at_the_deadline", true, demultiplex(io.Discard, io.Discard, closed), context.DeadlineExceeded},
		{"error_at_the_deadline", true, failed, failed},
		{"end_before_the_deadline", false, nil, nil},
		{"error_before_the_deadline", false, failed, failed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := running
			if test.ended {
				ctx = ended
			}
			if got := cutShort(ctx, test.err); !errors.Is(got, test.want) || (test.want == nil && got != nil) {
				t.Errorf("cutShort: got %v, want %v", got, test.want)
			}
		})
	}
}
