package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Action names what a procedure did for a service. The values are the
// plan actions of the design (section 12, item 4), and ActionStop for a
// stop.
type Action string

// The actions of a procedure.
const (
	// ActionUnchanged means that the service was as wanted.
	ActionUnchanged Action = "unchanged"
	// ActionCreate means that the first container of the service was
	// created.
	ActionCreate Action = "create"
	// ActionReplace means that the container of the service was replaced.
	ActionReplace Action = "replace"
	// ActionRoutes means that only the routes of the service changed: no
	// container was replaced (REL-021).
	ActionRoutes Action = "routes"
	// ActionRecord means that only the record of a stopped service
	// changed, with the removal of its kept container where the
	// definition differs.
	ActionRecord Action = "record"
	// ActionStop means that the service was stopped, or that an
	// interrupted stop was completed.
	ActionStop Action = "stop"
	// ActionRemove means that the service was removed.
	ActionRemove Action = "remove"
)

// Outcome is what a procedure did for a service on a server. It is filled
// as far as the procedure came, also when the procedure returns an error.
type Outcome struct {
	// Action is what the procedure did, or was about to do when it
	// failed.
	Action Action
	// Result is the result of the service for the record of its release:
	// state.ResultDone, state.ResultStopped or state.ResultFailed. It is
	// empty while the procedure has not reached one.
	Result string
	// Current is the current container of the service as the procedure
	// left it, or nil for a service without one.
	Current *state.Container
	// Changed states that the procedure sent a changing request to the
	// server, or made a change of its state directory that was not
	// refused.
	Changed bool
	// Cleared is the number of leftovers that the procedure removed.
	Cleared int
	// KeptLogs are the files of the log tails that the procedure kept,
	// as paths relative to the state directory.
	KeptLogs []string
	// Retirement is the failure of the removal of a container after the
	// service had reached its state: the former container of a service
	// whose new container is current, or the kept container of a stopped
	// service whose definition changed. It does not fail the service; the
	// container is a leftover that the next run removes first (design,
	// section 7.2, rule 3).
	Retirement *exit.StructuredError
	// Warnings holds the warnings of the procedure, which change neither
	// its result nor the exit class: a certificate of the mode auto that
	// is still pending (docs/spec/07-tls-and-request-handling.md,
	// TLS-005).
	Warnings []Warning
}

// Warning is one warning of a procedure: the identifier of its finding
// and its text. Host is the host name of a certificate that is still
// pending, and empty for every other warning.
type Warning struct {
	Code    string
	Message string
	Host    string
}

// run is one run of a procedure for one service.
type run struct {
	server *Server
	target Target
	// release is the release that the errors of the run name, or empty.
	release string
	out     Outcome
	// failing states that the container which is being cleared is a new
	// container that failed: its log tail is told to the watcher of the
	// server, beside being kept.
	failing bool
	// probing is the ingress container from which the readiness of a new
	// container of a service with a route is probed.
	probing *engine.ContainerSummary
}

// begin starts a run for a service after the checks of what the caller
// gave.
func (s *Server) begin(target Target, release string) (*run, error) {
	if err := target.validate(); err != nil {
		return nil, err
	}
	switch {
	case s.Engine == nil || s.Lock == nil || s.Directory == nil || s.Reader == nil || s.Clock == nil:
		return nil, &InputError{Field: "server", Problem: "the engine, the lock, the directory, the reader or the clock is missing"}
	case !state.ValidOperation(s.Operation):
		return nil, &InputError{Field: "operation", Problem: "the operation identifier has not its form"}
	}
	return &run{server: s, target: target, release: release}, nil
}

// unknown returns the error of a run that stops at a step and makes no
// further change.
func (r *run) unknown(step string, cause error) *UnknownError {
	return &UnknownError{Server: r.server.Name, Service: r.target.Name, Step: step, Changed: r.out.Changed, Cause: cause}
}

// allowed asks the lock before a changing request to the engine
// (docs/design/locking.md, section 4). It returns an *UnknownError when
// the request must not be sent.
func (r *run) allowed(ctx context.Context, step string) error {
	if err := r.server.Lock.Check(ctx); err != nil {
		return r.unknown(step, err)
	}
	r.out.Changed = true
	return nil
}

// lostServer reports whether the error of a request shows that the server
// cannot be reached any more: the request ended without an answer, and
// not because its own deadline passed. No further request is sent then
// (docs/spec/02-servers-and-ssh.md, HST-041).
func lostServer(err error) bool {
	var unanswered *engine.NoAnswerError
	return errors.As(err, &unanswered) && !errors.Is(err, context.DeadlineExceeded)
}

// deadline returns the context of one request to the engine that does not
// stream.
func (r *run) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	return r.server.Clock.WithTimeout(ctx, requestTimeout)
}

// list returns the containers that carry the labels.
func (r *run) list(ctx context.Context, labels map[string]string) ([]engine.ContainerSummary, error) {
	ctx, cancel := r.deadline(ctx)
	defer cancel()
	return r.server.Engine.ContainerList(ctx, labels)
}

// inspect returns one container.
func (r *run) inspect(ctx context.Context, id string) (engine.Container, error) {
	ctx, cancel := r.deadline(ctx)
	defer cancel()
	return r.server.Engine.ContainerInspect(ctx, id)
}

// kill sends a signal to a container.
func (r *run) kill(ctx context.Context, id, signal string) error {
	ctx, cancel := r.deadline(ctx)
	defer cancel()
	return r.server.Engine.ContainerKill(ctx, id, signal)
}

