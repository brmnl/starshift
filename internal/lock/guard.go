package lock

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/transport"
)

// State is the state of a server as the operation sees it, as the table
// of docs/design/locking.md, section 4, states.
type State int

// The states of a server.
const (
	// None means that the operation holds no lock on the server: before
	// it took one, and after it released.
	None State = iota
	// Locked means that the operation holds its locks on the server.
	Locked
	// Lost means that the operation has lost a lock on the server. It
	// sends no further changing request to it.
	Lost
)

// String returns the name of the state.
func (s State) String() string {
	switch s {
	case Locked:
		return "locked"
	case Lost:
		return "lost"
	default:
		return "none"
	}
}

// Guard is one server as an operation sees it: the locks that the
// operation holds there, and whether it may still change the server. An
// operation asks Check before every changing request. A Guard is safe for
// use by several goroutines.
type Guard struct {
	t       timing
	request Request
	server  Server

	mu    sync.Mutex
	state State
	// cause states why the server is lost.
	cause error
	// held are the locks that the operation holds: the lock of the project
	// and environment first, where it holds one, then the server-wide
	// lock.
	held []*held
	// changed is closed and replaced whenever a heartbeat is answered or
	// the state changes.
	changed chan struct{}
}

// held is one lock that a session holds, with the goroutine that sends
// its heartbeats.
type held struct {
	serverWide bool
	lock       script.Lock
	session    *script.Session
	// sent is the time at which the last heartbeat that was answered was
	// sent, and before the first one the time at which the session was
	// started. The session was alive at that time or later, and it counts
	// its lifetime from the arrival of a heartbeat, so the lock is held
	// for the lifetime after sent at the least. The time of an answer says
	// less: an answer that was slow would count as a sign of life from a
	// moment at which the session may be about to end. The mutex of the
	// Guard guards it.
	sent time.Time
	// kick asks for a heartbeat at once.
	kick chan struct{}
	// stop ends the goroutine of the heartbeats, and done is closed when
	// it has ended. released is true when the operation gives the lock up,
	// so that the end of the heartbeats is no loss; the mutex of the Guard
	// guards it.
	stop     context.CancelFunc
	done     chan struct{}
	released bool
}

func newGuard(t timing, request Request, server Server) *Guard {
	return &Guard{t: t, request: request, server: server, changed: make(chan struct{})}
}

// Server returns the name of the server.
func (g *Guard) Server() string { return g.server.Name }

// State returns the state of the server.
func (g *Guard) State() State {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

// acquire starts the session of one lock and waits for it to take the
// lock. On success the lock is held, and its heartbeats have started.
func (g *Guard) acquire(ctx context.Context, serverWide bool, repeat time.Duration) error {
	files := g.request.Namespace.Lock()
	request := script.SessionRequest{
		Root:             g.server.root(),
		Operation:        g.request.Operation,
		Info:             g.request.holder(g.server.Account).info(),
		ServerFreezeFile: state.ServerLock().FreezeFile,
		IgnoreFreeze:     g.request.LockCommand,
		Lifetime:         g.t.lifetime,
		Repeat:           repeat,
		StepWait:         g.t.stepWait,
		EndWait:          g.t.endWait,
	}
	if serverWide {
		files = state.ServerLock()
		request.Dirs = []string{state.IngressDir, state.GenerationsDir}
	} else {
		request.FreezeFile = files.FreezeFile
		request.Dirs = g.request.Namespace.Dirs()
	}
	request.Lock = script.Lock{File: files.File, StepFile: files.StepFile, HolderFile: files.HolderFile}
	request.EvictFile = files.EvictFile

	// When the session takes the lock between its start and its report is
	// not known, so the acquisition counts like a heartbeat that was sent
	// at the start.
	begun := g.t.now()
	session, err := script.StartSession(ctx, g.server.Runner, request)
	if err != nil {
		return err
	}
	limit, cancel := context.WithTimeout(ctx, g.t.stepWait+repeat+g.t.closing)
	defer cancel()
	if err := session.Acquire(limit); err != nil {
		g.end(ctx, session)
		return err
	}

	// The heartbeats last until the lock is released or lost, or until the
	// context of the operation ends.
	beats, stop := context.WithCancel(ctx)
	h := &held{
		serverWide: serverWide,
		lock:       request.Lock,
		session:    session,
		sent:       begun,
		kick:       make(chan struct{}, 1),
		stop:       stop,
		done:       make(chan struct{}),
	}
	g.mu.Lock()
	if g.state == Lost {
		g.mu.Unlock()
		stop()
		g.end(ctx, session)
		return g.lost()
	}
	g.state = Locked
	g.held = append(g.held, h)
	g.notify()
	g.mu.Unlock()
	go g.beat(beats, h)
	return nil
}

// end ends a session that is not used any more: by the end of its input,
// and by force when it has not ended after the closing time. The context
// of the operation may have ended; the session is ended all the same.
func (g *Guard) end(ctx context.Context, session *script.Session) {
	limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), g.t.closing)
	defer cancel()
	// How the session ended does not matter here: the lock is free.
	_ = session.Close(limit)
}

