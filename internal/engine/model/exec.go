package model

import (
	"bytes"
	"context"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// exec is one exec of the model.
type exec struct {
	id        string
	container string
	spec      engine.ExecSpec
	// started states that a request started the process; running that the
	// process runs; exited that it has ended, at exitAt and with code.
	started bool
	running bool
	exited  bool
	never   bool
	// failed states that the process could not be started.
	failed bool
	exitAt time.Time
	code   int
}

// endedBy reports whether the process has ended by a time.
func (e *exec) endedBy(at time.Time) bool {
	return e.exited || (e.running && !e.never && !e.exitAt.After(at))
}

// ExecCreate prepares a process in a container that runs.
func (s *Server) ExecCreate(ctx context.Context, containerID string, spec engine.ExecSpec) (string, error) {
	const request = "ExecCreate"
	if err := s.enter(ctx, request); err != nil {
		return "", err
	}
	defer s.mu.Unlock()
	// An unknown container answers 404, one that does not run or that
	// restarts 409, and an empty command 400 (F-659).
	c, ok := s.lookup(containerID)
	if !ok {
		return "", &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID}
	}
	switch c.state {
	case engine.StateRunning:
	case engine.StateRestarting:
		return "", &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "Container " + c.id + " is restarting, wait until the container is running"}
	default:
		return "", &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "container " + c.id + " is not running"}
	}
	if len(spec.Command) == 0 {
		return "", &engine.ResponseError{Status: 400, Message: "No exec command specified"}
	}
	e := &exec{id: s.newID("exec"), container: c.id, spec: spec}
	s.execs[e.id] = e
	return e.id, nil
}

// ExecStart starts the process of an exec and returns when its streams
// have closed.
func (s *Server) ExecStart(ctx context.Context, id string, streams engine.Streams) error {
	const request = "ExecStart"
	var stdin bytes.Buffer
	if streams.Stdin != nil {
		// An error of the read ends the input of the process, as its end
		// does: the request goes on with the part that was read.
		_, _ = stdin.ReadFrom(streams.Stdin)
	}
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An exec that is unknown or was unregistered answers 404, and a
	// container that does not run 409. An exec that was started before is
	// not refused: the engine writes its message into the standard output
	// of the request, which ends without an error (F-664).
	e, ok := s.execs[id]
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindExec, ID: id}
	}
	c, ok := s.lookup(e.container)
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: id}
	}
	if c.state != engine.StateRunning {
		return &engine.ConflictError{Reason: engine.ConflictNotRunning, Message: "container " + c.id + " is not running"}
	}
	if e.started {
		state := " has already run"
		if e.running {
			state = " is already running"
		}
		return writeOutput(request, streams, ExecResult{Stdout: []byte("exec command " + e.id + state + "\r\n")})
	}
	if c.program.Exec == nil {
		return &NotModelledError{Request: request, Case: "the image of the container scripts no process for an exec"}
	}
	result := c.program.Exec(e.spec.Command, stdin.Bytes())
	e.started, e.running = true, true
	e.never, e.failed = result.Never, result.NotStarted
	e.exitAt = s.clock.Now().Add(result.After)
	e.code = result.Code

	for {
		// The record of the exec went with its container: the process
		// was killed and its stream has ended (F-663, F-665).
		if _, registered := s.execs[e.id]; !registered {
			return nil
		}
		// The daemon sets the exit status before it closes the streams
		// of the exec (F-662).
		if e.exited {
			return writeOutput(request, streams, result)
		}
		// The next event is the end of the process of the exec, or the
		// end of the process of the container, whichever comes first.
		var next time.Time
		var due bool
		if !e.never {
			next, due = e.exitAt, true
		}
		if c.state == engine.StateRunning && c.exitDue && (!due || c.exitAt.Before(next)) {
			next, due = c.exitAt, true
		}
		limit, limited := s.clock.deadline(ctx)
		switch {
		case due && (!limited || !next.After(limit)):
			s.clock.advanceTo(next)
		case limited:
			// The process is not ended when its client is gone
			// (F-516): it runs on, and its output is lost.
			s.clock.advanceTo(limit)
			return &engine.NoAnswerError{Request: request, Err: context.DeadlineExceeded}
		default:
			return ErrNoEnd
		}
		s.settle()
	}
}

// writeOutput copies what the process of an exec wrote to the streams of
// its client.
func writeOutput(request string, streams engine.Streams, result ExecResult) error {
	if streams.Stdout != nil {
		if _, err := streams.Stdout.Write(result.Stdout); err != nil {
			return &engine.NoAnswerError{Request: request, Err: err}
		}
	}
	if streams.Stderr != nil {
		if _, err := streams.Stderr.Write(result.Stderr); err != nil {
			return &engine.NoAnswerError{Request: request, Err: err}
		}
	}
	return nil
}

// ExecInspect returns the state of an exec.
func (s *Server) ExecInspect(ctx context.Context, id string) (engine.Exec, error) {
	if err := s.enter(ctx, "ExecInspect"); err != nil {
		return engine.Exec{}, err
	}
	defer s.mu.Unlock()
	e, ok := s.execs[id]
	// The record of an exec that has exited stays for at least 5 minutes
	// and only while its container exists (F-663). The model drops it
	// after the shortest time. An exec without a record answers 404
	// (F-665).
	if ok && e.exited && !s.clock.Now().Before(e.exitAt.Add(execRecordTime)) {
		delete(s.execs, id)
		ok = false
	}
	if !ok {
		return engine.Exec{}, &engine.NotFoundError{Kind: engine.KindExec, ID: id}
	}
	// The exit status is null until the process has exited (F-662).
	inspected := engine.Exec{ID: e.id, Running: e.running, Started: e.started && !e.failed}
	if e.exited {
		code := e.code
		inspected.ExitCode = &code
	}
	return inspected, nil
}
