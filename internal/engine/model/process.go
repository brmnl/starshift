package model

import (
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// Process scripts what the process of a container does. It belongs to the
// image of the container and applies to every start of it, also to a
// start by the restart policy. The zero value is a process without a
// health check that runs until a signal ends it.
type Process struct {
	// Health is the state that the health check reaches HealthAfter after
	// a start: engine.HealthHealthy or engine.HealthUnhealthy. Until then
	// the health is engine.HealthStarting (F-123). With
	// engine.HealthStarting the check never leaves that state. Empty
	// means an image without a health check: a container of it has none,
	// unless it is created with a command of its own, whose check then
	// stays in the state starting. A container that is created with the
	// health check turned off has none in every case (F-125).
	Health engine.Health
	// HealthAfter is the time from a start to the result of Health.
	HealthAfter time.Duration
	// Exit lets the process end by itself. Nil means that it runs until a
	// signal ends it.
	Exit *Exit
	// Signals states the reaction of the process to a signal, by the name
	// of the signal with its prefix. SIGTERM without an entry ends the
	// process at once with the exit status 143 (F-531). SIGKILL takes no
	// entry: Unkillable is its only script.
	Signals map[string]Reaction
	// Unkillable makes a process that the daemon cannot kill: a forced
	// removal fails (F-658).
	Unkillable bool
	// Memory is the memory in bytes that the process uses while it runs.
	// Zero means one mebibyte: a process that runs uses some.
	Memory int64
	// Output are the lines that the process writes to its log at every
	// start.
	Output []string
	// Exec answers the processes that an exec starts in the container.
	// It receives the command and the standard input. Nil means that an
	// exec in the container is not modelled.
	Exec func(command []string, stdin []byte) ExecResult
	// Begin is called at every start of the process, with the command of
	// the container and the archives that were extracted into it. What
	// it returns takes the place of Output and Exit for that start. Nil
	// means that Output and Exit apply. A test scripts this way a program
	// whose course depends on its arguments and its files, such as the
	// program of the ingress image. The function is called while the
	// model serves a request and sends no request to the model itself.
	Begin func(command []string, uploads []Upload) Begun
}

// Begun is what a process does from one start on.
type Begun struct {
	// Output holds the lines that the process writes at its start.
	Output []string
	// Exit makes the process end on its own. Nil makes one that runs
	// until it is stopped.
	Exit *Exit
}

// Exit is the end of a process by itself.
type Exit struct {
	// After is the time from the start to the end.
	After time.Duration
	// Code is the exit status.
	Code int
}

// Reaction is what a process does on a signal.
type Reaction struct {
	// Ignore makes the process run on.
	Ignore bool
	// After is the time from the signal to the end of the process.
	After time.Duration
	// Code is the exit status.
	Code int
}

// ExecResult is what the process of an exec does.
type ExecResult struct {
	// Stdout and Stderr are what the process writes.
	Stdout []byte
	Stderr []byte
	// Code is the exit status.
	Code int
	// NotStarted makes a process that cannot be started: Stdout is then
	// the message of the engine, and Code the status that it states
	// (F-786).
	NotStarted bool
	// After is the time that the process runs.
	After time.Duration
	// Never makes a process that does not end while its container runs.
	Never bool
}

// Image is an image of the model: what the model needs to know of it.
type Image struct {
	// Volumes are the paths that the image declares as volumes (F-128).
	Volumes []string
	// StopSignal is the stop signal that the image declares, which a
	// container without one takes over at its creation (F-521).
	StopSignal string
	// Process scripts the process of every container of the image.
	Process Process
	// Commands scripts the process of a container that is created with a
	// command of its own, by the first argument of that command, in the
	// place of Process. A container whose command has no entry here runs
	// Process. A test scripts the command of a task this way, whose
	// container has the image of its base service.
	Commands map[string]Process
	// Paths is the part of the file system of the image that a test
	// scripts, by absolute path. A directory carries fs.ModeDir. A path
	// that is missing here is not modelled, unless Complete is set.
	Paths map[string]engine.PathStat
	// Complete states that Paths holds the whole file system of the
	// image: a path that is missing there does not exist, and a request
	// for it is answered with 404 as the engine answers it (F-782, F-783,
	// F-1202).
	Complete bool
	// Files holds the content of regular files of Paths, by absolute
	// path. A regular file without an entry here is empty.
	Files map[string]string
	// User is the user that the image declares, which a container
	// created without one runs as and an inspection states (F-1203).
	User string
	// StartPeriod states that the health check of the image has a start
	// period. An image declares a health check when its Process scripts
	// one.
	StartPeriod bool
	// Platform is the platform of the image, as <operating system>/
	// <architecture>. Empty means DefaultPlatform.
	Platform string
	// Labels are the labels of the image. A container that is created
	// from it carries each of them, unless its specification sets a label
	// of the same name.
	Labels map[string]string
}

// DefaultPlatform is the platform of an image of the model that names
// none.
const DefaultPlatform = "linux/amd64"

// platform returns the operating system and the architecture of the
// image.
func (i Image) platform() (system, architecture string) {
	name := i.Platform
	if name == "" {
		name = DefaultPlatform
	}
	system, architecture, _ = strings.Cut(name, "/")
	return system, architecture
}

// processOf returns the script of the process of a container that is
// created from the image with the given command.
func (i Image) processOf(command []string) Process {
	if len(command) > 0 {
		if process, scripted := i.Commands[command[0]]; scripted {
			return process
		}
	}
	return i.Process
}

// The times of the restart manager (F-089): the first delay, its upper
// limit, and the running time after which the delay starts anew.
const (
	firstBackoff = 100 * time.Millisecond
	maxBackoff   = time.Minute
	backoffReset = 10 * time.Second
)

// The exit statuses of a process that a signal ended (F-531).
const (
	exitKilled     = 137
	exitTerminated = 143
)

// execRecordTime is the time for which the model keeps the record of an
// exec whose process has ended: the shortest time that the daemon keeps it
// (F-663).
const execRecordTime = 5 * time.Minute

// The times of a forced removal that cannot kill (F-658): the wait after
// SIGKILL and the wait after the direct kill.
const (
	killWait       = 10 * time.Second
	directKillWait = 2 * time.Second
)

// settle brings the containers and execs of the server up to the time of
// the clock: every process whose end is due ends, and every restart that
// is due is made, each at its own time and in the order of the times. The
// caller holds the lock of the server.
func (s *Server) settle() {
	now := s.clock.Now()
	for {
		var next *container
		var at time.Time
		for _, c := range s.containers {
			due, ok := c.nextEvent()
			if !ok || due.After(now) {
				continue
			}
			if next == nil || due.Before(at) || (due.Equal(at) && c.seq < next.seq) {
				next, at = c, due
			}
		}
		if next == nil {
			break
		}
		if next.state == engine.StateRestarting {
			next.restartCount++
			s.startProcess(next, at)
		} else {
			s.endProcess(next, at, next.exitCodeDue)
		}
	}
	for _, e := range s.execs {
		if e.running && e.endedBy(now) {
			e.running = false
			e.exited = true
		}
	}
}

// nextEvent returns the time of the next change that the container makes
// by itself: the end of its process, or its restart.
func (c *container) nextEvent() (time.Time, bool) {
	switch {
	case c.state == engine.StateRunning && c.exitDue:
		return c.exitAt, true
	case c.state == engine.StateRestarting:
		return c.restartAt, true
	}
	return time.Time{}, false
}

// startProcess starts the process of a container at a time.
func (s *Server) startProcess(c *container, at time.Time) {
	c.state = engine.StateRunning
	c.startedAt = at
	c.exitDue = false
	output, exit := c.program.Output, c.program.Exit
	if c.program.Begin != nil {
		begun := c.program.Begin(slices.Clone(c.definition.Command), slices.Clone(c.uploads))
		output, exit = begun.Output, begun.Exit
	}
	if exit != nil {
		c.exitDue = true
		c.exitAt = at.Add(exit.After)
		c.exitCodeDue = exit.Code
	}
	for _, line := range output {
		c.log = append(c.log, at.UTC().Format(time.RFC3339Nano)+" "+line+"\n")
	}
}

// endProcess ends the process of a container at a time with an exit
// status, and lets the restart manager decide what follows.
func (s *Server) endProcess(c *container, at time.Time, code int) {
	c.health = c.healthAt(at)
	c.exitDue = false
	c.exitCode = code
	c.finishedAt = at
	// When the container exits, every exec in it that has not exited is
	// unregistered at once (F-663).
	for id, e := range s.execs {
		if e.container == c.id && !e.endedBy(at) {
			delete(s.execs, id)
		}
	}
	if !c.restarts(code) {
		c.state = engine.StateExited
		return
	}
	// The delay starts at 100 ms, doubles up to 1 min and starts anew
	// after 10 s of running (F-089).
	switch {
	case c.backoff == 0 || at.Sub(c.startedAt) >= backoffReset:
		c.backoff = firstBackoff
	default:
		c.backoff = min(2*c.backoff, maxBackoff)
	}
	c.state = engine.StateRestarting
	c.restartAt = at.Add(c.backoff)
}

// restarts reports whether the restart manager starts the container again
// after an exit with the given status.
func (c *container) restarts(code int) bool {
	// A cancelled restart manager restarts nothing, whatever the policy
	// (F-523).
	if c.cancelled {
		return false
	}
	switch c.policy {
	case engine.RestartAlways:
		// The manager restarts under always without a condition (F-084).
		return true
	case engine.RestartUnlessStopped:
		// Under unless-stopped it restarts only a container that no
		// request has stopped or killed (F-084, F-524).
		return !c.manual
	case engine.RestartOnFailure:
		// Under on-failure it restarts after an exit status other than
		// zero (F-525).
		return code != 0
	default:
		// With the policy no the daemon never starts the container
		// itself (F-535).
		return false
	}
}

// healthAt returns the health of the container at a time.
func (c *container) healthAt(at time.Time) engine.Health {
	script := c.program.Health
	// The process of an image without a health check scripts none. A
	// container that was created with a command of its own has a health
	// check all the same: its first state is starting (F-123), and it
	// stays there, because no script states a result.
	if (script == "" || script == engine.HealthNone) && len(c.definition.HealthCheck.Command) > 0 {
		script = engine.HealthStarting
	}
	switch {
	case c.definition.HealthCheck.Disable:
		// The container was created with the health check of its image
		// turned off (F-125).
		return engine.HealthNone
	case script == "" || script == engine.HealthNone:
		return engine.HealthNone
	case c.state != engine.StateRunning:
		// The state that the check had reached when the process ended.
		return c.health
	case script != engine.HealthStarting && at.Sub(c.startedAt) >= c.program.HealthAfter:
		// A check that passes sets healthy; failed checks set unhealthy
		// (F-123).
		return script
	default:
		// The first state is starting (F-123).
		return engine.HealthStarting
	}
}
