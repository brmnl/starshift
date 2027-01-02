package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
)

// The rules for every request of the design, section 4.3. Each function
// returns nil, an *UnknownError when the procedure must stop, or a
// *failure that the procedure gives its exit class.

// clearAll removes every leftover of the service (rule R2), before
// anything else is done for the service (design, invariant 2).
func (r *run) clearAll(ctx context.Context, obs *observation) error {
	for _, leftover := range obs.leftovers {
		if _, err := r.clear(ctx, subjectOf(leftover)); err != nil {
			return err
		}
		r.out.Cleared++
	}
	obs.leftovers = nil
	return nil
}

// clear removes a container that is not wanted: a leftover, or a new
// container that failed (rule R2). It returns the file of the kept log
// tail, or the empty string when none was kept.
func (r *run) clear(ctx context.Context, c subject) (kept string, err error) {
	// Step 1. A container that runs gets its stop signal and its stop
	// timeout. Nothing is relied on from this step.
	if c.mayRun {
		inspected, err := r.inspect(ctx, c.id)
		switch {
		case err == nil && runs(inspected.State):
			if _, err := r.stop(ctx, inspected); err != nil {
				return "", err
			}
		case lostServer(err):
			return "", r.unknown(stepStop, err)
		}
	}
	// Step 2. The log tail is kept before the removal. A refusal does not
	// delay the removal (F-674, F-675).
	kept = r.keepLog(ctx, c)
	// Step 3. The forced removal is the barrier.
	return kept, r.remove(ctx, c)
}

// stop sends a container its stop signal and waits for its exit, at most
// for its stop timeout (rule R4, steps 3 and 4). It reports whether the
// container is known not to run afterwards.
func (r *run) stop(ctx context.Context, c engine.Container) (exited bool, err error) {
	done := r.step(stepStop, c.StopTimeout)
	exited, err = r.signalAndWait(ctx, c)
	done(err)
	return exited, err
}

// signalAndWait makes the requests of stop.
func (r *run) signalAndWait(ctx context.Context, c engine.Container) (exited bool, err error) {
	// The stop signal of a container is that of its configuration, or
	// SIGTERM when it names none (F-521).
	signal := c.StopSignal
	if signal == "" {
		signal = engine.SignalTerminate
	}
	if err := r.allowed(ctx, stepStop); err != nil {
		return false, err
	}
	err = r.kill(ctx, c.ID, signal)
	var missing *engine.NotFoundError
	var conflict *engine.ConflictError
	switch {
	case err == nil:
	case lostServer(err):
		return false, r.unknown(stepStop, err)
	case errors.As(err, &missing), errors.As(err, &conflict):
		// The container is gone, or it does not run (F-672).
		return true, nil
	}
	timeout := c.StopTimeout
	if timeout <= 0 {
		timeout = requestTimeout
	}
	return r.wait(ctx, c.ID, timeout)
}

// wait waits until a container does not run, at most for the given time.
// It reports whether the exit was observed. When the time passes, only
// the observation has ended (F-512).
func (r *run) wait(ctx context.Context, id string, limit time.Duration) (exited bool, err error) {
	ctx, cancel := r.server.Clock.WithTimeout(ctx, limit)
	defer cancel()
	_, err = r.server.Engine.ContainerWait(ctx, id)
	switch {
	case err == nil:
		return true, nil
	case lostServer(err):
		return false, r.unknown(stepStop, err)
	default:
		return false, nil
	}
}

