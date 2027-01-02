package stream

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// multiplexed is the media type of an answer that carries the two output
// streams as frames (F-111, F-660).
const multiplexed = "application/vnd.docker.multiplexed-stream"

// ExecCreate prepares a process in a container that runs.
func (e *Engine) ExecCreate(ctx context.Context, containerID string, spec engine.ExecSpec) (string, error) {
	if containerID == "" {
		return "", missing(objectContainer, containerID)
	}
	ctx, c, err := e.begin(ctx, "ExecCreate")
	if err != nil {
		return "", err
	}
	defer c.end()
	result, err := e.client.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		Cmd:          spec.Command,
		User:         spec.User,
		WorkingDir:   spec.WorkingDir,
		AttachStdin:  spec.Stdin,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return "", c.fail(ctx, err, expectation{
			missing:   []subject{{objectContainer, containerID}},
			conflicts: []engine.ConflictReason{engine.ConflictNotRunning},
		})
	}
	return result.ID, nil
}

// ExecStart starts the process of an exec and copies its streams until
// they close. The request takes over its connection (F-660): its stream
// stays open until the output of the process has ended or the context has
// ended, and is closed then.
//
// What the engine finds out after it has taken over the connection is no
// error answer. For an exec that was started before, the engine answers
// as for a first start and writes its message into the output, as a frame
// of the standard output, which nothing tells apart from output of the
// process (F-664): the request then ends without an error.
func (e *Engine) ExecStart(ctx context.Context, id string, streams engine.Streams) error {
	if id == "" {
		return missing(objectExec, id)
	}
	ctx, c, err := e.begin(ctx, "ExecStart")
	if err != nil {
		return err
	}
	defer c.end()
	attached, err := e.client.ExecAttach(ctx, id, client.ExecAttachOptions{})
	if err != nil {
		return c.fail(ctx, err, expectation{
			// An exec whose container is gone is answered with the
			// identifier of the exec in the place of the container.
			missing:   []subject{{objectExec, id}, {objectContainer, id}},
			conflicts: []engine.ConflictReason{engine.ConflictNotRunning, engine.ConflictAlreadyStarted},
		})
	}
	// The library ties the connection to the context only until the
	// engine has answered. From here on this function does: the end of
	// the context closes the stream, which ends the copies below.
	stop := context.AfterFunc(ctx, c.end)
	defer stop()
	if mediaType, _ := attached.MediaType(); mediaType != multiplexed {
		return c.noAnswer(ctx, &FrameError{Reason: fmt.Sprintf("the engine answered with the media type %s", strconv.Quote(mediaType))})
	}

	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if streams.Stdin == nil {
			return
		}
		// The process reads the end of its input when the direction to
		// the engine ends. An error of the copy shows as the end of the
		// output below.
		_, _ = io.Copy(attached.Conn, streams.Stdin)
		_ = attached.CloseWrite()
	}()
	stdout, stderr := streams.Stdout, streams.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	err = cutShort(ctx, demultiplex(stdout, stderr, attached.Reader))
	// The stream is closed before the copy of the input is waited for: a
	// write to a closed stream fails, so the copy ends with the next
	// bytes of the input or at its end. An input that can be closed is
	// closed, which ends a read that waits for the next bytes: a person
	// who types nothing does not hold the request up. The wait is bounded
	// by the context: a copy that still waits for its reader then ends
	// when the reader returns.
	c.end()
	if input, closes := streams.Stdin.(io.Closer); closes {
		// What the input was read for has ended, whatever its end states.
		_ = input.Close()
	}
	select {
	case <-sent:
	case <-ctx.Done():
	}
	if err != nil {
		return c.noAnswer(ctx, err)
	}
	return nil
}

// ExecInspect returns the state of an exec. The library returns the exit
// status as a number and not as the nullable number of the engine
// (F-662), so an exec that has not ended and one that ended with the
// status 0 look the same there. The process identifier tells them apart:
// the engine sets it when the process starts. An exit status other than 0
// is one in every case.
func (e *Engine) ExecInspect(ctx context.Context, id string) (engine.Exec, error) {
	if id == "" {
		return engine.Exec{}, missing(objectExec, id)
	}
	ctx, c, err := e.begin(ctx, "ExecInspect")
	if err != nil {
		return engine.Exec{}, err
	}
	defer c.end()
	result, err := e.client.ExecInspect(ctx, id, client.ExecInspectOptions{})
	if err != nil {
		return engine.Exec{}, c.fail(ctx, err, expectation{missing: []subject{{objectExec, id}}})
	}
	inspected := engine.Exec{ID: result.ID, Running: result.Running, Started: result.PID != 0}
	if !result.Running && (result.PID != 0 || result.ExitCode != 0) {
		inspected.ExitCode = &result.ExitCode
	}
	return inspected, nil
}
