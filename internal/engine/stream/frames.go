package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// The engine sends the two output streams of a process without a terminal
// as frames (F-111): a header of 8 bytes, then the content. The first byte
// of the header names the stream, the next three are zero, and the last
// four hold the length of the content, the highest byte first.
const (
	frameHeader = 8

	frameStdin  = 0
	frameStdout = 1
	frameStderr = 2
	// frameError carries a message of the engine about the stream itself.
	frameError = 3

	// maxFrame is the highest length that a frame may state. The engine
	// writes a frame for each piece that it copies, of some tens of
	// kibibytes at most; a header that states more is not read as a
	// frame, so that 8 bytes of a server never claim memory or time on
	// the operator machine.
	maxFrame = 1 << 20

	// maxStreamMessage is the number of bytes that are kept of a message
	// of the engine about the stream.
	maxStreamMessage = 4 << 10
)

// FrameError reports a stream of frames that cannot be read: a header that
// names no stream, a header that states more than the highest length of a
// frame, or a stream that ends inside a frame. It is the cause of a
// NoAnswerError.
type FrameError struct {
	// Reason states what was found.
	Reason string
}

// Error states the reason.
func (e *FrameError) Error() string {
	return "the stream of the engine is no stream of frames: " + e.Reason
}

// streamError is a message of the engine about a stream, which arrived
// as a frame of its own.
type streamError struct {
	text string
}

func (e *streamError) Error() string {
	return "the engine reported an error in the stream: " + strconv.Quote(e.text)
}

// cutShort returns the error of a copy from a stream that the end of the
// context closes. A stream that is closed reads as its end, so a copy that
// ended without an error once the context had ended may have been cut
// short, and the request then has no complete answer: the error of the
// context is returned. A stream that reached its end just as the context
// ended is also reported so, which leaves its outcome unknown rather than
// complete.
func cutShort(ctx context.Context, err error) error {
	if err == nil {
		return ctx.Err()
	}
	return err
}

// demultiplex reads frames from source until its end and writes the
// content of each to the writer of its stream. It reads a frame in pieces
// and never holds more than one piece, whatever length the header states.
// A source that ends between two frames is complete. An error of a writer
// ends the read and is returned as it is.
func demultiplex(stdout, stderr io.Writer, source io.Reader) error {
	var header [frameHeader]byte
	for {
		if _, err := io.ReadFull(source, header[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return &FrameError{Reason: "it ends inside the header of a frame"}
			}
			return err
		}
		length := binary.BigEndian.Uint32(header[4:])
		if length > maxFrame {
			return &FrameError{Reason: fmt.Sprintf("a header states a frame of %d bytes, more than the %d bytes of the longest frame", length, maxFrame)}
		}
		var target io.Writer
		switch header[0] {
		case frameStdin, frameStdout:
			// The engine marks what a process wrote to its standard
			// output with 1, and with 0 where the process has a terminal
			// device of its own for its input.
			target = stdout
		case frameStderr:
			target = stderr
		case frameError:
			message := make([]byte, min(int(length), maxStreamMessage))
			if _, err := io.ReadFull(source, message); err != nil {
				return &FrameError{Reason: "it ends inside a frame"}
			}
			return &streamError{text: string(message)}
		default:
			return &FrameError{Reason: fmt.Sprintf("a header names the stream %d, which does not exist", header[0])}
		}
		copied, err := io.CopyN(target, source, int64(length))
		if err != nil {
			if errors.Is(err, io.EOF) && copied < int64(length) {
				return &FrameError{Reason: "it ends inside a frame"}
			}
			return err
		}
	}
}