// keepLog stores the last lines of the log of a container in the state
// directory, before the container is removed (rule R2, step 2). It
// returns the file, or the empty string when nothing was kept: the log
// cannot be read, it is empty, or the file was not written. None of these
// delays the removal: a lost lock or a lost connection is found by the
// request that follows.
func (r *run) keepLog(ctx context.Context, c subject) string {
	requestCtx, cancel := r.deadline(ctx)
	tail, err := r.server.Engine.ContainerLogs(requestCtx, c.id, logTail)
	cancel()
	if err != nil || len(tail) == 0 {
		return ""
	}
	if r.failing {
		// The error of a container that failed shows its output
		// (OPR-028), also where the file of the tail is not written.
		r.server.tell(Progress{Service: r.target.Name, Output: tail, Container: c.name})
	}
	file, err := r.target.Namespace.LogFile(r.server.now(), r.target.Name, c.id)
	if err != nil {
		return ""
	}
	if err := r.change(r.server.Directory.WriteFile(ctx, file, tail)); err != nil {
		return ""
	}
	r.out.KeptLogs = append(r.out.KeptLogs, file)
	return file
}

// remove removes a container with force and with its anonymous volumes
// (rule R2, step 3). One request kills and removes, and its answer means
// that the container is gone (F-658). A container that does not exist
// counts as removed (F-656). Every other answer, among them a removal
// that is already in progress (F-657), is followed by a further attempt.
// A removal that is not confirmed after three attempts fails.
func (r *run) remove(ctx context.Context, c subject) error {
	done := r.step(stepRemove, 0)
	err := r.removeForced(ctx, c)
	done(err)
	return err
}

// removeForced makes the attempts of remove.
func (r *run) removeForced(ctx context.Context, c subject) error {
	var last error
	for attempt := range removeAttempts {
		if attempt > 0 {
			if err := r.server.Clock.Sleep(ctx, removePause); err != nil {
				return r.unknown(stepRemove, err)
			}
		}
		if err := r.allowed(ctx, stepRemove); err != nil {
			return err
		}
		requestCtx, cancel := r.deadline(ctx)
		err := r.server.Engine.ContainerRemove(requestCtx, c.id, engine.RemoveOptions{Force: true, Volumes: true})
		cancel()
		var missing *engine.NotFoundError
		switch {
		case err == nil, errors.As(err, &missing):
			return nil
		case lostServer(err):
			return r.unknown(stepRemove, err)
		}
		last = err
	}
	return &failure{
		kind: failedRemoval,
		text: fmt.Sprintf("the container %q was not removed in %d attempts: %v", c.name, removeAttempts, last),
	}
}

// retire removes a container that is no longer current (rule R4, steps 2
// to 5; a service without a route has no drain). The removal follows
// whatever the steps before it answered.
func (r *run) retire(ctx context.Context, c subject) error {
	inspected, err := r.inspect(ctx, c.id)
	switch {
	case err == nil:
		// Step 2. With the restart policy "no" the daemon never starts
		// the container (F-535).
		if err := r.disableRestart(ctx, c); err != nil {
			var stopped *UnknownError
			if errors.As(err, &stopped) {
				return err
			}
		}
		// Steps 3 and 4. A container that does not run would answer the
		// signal with 409 (F-672).
		if runs(inspected.State) {
			if _, err := r.stop(ctx, inspected); err != nil {
				return err
			}
		}
	case lostServer(err):
		return r.unknown(stepStop, err)
	}
	// Step 5.
	return r.remove(ctx, c)
}

// disableRestart sets the restart policy of a container to "no" (rule R4,
// step 2). The policy applies to the live restart manager (F-536).
func (r *run) disableRestart(ctx context.Context, c subject) error {
	if err := r.allowed(ctx, stepStop); err != nil {
		return err
	}
	ctx, cancel := r.deadline(ctx)
	defer cancel()
	err := r.server.Engine.ContainerUpdate(ctx, c.id, engine.RestartNo)
	if lostServer(err) {
		return r.unknown(stepStop, err)
	}
	return err
}