// subject is a container that a rule acts on, named by the identifier
// that a create answer or a listing of the same run returned (rule R1).
type subject struct {
	id   string
	name string
	// mayRun states that the container was seen running or restarting,
	// or that its state is not known.
	mayRun bool
}

// subjectOf returns a listed container as the subject of a rule.
func subjectOf(c engine.ContainerSummary) subject {
	return subject{id: c.ID, name: c.Name, mayRun: runs(c.State)}
}

// observation is what a procedure observes of a service: its record and
// its containers (design, section 4.1).
type observation struct {
	// file is the path of the record of the service.
	file string
	// record is the record of the service, or nil when it has none.
	record *state.Service
	// current is the current container: the container that the record
	// names, when it exists (design, section 4.2).
	current *engine.ContainerSummary
	// leftovers are the containers of the service that are not its
	// current container. A task container is none.
	leftovers []engine.ContainerSummary
	// view is what the ingress holds for a service with a route, or nil.
	view *view
}

// observe lists the containers of the service and reads its record. A
// service that has containers and no record is refused.
func (r *run) observe(ctx context.Context) (*observation, error) {
	file, err := r.target.Namespace.ServiceFile(r.target.Name)
	if err != nil {
		return nil, &InputError{Field: "service", Problem: err.Error()}
	}
	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return nil, r.unknown(stepObserve, err)
	default:
		return nil, r.notObserved(exit.Refused, err)
	}
	obs := &observation{file: file}
	data, err := r.server.Reader.ReadFile(ctx, file)
	switch {
	case err == nil:
		record, err := state.DecodeService(file, data)
		if err != nil {
			return nil, fmt.Errorf("the record of %s on %s: %w", r.target.Name, r.server.Name, err)
		}
		obs.record = &record
	case !errors.Is(err, fs.ErrNotExist):
		return nil, r.unknown(stepObserve, err)
	}
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; task {
			continue
		}
		if obs.record != nil && obs.record.Container != nil && obs.record.Container.ID == c.ID {
			obs.current = &c
			continue
		}
		obs.leftovers = append(obs.leftovers, c)
	}
	if obs.record == nil && len(obs.leftovers) > 0 {
		return nil, &MissingRecordError{Server: r.server.Name, Service: r.target.Name, File: file, Containers: len(obs.leftovers)}
	}
	if obs.current != nil {
		r.out.Current = obs.record.Container
	}
	return obs, nil
}

// notObserved returns the error of a request of an observation that the
// engine answered with an error.
func (r *run) notObserved(class exit.Class, err error) *exit.StructuredError {
	observed := "nothing was changed"
	if r.out.Changed {
		observed = "nothing that serves was changed"
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.EngineRequestFailed,
		Message:  "the containers on " + r.server.Name + " could not be observed",
		Scope:    r.scope(),
		Cause:    err.Error(),
		Observed: observed,
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check"},
			{Action: "then run the command again"},
		},
	}
}

// serving states what serves the service: the part of an observed state
// that concerns the current container.
func (obs *observation) serving() string {
	switch {
	case obs.current == nil:
		return "the service has no current container"
	case obs.current.State != engine.StateRunning:
		return fmt.Sprintf("the current container %q is untouched and does not run", obs.current.Name)
	default:
		return fmt.Sprintf("the current container %q is untouched and runs", obs.current.Name)
	}
}

// step tells the watcher of the server that a step of the run begins, and
// returns the function that tells it of the end of the step. limit is the
// timeout of a step that is a wait, or zero.
func (r *run) step(name string, limit time.Duration) func(err error) {
	r.server.tell(Progress{Service: r.target.Name, Step: name, Limit: limit})
	return func(err error) {
		r.server.tell(Progress{Service: r.target.Name, Step: name, Ended: true, Err: err})
	}
}

// write writes the record of the service durably, after the given change
// of what the observation holds. It is the one write that changes the
// current container of a service without a route (design, sections 4.2
// and 3.2). Members of the record that this version does not know are
// kept. When the write is not confirmed, the procedure stops: whether the
// record changed is not known then.
func (r *run) write(ctx context.Context, obs *observation, change func(*state.Service)) error {
	record := state.Service{Format: state.Format, Service: r.target.Name}
	if obs.record != nil {
		record = *obs.record
	}
	change(&record)
	record.Operation = r.server.Operation
	record.Time = r.server.now()
	content, err := record.Encode()
	if err != nil {
		return &InputError{Field: "record", Problem: err.Error()}
	}
	done := r.step(stepRecord, 0)
	if err := r.change(r.server.Directory.WriteFile(ctx, obs.file, content)); err != nil {
		stopped := r.unknown(stepRecord, err)
		done(stopped)
		return stopped
	}
	done(nil)
	obs.record = &record
	r.out.Current = record.Container
	return nil
}

// change notes the outcome of a change of the state directory in the
// outcome of the run and returns the error of the change. The server
// counts as changed unless the error states that nothing was changed.
func (r *run) change(err error) error {
	if err == nil || !nothingChanged(err) {
		r.out.Changed = true
	}
	return err
}

// nothingChanged reports whether the error of a change of the state
// directory states that the file is as it was: the lock was lost or is
// not held, the step lock was not obtained, or the path was refused.
// After every other error the change may have been made.
func nothingChanged(err error) bool {
	var (
		lockLost   *script.LockLostError
		busy       *script.StepLockBusyError
		refused    *script.RefusedError
		lost       *lock.LostError
		notLocked  *lock.NotLockedError
		notCovered *lock.NotCoveredError
	)
	return errors.As(err, &lockLost) || errors.As(err, &busy) || errors.As(err, &refused) ||
		errors.As(err, &lost) || errors.As(err, &notLocked) || errors.As(err, &notCovered)
}
