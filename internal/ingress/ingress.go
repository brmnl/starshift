// Package ingress holds what starshift does with the shared ingress of a
// server, as docs/design/ingress.md states it: the files of the ingress
// configuration, the creation and the replacement of the ingress
// container, the activation of a generation, the traffic switch through
// the switch module, and the drain.
//
// # The operations
//
// The procedures of a service reach the ingress through the methods of
// Server and through nothing else, so that the mechanism behind them can
// be replaced without a change of its callers (section 4):
//
//   - Settle is the first act of every holder of the server-wide lock
//     (section 4.1): it removes a helper container, replaces the ingress
//     container after an activation with unknown outcome, and refuses an
//     ingress that does not run.
//   - Create creates the ingress of a server that has none (section 7.2).
//   - Attach attaches the ingress container to the ingress network of a
//     project and environment (section 7.5).
//   - Site reads the site record of a project and environment in the live
//     generation, and Pointer the pointer file of a service.
//   - Activate makes one change of the ingress configuration (section
//     4.2).
//   - Switch replaces the pointer file of a service and asks the switch
//     module to load it (section 4.4); Load asks alone.
//   - Drain waits until no request that the ingress admitted to a
//     container is left (section 8).
//   - Probe and Connect make the readiness checks from inside the ingress
//     container (ING-031).
//
// Every change needs the server-wide lock, which the caller takes and
// releases. A method sends a changing request to the engine only after
// the check of the lock, and every file is changed by the fixed scripts,
// which make that check themselves.
//
// # What a method returns
//
// An error is an *UnknownError when the method stopped before its end
// and made no further change, because the connection or the lock was
// lost or an outcome could not be established. It is a *FindingError for
// a condition that the specification names as a finding, and a
// *RejectedError for a configuration that Caddy refused. Every other
// error states a request that the engine answered with an error.
//
// # Not in this package yet
//
// The delivery of files (section 6), operator-defined text, maintenance
// mode, the commands "ingress setup", "ingress upgrade", "ingress remove"
// and "ingress status" (section 7.3 and 7.4), the detachment of a network
// (section 7.5), and the deletion of the directory of a generation, for
// which no fixed script exists: the files of an old generation are
// deleted and its empty directories stay.
package ingress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/ingress/line"
)

// The line of the switch module that this build writes its configuration
// for, the lines that it supports, and the minimum supported version of
// Caddy (docs/spec/06-ingress.md, ING-002). A build holds no version and
// no digest of an image.
const (
	Line         = line.Current
	MinimumCaddy = line.MinimumCaddy
	// Repository is the repository of the image of the project
	// (docs/spec/17-distribution-and-compatibility.md, DST-043).
	Repository = line.Repository
)

// Lines returns the lines that this build supports, in ascending order.
func Lines() []int { return line.Supported() }

// The names and labels of the shared ingress objects
// (docs/spec/00-overview.md, section 4.4; ING-001, ING-006).
const (
	ContainerName = "starshift-ingress"
	HelperName    = "starshift-ingress-helper"
	EdgeNetwork   = "starshift-edge"
	DataVolume    = "starshift-ingress-data"
	ConfigVolume  = "starshift-ingress-config"

	LabelComponent   = "dev.starshift.component"
	LabelHash        = "dev.starshift.config-hash"
	LabelOperation   = "dev.starshift.operation"
	LabelProject     = "dev.starshift.project"
	LabelEnvironment = "dev.starshift.environment"
	ComponentIngress = "ingress"
	ComponentHelper  = "ingress-helper"
)

// The times and limits of the requests to the ingress.
const (
	// requestTimeout is the deadline of one request to the engine that
	// does not stream (HST-038).
	requestTimeout = 30 * time.Second
	// reloadTimeout is the longest wait for the exit status of a reload
	// (ING-016), and confirmTimeout the longest wait for the confirmation
	// of a traffic switch (ING-030).
	reloadTimeout  = 60 * time.Second
	confirmTimeout = 60 * time.Second
	// idleWait is the wait of one request "idle", which the module bounds
	// at 5s (docs/design/ingress.md, section 3.1).
	idleWait = 5 * time.Second
	// moduleTimeout is the deadline of one request to the switch module
	// that does not wait, and the read timeout that wget is given.
	moduleTimeout = 20 * time.Second
	// settleTime is the time after which the start time of a new ingress
	// container must be unchanged, and loadTime the time within which it
	// must have loaded the stored configuration (ING-043).
	settleTime = 5 * time.Second
	loadTime   = 30 * time.Second
	// checkTimeout bounds one check of an image in a helper container.
	checkTimeout = 60 * time.Second
	// pause is the time between two attempts of a request that is
	// repeated.
	pause = time.Second
	// outputLimit is the number of bytes that are kept of each stream of
	// a process in the ingress container.
	outputLimit = 1 << 20
)

// Clock is the time of the package. A deploy.Clock is one.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
	WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
}

// Lock is the lock of the operation on the server. A *lock.Guard is one.
type Lock interface {
	// Check returns nil when the operation may send a changing request to
	// the server.
	Check(ctx context.Context) error
}

// Directory changes the files of the state directory of the server. A
// path is relative to the state directory. The files of the ingress
// configuration are changed under the server-wide lock.
type Directory interface {
	MakeDir(ctx context.Context, path string) error
	WriteFile(ctx context.Context, path string, content []byte) error
	RemoveFile(ctx context.Context, path string) error
}

// Reader reads the state directory of the server. A file or a directory
// that is missing is an error that wraps fs.ErrNotExist.
type Reader interface {
	ReadFile(ctx context.Context, path string) ([]byte, error)
	ReadDir(ctx context.Context, path string) ([]string, error)
}

