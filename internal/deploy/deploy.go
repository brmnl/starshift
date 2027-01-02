// Package deploy holds the procedures that change one application service
// on one server, as docs/design/design.md, section 5, states them: the
// replacement of the container of a service with a route, start-first
// (section 5.1), and of a service without a route, start-first (section
// 5.2) and stop-first (section 5.3), and the stop and the removal of a
// service without a route (section 5.6). It holds what a deployment does for a
// stateful service on its server: the creation of section 5.4, and nothing
// for a service that exists. On top of them it holds the run of a release
// on one server with its release record (section 7), and the retention of
// a server.
//
// # What a procedure does
//
// A procedure converges a service towards a wanted state from what it
// observes. Nothing records how far a run came: a procedure that runs
// after an interruption starts with the observation and continues from
// whatever is there (design, section 5.7). Its steps follow the rules for
// every request of the design, section 4.3, and each rule is written once
// in this package: the removal of a leftover (R2), the creation of a
// container with its start and its readiness check (R3), and the
// retirement of a container that is no longer current (R4). The current
// container of a service changes only by one durable write of its record.
//
// # How a procedure reaches a server
//
// A procedure reaches a server through the fields of Server and through
// nothing else: the engine interface, the changes of the state directory
// that the fixed scripts make, the reader of the state directory, the
// check of the lock and the clock. It starts no program and opens no file
// and no connection. It asks the lock before every changing request to the
// engine; a fixed script makes the check of the lock itself.
//
// # What a procedure returns
//
// A procedure returns an Outcome and an error. The error is an
// *exit.StructuredError when the service has failed or the procedure was
// refused, with the exit class that the failure leads to on its own. It is
// an *UnknownError when the procedure stopped before its end and made no
// further change on the server, because the connection, the lock or a
// change of the state directory was lost. A missing or unreadable record
// and a wrong input have error types of their own.
//
// # The run of a release on one server
//
// A deployment or a rollback makes these steps on each server, under the
// lock that it holds there:
//
//   - Records reads the release records: the newest record, by which a
//     command decides whether it continues a release, and the current
//     release. A rollback calls Past in its place, which reads every
//     record: the record that it restores from can lie below the record
//     of the current release.
//   - Compare observes one service and states what Deploy would do for
//     it. A server on which the plan holds no change takes no part in the
//     run and gets no record (Plan.Unchanged).
//   - CompareStateful observes one stateful service and states what
//     DeployStateful would do for it, with the checks of the preflight
//     phase for a service that will be created.
//   - Open writes the pending release record before the first change, in
//     the prepare phase. A pending record of another release is closed
//     first, and a pending record of the release itself is taken over.
//   - Rollout.Prepare handles the stateful services, each by
//     DeployStateful: a missing one is created before any application
//     service is touched, and every other one is left as it is.
//   - Rollout.Run handles the selected services one after another in the
//     order of their dependencies, each by Deploy, and closes the record
//     as succeeded or failed. Rollout.NotStarted closes the record of a
//     server that the run does not reach.
//   - Retain deletes the release records and the kept log tails beyond
//     the retention limits, in the finalise phase.
//
// Before the run of a server, a command observes the networks of the
// project with Networks and makes sure with ImageHeld and PullImage that
// the server holds the images of the run; after Open it creates the
// default network with CreateNetworks where the server holds none
// (docs/spec/11-networking.md, NET-002; docs/spec/03-build-and-images.md,
// IMG-042).
//
// Nothing records how far a run came. A run after an interruption reads
// the records and observes the services as a first run does, finds the
// pending record of the interrupted run, and continues from what is there
// (design, sections 5.7 and 8).
//
// # The run of a task container
//
// The command "run" creates one container for a task or an ad hoc command
// and starts it once (design, section 9.1). TaskBase reads the image of
// the base service, StartTask creates and starts the container under the
// lock, and AwaitTask waits for its end without the lock; FindTask,
// CancelTask and RemoveTask act on an earlier run by its run identifier.
// The file task.go states the order.
//
// # The removal of what was deployed
//
// The command "remove" removes each service in its scope with Remove and
// then, by the steps of the file removal.go, the task containers, the
// networks, the images and the files of the state directory (design,
// section 9.2). Survey is its observation, and that of the commands that
// only show what a server holds.
//
// # Not in this package yet
//
// Of a service with a route (file routed.go): the stop-first replacement
// (section 5.3), the stop and the removal (section 5.6), and the
// withdrawal of its routes. The
// update of a stateful service (section 5.5) with "service start" and
// "service restart" of one, the check for a second instance of a stateful
// service on another server (docs/design/locking.md, section 6), the
// check of the volume paths that an image declares (section 5.4, step 2),
// the check that the source of a bind mount exists, the files of a
// container (R3, step 3), the removal of a service that is no longer
// declared within a run, the hook entries of a command (design, section
// 7.1), and the retention of images (section 7.2, rule 5). The phases of a
// command across its servers are in package operation. Of a task: the
// files of its container, an interactive run with a terminal, and output
// while the task runs, for which the engine interface has no request.
//
// # When the work of the invocation ends
//
// A signal and the limit of the option --timeout end the context of the
// work of an invocation (package stop). A procedure then stops in an
// orderly way (design, section 7.2, rule 4): Rollout.Prepare and
// Rollout.Run begin no further service, and Deploy and DeployStateful
// bring the service in hand to a defined end. No request that was sent
// and no write of the state directory is cut off by the end of that
// context: each has a deadline of its own. Only a wait and a transfer end
// with it.
package deploy