// halt stops a container and keeps it: steps 2 to 4 of rule R4, and
// SIGKILL when the container still runs after its stop timeout (design,
// section 5.6, step 4). It reports whether it sent a request that changes
// the container.
func (r *run) halt(ctx context.Context, c subject) (changed bool, err error) {
	inspected, err := r.inspect(ctx, c.id)
	var gone *engine.NotFoundError
	switch {
	case err == nil:
	case lostServer(err):
		return false, r.unknown(stepStop, err)
	case errors.As(err, &gone):
		// A container that does not exist any more does not run (F-740).
		return false, nil
	default:
		return false, r.notStopped(c, err)
	}
	if inspected.RestartPolicy != engine.RestartNo {
		changed = true
		if err := r.disableRestart(ctx, c); err != nil {
			var stopped *UnknownError
			switch {
			case errors.As(err, &stopped):
				return changed, err
			case errors.As(err, &gone):
				return changed, nil
			}
			return changed, r.notStopped(c, err)
		}
	}
	if !runs(inspected.State) {
		return changed, nil
	}
	exited, err := r.stop(ctx, inspected)
	if err != nil || exited {
		return true, err
	}
	// The process ignored its stop signal. For SIGKILL the daemon waits
	// up to 10 s for the exit (F-511).
	if err := r.allowed(ctx, stepStop); err != nil {
		return true, err
	}
	err = r.kill(ctx, c.id, engine.SignalKill)
	var missing *engine.NotFoundError
	var conflict *engine.ConflictError
	switch {
	case err == nil, errors.As(err, &missing), errors.As(err, &conflict):
		return true, nil
	case lostServer(err):
		return true, r.unknown(stepStop, err)
	default:
		return true, r.notStopped(c, err)
	}
}

// notStopped returns the error of a stop that could not be completed. The
// service stays recorded as stopped on purpose.
func (r *run) notStopped(c subject, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.ContainerNotStopped,
		Message:  "the container of " + r.target.Name + " could not be stopped",
		Scope:    r.scope(),
		Cause:    err.Error(),
		Observed: fmt.Sprintf("the service is recorded as stopped on purpose, and its container %q may still run", c.name),
		Next:     r.stopAgain(),
	}
}

// stopAgain returns the next actions after a stop that is recorded and
// not complete.
func (r *run) stopAgain() []exit.Action {
	return []exit.Action{
		{Action: "see what the server holds", Command: "starshift status"},
		{Action: "complete the stop", Command: "starshift service stop " + r.target.Name},
	}
}

// created is a container that rule R3 created.
type created struct {
	id   string
	name string
}

// create creates a container of a definition, copies its secret files
// into it, starts it once and waits until it is ready (rule R3). keep is the
// identifier of the current container of the service, or empty. When a
// step fails, the container is cleared, and the returned *failure states
// what became of it.
//
// When the work of the invocation ends with ctx, nothing further is
// begun: a pull and the wait for readiness are cancelled, and the
// container is cleared as after a failed step. No request that was sent
// is cut off. A caller that completes its service whatever becomes of
// the invocation gives a context that does not end with it.
func (r *run) create(ctx context.Context, definition Definition, keep string) (created, error) {
	suffix, err := r.suffix()
	if err != nil {
		return created{}, &failure{kind: failedCreate, text: fmt.Sprintf("no name could be formed for the container: %v", err), note: "no container was created"}
	}
	return r.createNamed(ctx, definition, containerName(r.target, definition.Release, suffix), keep)
}

// unresolved returns the failure of a container whose definition names
// secrets without their values.
func unresolved(definition Definition) *failure {
	return &failure{
		kind: failedCreate,
		text: "the definition names secrets without their values: " + strings.Join(definition.Unresolved, ", "),
		note: "no container was created",
	}
}