// notify wakes everyone who waits for a change. The caller holds the
// mutex.
func (g *Guard) notify() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// beat sends the heartbeats of one lock: one after every interval, and
// one at once when a caller of Check asks for it. It ends when the lock is
// released, when the server is lost, and when the context of the
// operation ends, which loses the server.
func (g *Guard) beat(ctx context.Context, h *held) {
	defer close(h.done)
	timer := time.NewTimer(g.t.beat)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			g.stopped(ctx, h)
			return
		case <-timer.C:
		case <-h.kick:
		}
		sent := g.t.now()
		limit, cancel := context.WithTimeout(ctx, g.t.answer)
		err := h.session.Beat(limit)
		cancel()
		now := g.t.now()
		switch {
		case ctx.Err() != nil:
			g.stopped(ctx, h)
			return
		case err == nil && elapsed(sent, now) > g.t.answer:
			// The answer came, and the clock shows that it came late: the
			// machine was suspended in between.
			err = &NoAnswerError{After: elapsed(sent, now)}
		case errors.Is(err, context.DeadlineExceeded):
			err = &NoAnswerError{After: g.t.answer}
		}
		if err != nil {
			g.lose(err)
			g.end(ctx, h.session)
			return
		}
		g.mu.Lock()
		h.sent = sent
		g.notify()
		g.mu.Unlock()
		timer.Reset(max(0, g.t.beat-elapsed(sent, now)))
	}
}

// stopped handles the end of the context of the heartbeats. After a
// release there is nothing to do. When the server is lost, the session is
// ended. Otherwise the context of the operation has ended: the server is
// lost, because its sessions do not outlive that context.
func (g *Guard) stopped(ctx context.Context, h *held) {
	g.mu.Lock()
	released, state := h.released, g.state
	g.mu.Unlock()
	if released {
		return
	}
	if state == Locked {
		g.lose(context.Cause(ctx))
	}
	g.end(ctx, h.session)
}

// lose makes a locked server lost, for the given cause, and stops the
// heartbeats of all its locks. It does nothing in any other state.
func (g *Guard) lose(cause error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != Locked {
		return
	}
	g.state = Lost
	g.cause = cause
	for _, h := range g.held {
		h.stop()
	}
	g.notify()
}

// lost returns the error of a lost server.
func (g *Guard) lost() *LostError {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lostLocked()
}

// lostLocked returns the error of a lost server. The caller holds the
// mutex.
func (g *Guard) lostLocked() *LostError {
	return &LostError{Server: g.server.Name, Cause: g.cause}
}

// Lose records that the operation has lost a lock on the server, for
// example because a fixed script reported it. The server is lost from
// then on: Check fails, and the sessions of the server are ended.
func (g *Guard) Lose(cause error) { g.lose(cause) }