// Server is the shared ingress of one server as one operation reaches it.
type Server struct {
	// Name names the server in errors.
	Name string
	// Engine is the Docker Engine of the server.
	Engine engine.Engine
	// Lock is the lock of the operation on the server. Every process
	// that a method starts in a container is started after its check,
	// because the engine counts the start of a process as a change. Nil
	// means a command that holds no lock and changes nothing, such as
	// "server check": it then reads only, and asks the switch module for
	// its state and the program for its version.
	Lock Lock
	// Directory changes the state directory, and Reader reads it.
	Directory Directory
	Reader    Reader
	// Clock is the time of every deadline and every pause.
	Clock Clock
	// Operation is the operation identifier.
	Operation string
	// Root is the absolute path of the state directory on the server. The
	// directory of the ingress configuration below it is mounted into the
	// ingress container.
	Root string
	// Auth returns the credentials that a request to the registry of an
	// image carries. Nil means that no request carries credentials.
	Auth func(reference string) engine.RegistryAuth
	// ACME names the certificate authority of a test for the mode auto,
	// which the main file of every generation that the server writes
	// names. Nil means the production directory of Let's Encrypt.
	ACME *ACME
}

// UnknownError reports that a method stopped before its end and made no
// further change on the server.
type UnknownError struct {
	// Server names the server, and Step what was in hand.
	Server string
	Step   string
	// Changed states that a changing request was sent before.
	Changed bool
	// Cause is the error that stopped the method.
	Cause error
}

// Error names the server, the step and the cause.
func (e *UnknownError) Error() string {
	return fmt.Sprintf("ingress of %s: %s: the outcome is not known: %v", e.Server, e.Step, e.Cause)
}

// Unwrap returns the cause.
func (e *UnknownError) Unwrap() error { return e.Cause }

// RejectedError reports a configuration that Caddy refused, at the check
// or when it loaded (ING-016). What is being served is unchanged.
type RejectedError struct {
	// Server names the server.
	Server string
	// Message is the message of Caddy, with file and line where it
	// states them.
	Message string
}

// Error returns the message of Caddy.
func (e *RejectedError) Error() string {
	return fmt.Sprintf("ingress of %s: Caddy rejected the configuration: %s", e.Server, e.Message)
}

// lost reports whether the error of a request shows that the method must
// stop and make no further change: the server cannot be reached any more,
// because the request ended without an answer and not because its own
// deadline passed, or an earlier step stopped already, for example
// because the lock was lost.
func lost(err error) bool {
	var unanswered *engine.NoAnswerError
	var stopped *UnknownError
	return errors.As(err, &stopped) || (errors.As(err, &unanswered) && !errors.Is(err, context.DeadlineExceeded))
}

// Stopped reports whether the error of a method of this package means
// that the caller stops and makes no further change on the server: the
// connection to the server or the lock was lost.
func Stopped(err error) bool { return lost(err) }

// unknown returns the error of a method that stops at a step.
func (s *Server) unknown(step string, changed bool, cause error) *UnknownError {
	return &UnknownError{Server: s.Name, Step: step, Changed: changed, Cause: cause}
}

// deadline returns the context of one request to the engine that does
// not stream.
func (s *Server) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	return s.Clock.WithTimeout(ctx, requestTimeout)
}

// auth returns the credentials of a request to the registry of an image.
func (s *Server) auth(reference string) engine.RegistryAuth {
	if s.Auth == nil {
		return engine.RegistryAuth{}
	}
	return s.Auth(reference)
}

// limited keeps the first bytes of what is written to it, up to a limit,
// and drops the rest.
type limited struct {
	buffer bytes.Buffer
	limit  int
}

// Write keeps what fits and reports every byte as written.
func (l *limited) Write(p []byte) (int, error) {
	if room := l.limit - l.buffer.Len(); room > 0 {
		l.buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// ran is what a process that an exec started in the ingress container
// left behind.
type ran struct {
	code   int
	stdout []byte
	stderr []byte
}

// errNoStatus is the cause of an exec whose exit status could not be
// read: the outcome of its process is unknown (section 3).
var errNoStatus = errors.New("the exit status of the process could not be read")

// exec runs a process in a container and returns its exit status and its
// output. limit bounds the process. The exit status is read from the
// inspection of the exec after its stream ended (F-662). An error means
// that the process may not have run or may still run.
func (s *Server) exec(ctx context.Context, container string, limit time.Duration, keepStdout bool, command ...string) (ran, error) {
	requestCtx, cancel := s.deadline(ctx)
	id, err := s.Engine.ExecCreate(requestCtx, container, engine.ExecSpec{Command: command})
	cancel()
	if err != nil {
		return ran{}, err
	}
	if s.Lock != nil {
		if err := s.Lock.Check(ctx); err != nil {
			return ran{}, s.unknown(stepExec, false, err)
		}
	}
	stdout, stderr := &limited{limit: outputLimit}, &limited{limit: outputLimit}
	streams := engine.Streams{Stdout: io.Discard, Stderr: stderr}
	if keepStdout {
		streams.Stdout = stdout
	}
	requestCtx, cancel = s.Clock.WithTimeout(ctx, limit)
	err = s.Engine.ExecStart(requestCtx, id, streams)
	cancel()
	if err != nil {
		return ran{}, err
	}
	requestCtx, cancel = s.deadline(ctx)
	inspected, err := s.Engine.ExecInspect(requestCtx, id)
	cancel()
	switch {
	case err != nil:
		return ran{}, fmt.Errorf("%w: %w", errNoStatus, err)
	case inspected.ExitCode == nil:
		return ran{}, errNoStatus
	}
	return ran{code: *inspected.ExitCode, stdout: stdout.buffer.Bytes(), stderr: stderr.buffer.Bytes()}, nil
}