import (
	"context"
	"crypto/rand"
	"io"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/ingress"
)

// Clock is the time of a procedure. Every deadline and every pause of a
// procedure comes from it, so that a test moves the time itself.
type Clock interface {
	// Now returns the time.
	Now() time.Time
	// Sleep waits for d. It returns nil after the full time and the cause
	// of the end of ctx otherwise.
	Sleep(ctx context.Context, d time.Duration) error
	// WithTimeout returns a context that ends after d, with the cause
	// context.DeadlineExceeded. The returned function releases the
	// deadline and must be called.
	WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
}

// Lock is the lock of the operation on one server. A *lock.Guard is one.
type Lock interface {
	// Check returns nil when the operation may send a changing request to
	// the server: it holds its locks there. A nil result proves nothing
	// about requests that were sent earlier.
	Check(ctx context.Context) error
}

// Directory changes the files of the state directory of one server for
// the operation. Every change is durable and is made only after the check
// of every file change (docs/design/locking.md, section 5). A path is
// relative to the state directory. A *lock.Guard is one, and so is a
// script.Directory.
type Directory interface {
	// MakeDir creates the directory and every missing directory on the
	// way to it. A directory that exists is left as it is.
	MakeDir(ctx context.Context, path string) error
	// WriteFile creates the file or replaces it as a whole.
	WriteFile(ctx context.Context, path string, content []byte) error
	// RemoveFile deletes the file. A file that is missing counts as
	// deleted.
	RemoveFile(ctx context.Context, path string) error
	// RemoveDirectory deletes the directory of the state of a project and
	// environment with everything in it, the holder file of its lock
	// among them. A directory that is missing counts as deleted.
	RemoveDirectory(ctx context.Context, path string) error
}

// Reader reads the state directory of one server. A path is relative to
// the state directory. A file or a directory that is missing is an error
// that wraps fs.ErrNotExist. A script.Reader is one: it reads through the
// fixed scripts, so that every read of a procedure is a request to the
// server like every other.
type Reader interface {
	// ReadFile returns the content of a file.
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// ReadDir returns the names of the entries of a directory.
	ReadDir(ctx context.Context, path string) ([]string, error)
}