// createNamed creates a container of a definition under a name, as create
// does: the container of a stateful service has one name for every
// creation (rule R3, step 1).
func (r *run) createNamed(ctx context.Context, definition Definition, name, keep string) (created, error) {
	halt := ctx
	ctx = context.WithoutCancel(ctx)
	c := created{name: name}
	if len(definition.Unresolved) > 0 {
		return created{}, unresolved(definition)
	}
	spec := definition.spec(r.target, c.name, r.server.Operation)
	var err error

	pulled := false
	for attempt := 1; ; attempt++ {
		if reason := halted(halt); reason != nil {
			return created{}, &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "no container was created"}
		}
		if err := r.allowed(ctx, stepCreate); err != nil {
			return created{}, err
		}
		done := r.step(stepCreate, 0)
		requestCtx, cancel := r.deadline(ctx)
		c.id, err = r.server.Engine.ContainerCreate(requestCtx, spec)
		cancel()
		if lostServer(err) {
			done(r.unknown(stepCreate, err))
		} else {
			done(err)
		}
		var conflict *engine.ConflictError
		var noImage *engine.NoSuchImageError
		var unanswered *engine.NoAnswerError
		switch {
		case err == nil:
		case lostServer(err):
			// The container may exist (F-514): a leftover that the next
			// run clears.
			return created{}, r.unknown(stepCreate, err)
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictNameInUse && attempt < removeAttempts:
			// A leftover of the service that holds the name is cleared,
			// and the creation is repeated. Any other holder fails the
			// service.
			if err := r.free(ctx, c.name, keep, err); err != nil {
				return created{}, err
			}
			continue
		case errors.As(err, &noImage) && !pulled:
			// Another project may have deleted the image (F-545): the
			// digest is pulled, and the creation is repeated once.
			pulled = true
			if err := r.pull(halt, definition.Image); err != nil {
				return created{}, err
			}
			continue
		case errors.As(err, &unanswered):
			// The request stayed unanswered, and the container may exist.
			return created{}, r.discardNamed(ctx, c.name, keep, err)
		default:
			return created{}, &failure{kind: failedCreate, text: fmt.Sprintf("the creation of the container %q failed: %v", c.name, err), note: "no container was created"}
		}
		break
	}

	// Step 3. The secret files are copied into the container before its
	// first start: its process never starts without them (SCT-018). A
	// destination that the check refuses, or a copy that fails, clears
	// the container, which was never started (SCT-019).
	if len(definition.Files) > 0 {
		if reason := halted(halt); reason != nil {
			return c, r.discard(ctx, c, &failure{kind: failedHalted, reason: reason, text: reason.Error()})
		}
		copied := r.step(stepCopy, 0)
		err := r.deliver(ctx, c, definition.Files)
		copied(err)
		var refused *failure
		switch {
		case err == nil:
		case errors.As(err, &refused):
			return c, r.discard(ctx, c, refused)
		default:
			return c, err
		}
	}

	// Step 4. The container is started once, by the identifier of the
	// create answer. A container that is not started any more, because
	// the work has ended, is cleared.
	if reason := halted(halt); reason != nil {
		return c, r.discard(ctx, c, &failure{kind: failedHalted, reason: reason, text: reason.Error()})
	}
	if err := r.allowed(ctx, stepStart); err != nil {
		return c, err
	}
	done := r.step(stepStart, 0)
	requestCtx, cancel := r.deadline(ctx)
	err = r.server.Engine.ContainerStart(requestCtx, c.id)
	cancel()
	if lostServer(err) {
		done(r.unknown(stepStart, err))
	} else {
		done(err)
	}
	switch {
	case err == nil:
	case lostServer(err):
		return c, r.unknown(stepStart, err)
	default:
		return c, r.discard(ctx, c, &failure{kind: failedCreate, text: fmt.Sprintf("the start of the container %q failed: %v", c.name, err)})
	}

	// Step 5.
	awaited := r.step(stepReady, definition.Readiness.Timeout)
	err = r.ready(halt, c, definition.Readiness)
	awaited(err)
	var notReady *failure
	if errors.As(err, &notReady) {
		return c, r.discard(ctx, c, notReady)
	}
	// A container that became ready when the work had ended is not made
	// current any more.
	if reason := halted(halt); err == nil && reason != nil {
		return c, r.discard(ctx, c, &failure{kind: failedHalted, reason: reason, text: reason.Error()})
	}
	return c, err
}