// sever makes the server lost when err states that the connection to it
// has ended, and reports whether err states that. The lock sessions of
// the server ran over that connection and end with it, so the operation
// holds no lock there any more. The server is lost at once and not only
// when the next heartbeat fails: no state is shown that is known to be
// wrong.
func (g *Guard) sever(err error) bool {
	var ended *transport.ConnectionLostError
	if !errors.As(err, &ended) {
		return false
	}
	g.lose(err)
	return true
}

// Check answers the question that an operation asks before every changing
// request to the server: may the request be sent? It returns nil when the
// operation holds its locks and the last answered heartbeat of each was
// sent at most 20 seconds ago. When it was sent earlier, Check sends a
// heartbeat and waits for its answer. The age counts from the sending and
// not from the arrival of the answer, so that a request is sent only
// while the lock session has 10 seconds of its lifetime left, however
// slow the answer was. It returns a *LostError when the server is
// lost, a *NotLockedError when the operation holds no lock on the server,
// and the error of ctx when ctx ends first.
//
// A nil result proves nothing about requests that were sent earlier.
func (g *Guard) Check(ctx context.Context) error {
	for {
		g.mu.Lock()
		switch g.state {
		case Lost:
			err := g.lostLocked()
			g.mu.Unlock()
			return err
		case None:
			g.mu.Unlock()
			return &NotLockedError{Server: g.server.Name}
		case Locked:
		}
		fresh := true
		now := g.t.now()
		for _, h := range g.held {
			if elapsed(h.sent, now) > g.t.answer {
				fresh = false
				select {
				case h.kick <- struct{}{}:
				default:
				}
			}
		}
		changed := g.changed
		g.mu.Unlock()
		if fresh {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// TakeServerWide takes the server-wide lock of the server for one change
// of the shared ingress, after the lock of the project and environment
// and never before it. While the lock is held by another operation, it is
// tried again for 30 seconds; then the error is a *TakeError that names
// the holder, and the server stays locked. When the connection to the
// server ends in the attempt, the server is lost and the error is a
// *LostError. ctx is the context of the operation, as for Take.
func (g *Guard) TakeServerWide(ctx context.Context) error {
	if err := g.Check(ctx); err != nil {
		return err
	}
	g.mu.Lock()
	holds := len(g.held) > 0 && g.held[len(g.held)-1].serverWide
	g.mu.Unlock()
	if holds {
		return &AlreadyHeldError{Server: g.server.Name}
	}
	if err := g.acquire(ctx, true, g.t.serverWideWait); err != nil {
		var lost *LostError
		if errors.As(err, &lost) {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if g.sever(err) {
			return g.lost()
		}
		return &TakeError{Request: g.request, ServerWide: true, Failures: []Failure{failureOf(g.server.Name, true, err)}}
	}
	return nil
}

// ReleaseServerWide gives the server-wide lock up and keeps the lock of
// the project and environment. A project operation calls it after its
// change of the ingress configuration, before it waits for readiness, a
// drain or a person. It does nothing when the server-wide lock is not
// held, and nothing for a Guard of TakeServerWide, which holds only that
// lock and ends with Release.
func (g *Guard) ReleaseServerWide(ctx context.Context) error {
	g.mu.Lock()
	var h *held
	if last := len(g.held) - 1; last >= 1 && g.held[last].serverWide {
		h = g.held[last]
		g.held = g.held[:last]
	}
	state := g.state
	g.mu.Unlock()
	if h == nil {
		return nil
	}
	return g.release(ctx, h, state == Locked)
}

// Release releases every lock that the operation holds on the server: the
// server-wide lock first. The state of the server is none afterwards. On
// a lost server there is nothing to release; the sessions are ended.
func (g *Guard) Release(ctx context.Context) error {
	g.mu.Lock()
	all := g.held
	g.held = nil
	state := g.state
	g.state = None
	g.notify()
	g.mu.Unlock()

	var failures []error
	for i := len(all) - 1; i >= 0; i-- {
		if err := g.release(ctx, all[i], state == Locked); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// release stops the heartbeats of one lock and ends its session: by a
// release when the lock is held, and by the end of its input when the
// server is lost.
func (g *Guard) release(ctx context.Context, h *held, locked bool) error {
	g.mu.Lock()
	h.released = true
	g.mu.Unlock()
	h.stop()
	<-h.done
	if !locked {
		g.end(ctx, h.session)
		return nil
	}
	limit, cancel := context.WithTimeout(ctx, g.t.closing)
	defer cancel()
	if err := h.session.Release(limit); err != nil {
		return &ReleaseError{Server: g.server.Name, ServerWide: h.serverWide, Cause: err}
	}
	return nil
}

// WriteFile writes a file of the state directory durably, after Check and
// after the check of every file change. path is relative to the state
// directory. A file of the project and environment is changed under its
// lock, and every other file, the ingress configuration among them, under
// the server-wide lock together with the lock of the project and
// environment, where the operation holds it. When the fixed script
// reports a lock as lost, the server is lost and the error is a
// *LostError: nothing was changed. When the connection to the server
// ends while the script is in progress, the server is lost as well, at
// once. The error of that change is then the one of the script, which
// wraps a *transport.ConnectionLostError, and not a *LostError, because
// the change may have been made; every later call returns a *LostError.
func (g *Guard) WriteFile(ctx context.Context, path string, content []byte) error {
	return g.change(ctx, path, func(d script.Directory) error { return d.WriteFile(ctx, path, content) })
}

// MakeDir creates a directory of the state directory and every missing
// directory on the way to it, under the rules of WriteFile.
func (g *Guard) MakeDir(ctx context.Context, path string) error {
	return g.change(ctx, path, func(d script.Directory) error { return d.MakeDir(ctx, path) })
}

// RemoveFile deletes a file of the state directory, under the rules of
// WriteFile.
func (g *Guard) RemoveFile(ctx context.Context, path string) error {
	return g.change(ctx, path, func(d script.Directory) error { return d.RemoveFile(ctx, path) })
}

// RemoveDirectory deletes the directory of the state of the project and
// environment with everything in it, the holder file of the lock among
// them, under the rules of WriteFile (docs/design/design.md, section 9.2).
// It is the last change of the operation in that directory: the check of
// every file change finds no holder file afterwards, and the end of the
// session writes none (docs/design/locking.md, section 3).
func (g *Guard) RemoveDirectory(ctx context.Context, path string) error {
	return g.change(ctx, path, func(d script.Directory) error { return d.RemoveDirectory(ctx, path) })
}

// change makes one change of a file through a fixed script.
func (g *Guard) change(ctx context.Context, path string, change func(script.Directory) error) error {
	if err := g.Check(ctx); err != nil {
		return err
	}
	locks, err := g.locksFor(path)
	if err != nil {
		return err
	}
	err = change(script.Directory{
		Runner:    g.server.Runner,
		Root:      g.server.root(),
		Operation: g.request.Operation,
		Locks:     locks,
	})
	var lost *script.LockLostError
	if errors.As(err, &lost) {
		g.lose(err)
		return g.lost()
	}
	// After a lost connection the outcome of this change is not known, so
	// its own error is returned, whatever sever finds.
	g.sever(err)
	return err
}

// locksFor returns the locks under which the file at path is changed.
func (g *Guard) locksFor(path string) ([]script.Lock, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var project, serverWide []script.Lock
	for _, h := range g.held {
		if h.serverWide {
			serverWide = append(serverWide, h.lock)
		} else {
			project = append(project, h.lock)
		}
	}
	directory := g.request.Namespace.Dir()
	if len(project) > 0 && (path == directory || strings.HasPrefix(path, directory+"/")) {
		return project, nil
	}
	if len(serverWide) == 0 || path == state.ProjectsDir || strings.HasPrefix(path, state.ProjectsDir+"/") {
		return nil, &NotCoveredError{Server: g.server.Name, Path: path}
	}
	return append(project, serverWide...), nil
}