// Server is one server as a procedure reaches it, for one operation.
type Server struct {
	// Name names the server in errors.
	Name string
	// Engine is the Docker Engine of the server.
	Engine engine.Engine
	// Lock is the lock of the operation on the server.
	Lock Lock
	// Directory changes the state directory of the server.
	Directory Directory
	// Reader reads the state directory of the server.
	Reader Reader
	// Clock is the time of the procedures.
	Clock Clock
	// Epoch ties Clock to the clock of the server. Every time that a
	// procedure writes into the state directory is a time of the clock of
	// the server (REL-004). The zero value means that Clock is that clock.
	Epoch Epoch
	// Operation is the operation identifier. Every container and every
	// record that a procedure writes carries it.
	Operation string
	// Watch is told of the work on a service and of its steps while a
	// procedure runs, each when it begins and when it ends. Nil means that
	// nothing is told. It is called by the goroutine of the procedure.
	Watch func(Progress)
	// Auth returns the credentials that a pull of the image with a
	// reference carries: those that the configuration declares for the
	// registry of the image, or the zero value
	// (docs/spec/03-build-and-images.md, IMG-031). Nil means that no pull
	// carries credentials.
	Auth func(reference string) engine.RegistryAuth
	// Paths looks the sources of bind mounts up on the server. Nil means
	// that they are neither looked up nor resolved.
	Paths Paths
	// Ingress is the shared ingress of the server, and Wide its
	// server-wide lock. A procedure needs both for a service with a
	// route and for no other service.
	Ingress *ingress.Server
	Wide    ServerWide

	// random is the source of the suffix of a container name. Nil means
	// the random source of the system. Only the tests of this package set
	// it.
	random io.Reader
}

// Epoch is one moment on two clocks: the time that the clock of a server
// showed, and the time that the clock of the procedures showed then. A
// later time of the server follows from it by the time that has passed
// on the clock of the procedures since.
type Epoch struct {
	// Server is the time on the clock of the server.
	Server time.Time
	// Local is the time of Server.Clock at that moment. The zero time
	// means that no moment was read.
	Local time.Time
}

// Progress is what a procedure tells while it works: the begin or the
// end of the work on a service, or of one of its steps. A command shows
// it as progress and records it in its operation log.
type Progress struct {
	// Service is the name of the service.
	Service string
	// Step names the step, with the step names of the operation log
	// (docs/spec/15-cli-and-output.md, CLI-025). It is empty for the work
	// on the service as a whole.
	Step string
	// Limit is the timeout that bounds a step that is a wait, or zero.
	Limit time.Duration
	// Ended states that the step, or the work on the service, has ended.
	Ended bool
	// Result is the result of the service whose work has ended, as its
	// release record holds it. It is empty for a step, and for a service
	// whose procedure stopped without a result.
	Result string
	// Err is the error with which a step ended, or nil. An *UnknownError
	// means that the result of the step was not received.
	Err error
	// Output holds the last lines of the output of a new container that
	// failed, as the container wrote them and with the timestamps of the
	// engine, and Container the name of that container
	// (docs/spec/14-operations.md, OPR-028). A command shows the lines
	// with the secret values that it knows replaced. Both are empty for
	// every other progress.
	Output    []byte
	Container string
}

// auth returns the credentials that a pull of an image carries.
func (s *Server) auth(reference string) engine.RegistryAuth {
	if s.Auth == nil {
		return engine.RegistryAuth{}
	}
	return s.Auth(reference)
}

// tell tells the watcher of the server of a progress.
func (s *Server) tell(p Progress) {
	if s.Watch != nil {
		s.Watch(p)
	}
}

// The times and limits of the procedures.
const (
	// requestTimeout is the deadline of one request to the engine that
	// does not stream (docs/spec/02-servers-and-ssh.md, HST-038). A forced
	// removal ends within it: the daemon waits at most 10 s and a further
	// 2 s for the end of the process (F-658).
	requestTimeout = 30 * time.Second
	// readyPause is the time between two observations of a container that
	// is not ready yet.
	readyPause = time.Second
	// removeAttempts is the number of attempts after which a removal that
	// was not confirmed fails (design, rule R2), and removePause the time
	// between two attempts.
	removeAttempts = 3
	removePause    = time.Second
	// logTail is the number of lines of a kept log tail (design, section
	// 3.3).
	logTail = 200
)

// entropy returns the source of the suffix of a container name.
func (s *Server) entropy() io.Reader {
	if s.random != nil {
		return s.random
	}
	return rand.Reader
}

// SystemClock is the Clock of the product: the time of the system.
type SystemClock struct{}

var _ Clock = SystemClock{}

// Now returns the time of the system.
func (SystemClock) Now() time.Time { return time.Now() }

// Sleep waits for d or until ctx ends, whichever comes first.
func (SystemClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// WithTimeout returns a context that ends after d.
func (SystemClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}