// suffix returns the suffix of a container name: four characters,
// lower-case letters and digits, new for every creation.
func (r *run) suffix() (string, error) {
	// More bytes are read than a suffix has characters, so that a byte
	// that is left out seldom needs a second read.
	random := make([]byte, 4*suffixLength)
	for range removeAttempts {
		if _, err := io.ReadFull(r.server.entropy(), random); err != nil {
			return "", err
		}
		if suffix := suffixFrom(random); len(suffix) == suffixLength {
			return suffix, nil
		}
	}
	return "", errors.New("the random source gives no usable bytes")
}

// free clears the leftover of the service that holds a container name
// (rule R3, step 2). Any other holder is a name collision. conflict is
// the answer of the engine to the creation.
func (r *run) free(ctx context.Context, name, keep string, conflict error) error {
	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return r.unknown(stepCreate, err)
	default:
		return &failure{kind: failedCreate, text: fmt.Sprintf("the container name %q is in use, and the containers of the service could not be listed: %v", name, err), note: "no container was created"}
	}
	for _, c := range listed {
		_, task := c.Labels[LabelRun]
		if c.Name != name || c.ID == keep || task {
			continue
		}
		if _, err := r.clear(ctx, subjectOf(c)); err != nil {
			var notRemoved *failure
			if errors.As(err, &notRemoved) {
				notRemoved.note = "no container was created"
			}
			return err
		}
		r.out.Cleared++
		return nil
	}
	return &failure{
		kind: failedCollision,
		text: fmt.Sprintf("the container name %q is held by an object that is no leftover of the service: %v", name, conflict),
		note: "no container was created",
	}
}

// pull pulls an image by its digest reference (rule R3, step 2). The
// request streams and has the deadline of its operation, which ctx
// carries. It is a transfer: it is cancelled when the work of the
// invocation ends with ctx.
func (r *run) pull(ctx context.Context, reference string) error {
	if err := r.allowed(context.WithoutCancel(ctx), stepPull); err != nil {
		return err
	}
	done := r.step(stepPull, 0)
	err := r.server.Engine.ImagePull(ctx, reference, r.server.auth(reference))
	reason := halted(ctx)
	if reason == nil && lostServer(err) {
		done(r.unknown(stepPull, err))
	} else {
		done(err)
	}
	switch {
	case err == nil:
		return nil
	case reason != nil:
		return &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "no container was created"}
	case lostServer(err):
		return r.unknown(stepPull, err)
	default:
		return &failure{kind: failedCreate, text: fmt.Sprintf("the server does not hold the image %q, and the pull failed: %v", reference, err), note: "no container was created"}
	}
}

// discardNamed clears the container that an unanswered creation may have
// left, found by its name in a listing of this run, and returns the
// failure of the creation.
func (r *run) discardNamed(ctx context.Context, name, keep string, cause error) error {
	f := &failure{
		kind: failedCreate,
		text: fmt.Sprintf("the creation of the container %q stayed unanswered: %v", name, cause),
		note: "no container of that name was found afterwards; one that appears later is a leftover that the next run removes first",
	}
	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return r.unknown(stepCreate, err)
	default:
		f.note = fmt.Sprintf("whether a container of that name exists could not be established: %v; one of that name is a leftover that the next run removes first", err)
		return f
	}
	for _, c := range listed {
		if c.Name == name && c.ID != keep {
			return r.discard(ctx, created{id: c.ID, name: c.Name}, f)
		}
	}
	return f
}

// discard clears a new container after a failed step (rule R3: "the
// container is cleared and the service has failed"). It returns the
// failure with what became of the container, or the *UnknownError of a
// procedure that must stop.
func (r *run) discard(ctx context.Context, c created, f *failure) error {
	r.failing = true
	kept, err := r.clear(ctx, subject{id: c.id, name: c.name, mayRun: true})
	r.failing = false
	var notRemoved *failure
	switch {
	case err == nil && kept != "":
		f.note = fmt.Sprintf("the new container was removed and its log tail kept in %q", kept)
	case err == nil:
		f.note = "the new container was removed"
	case errors.As(err, &notRemoved):
		f.note = fmt.Sprintf("the removal of the new container %q was not confirmed; it is a leftover that the next run removes first", c.name)
	default:
		return err
	}
	return f
}

// ready waits until a new container has passed its readiness check
// (rule R3, step 5; docs/spec/08-services.md, SVC-017 to SVC-020). The
// check is bounded by the readiness timeout, counted from the start. It
// has failed when the container exits, when Docker restarts it, and when
// the timeout passes; the health unhealthy alone is no failure.
//
// The wait is cancelled when the work of the invocation ends with ctx.
func (r *run) ready(ctx context.Context, c created, readiness Readiness) error {
	begin := r.server.Clock.Now()
	halt := ctx
	ctx, cancel := r.server.Clock.WithTimeout(ctx, readiness.Timeout)
	defer cancel()
	stopped := func() *failure {
		if reason := halted(halt); reason != nil {
			return &failure{kind: failedHalted, reason: reason, text: reason.Error()}
		}
		return nil
	}
	// probed is the last result of the HTTP probe, and passes the number
	// of consecutive probes that passed.
	probed, passes := "", 0
	late := func(last *engine.Container) *failure {
		text := fmt.Sprintf("the readiness timeout of %s passed", readiness.Timeout)
		if last != nil && (readiness.Check == CheckHealth || readiness.Command) {
			text += fmt.Sprintf("; the health check of the container reported %q last", last.Health)
		}
		if probed != "" {
			text += "; the last result of the probe: " + probed
		}
		return &failure{kind: failedReady, text: text}
	}
	pause := readyPause
	if readiness.Check == CheckHTTP {
		pause = readiness.Interval
	}
	var last *engine.Container
	for {
		if f := stopped(); f != nil {
			return f
		}
		inspected, err := r.inspect(ctx, c.id)
		f := stopped()
		switch {
		case err == nil:
		case f != nil:
			return f
		case lostServer(err):
			return r.unknown(stepReady, err)
		case errors.Is(err, context.DeadlineExceeded):
			return late(last)
		default:
			return &failure{kind: failedReady, text: fmt.Sprintf("the container %q could not be observed: %v", c.name, err)}
		}
		switch {
		case inspected.State == engine.StateRestarting:
			return &failure{kind: failedReady, text: fmt.Sprintf("the container exited with the code %d, and Docker is about to restart it", inspected.ExitCode)}
		case inspected.State != engine.StateRunning:
			return &failure{kind: failedReady, text: fmt.Sprintf("the container is in the state %q, with the exit code %d", inspected.State, inspected.ExitCode)}
		case last != nil && !inspected.StartedAt.Equal(last.StartedAt):
			return &failure{kind: failedReady, text: "Docker restarted the container: its start time changed"}
		}
		last = &inspected
		switch readiness.Check {
		case CheckHealth:
			if inspected.Health == engine.HealthHealthy {
				return nil
			}
		case CheckRunning:
			if r.server.Clock.Now().Sub(begin) >= readiness.StablePeriod {
				return nil
			}
		case CheckHTTP:
			if !readiness.Command || inspected.Health == engine.HealthHealthy {
				ready, result, err := r.probe(ctx, c, readiness, &passes)
				switch {
				case err != nil:
					if f := stopped(); f != nil {
						return f
					}
					return err
				case ready:
					return nil
				}
				probed = result
			}
		}
		if err := r.server.Clock.Sleep(ctx, pause); err != nil {
			if f := stopped(); f != nil {
				return f
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return late(last)
			}
			return r.unknown(stepReady, err)
		}
	}
}
