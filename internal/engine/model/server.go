// Package model is a server for tests: an implementation of the engine
// interface that keeps containers, networks, volumes and images in memory,
// together with a state directory in a temporary directory, in which the
// fixed scripts of package script run unchanged.
//
// The package is test support. No product code imports it, which a test
// of package engine checks.
//
// # What the model states
//
// The model behaves as the facts of docs/design/assumptions.md state, and
// each such behaviour names its fact in a comment. Where no fact states
// what the engine does, a request returns a NotModelledError: the model
// invents no behaviour. The contract tests of the engine implementation
// send the same requests to the model and to a real engine and compare
// the answers.
//
// # Processes
//
// A test scripts what the process of a container does: the Process of
// the image of the container states when the health check passes, whether
// the process ends by itself, and how it reacts to a signal. An image may
// script another Process for a container that is created with a command
// of its own, such as the container of a task.
//
// # Time
//
// The time of the model is a Clock that a test controls. A request that
// waits, such as ContainerWait, moves the clock forward to the event it
// waits for, or to the deadline that its context carries on the clock,
// and returns at once in real time. A request that would wait for ever
// returns ErrNoEnd.
//
// # What is not modelled
//
// A restart of the daemon or of the server, a pause, and a second request
// that arrives while another one is carried out: every request is carried
// out as a whole.
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
)

// DefaultVersion is the version of the engine of a model that names none:
// the minimum version that starshift requires.
const DefaultVersion = "29.8.2"

// ErrNoEnd reports a request that would never return: it waits for a
// process that does not end, and its context carries no deadline on the
// clock of the model.
var ErrNoEnd = errors.New("model: the request would never return: the process does not end and the context has no deadline on the clock of the model")

// NotModelledError reports a request whose answer no fact of
// docs/design/assumptions.md states. The model changed nothing. A fact is
// added before the model answers the case.
type NotModelledError struct {
	// Request names the request, for example "ContainerStart".
	Request string
	// Case states what the request met.
	Case string
}

// Error names the request and the case.
func (e *NotModelledError) Error() string {
	return fmt.Sprintf("model: not modelled: %s: %s", e.Request, e.Case)
}

// Options are the properties of a model that a test may change.
type Options struct {
	// Version is the version of the engine. Empty means DefaultVersion.
	Version string
	// ClassicImageStore makes a daemon that does not report the containerd
	// image store (F-580).
	ClassicImageStore bool
	// UnreadableLogs makes a daemon whose logging driver cannot be read
	// (F-674).
	UnreadableLogs bool
}

// Server is the model of one server. It implements engine.Engine and is
// safe for use by several goroutines.
type Server struct {
	clock   *Clock
	options Options
	files   Files

	mu         sync.Mutex
	seq        int
	id         string
	containers map[string]*container
	networks   map[string]*network
	volumes    map[string]*volume
	images     map[string]*image
	registry   map[string]*image
	execs      map[string]*exec
	bound      []engine.Port
}

var _ engine.Engine = (*Server)(nil)

// New returns a server without containers, networks, volumes and images,
// with an empty state directory that is removed when the test ends. Its
// time is the given clock.
func New(tb testing.TB, clock *Clock, options Options) *Server {
	tb.Helper()
	if options.Version == "" {
		options.Version = DefaultVersion
	}
	path := tb.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		tb.Fatalf("open the state directory of the model: got %v, want no error", err)
	}
	tb.Cleanup(func() {
		if err := root.Close(); err != nil {
			tb.Errorf("close the state directory of the model: got %v, want no error", err)
		}
	})
	s := &Server{
		clock:      clock,
		options:    options,
		files:      Files{path: path, root: root},
		containers: map[string]*container{},
		networks:   map[string]*network{},
		volumes:    map[string]*volume{},
		images:     map[string]*image{},
		registry:   map[string]*image{},
		execs:      map[string]*exec{},
	}
	s.id = s.newID("engine")
	return s
}

// Clock returns the clock of the server.
func (s *Server) Clock() *Clock { return s.clock }

// Files returns the state directory of the server.
func (s *Server) Files() Files { return s.files }

// Runner returns the runner of the fixed scripts on the server: the real
// shell and utilities of the machine of the test. It runs a script to its
// end and starts a lock session.
func (s *Server) Runner() script.LocalRunner {
	return script.LocalRunner{Path: os.Getenv("PATH")}
}

// BindPort marks a port of the server as used by a program outside the
// engine, so that the start of a container that publishes it fails.
func (s *Server) BindPort(port engine.Port) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bound = append(s.bound, port)
}

// Info returns the identifier of the daemon (F-112), its version and
// whether it reports the containerd image store (F-580).
func (s *Server) Info(ctx context.Context) (engine.Info, error) {
	if err := s.enter(ctx, "Info"); err != nil {
		return engine.Info{}, err
	}
	defer s.mu.Unlock()
	return engine.Info{
		ID:                   s.id,
		Version:              s.options.Version,
		ContainerdImageStore: !s.options.ClassicImageStore,
	}, nil
}

// enter begins a request: it fails when the context of the request has
// ended, in which case nothing reaches the server; otherwise it locks the
// server and brings its containers up to the time of the clock. The
// caller unlocks the server.
func (s *Server) enter(ctx context.Context, request string) error {
	if ctx.Err() != nil {
		return &engine.NoAnswerError{Request: request, Err: context.Cause(ctx)}
	}
	s.mu.Lock()
	s.settle()
	return nil
}

// newID returns an identifier that no object of this server has: 64
// hexadecimal characters, as the engine forms them.
func (s *Server) newID(kind string) string {
	s.seq++
	sum := sha256.Sum256([]byte(s.files.path + "/" + kind + "/" + strconv.Itoa(s.seq)))
	return hex.EncodeToString(sum[:])
}

// matches reports whether labels hold every wanted label with its value.
func matches(labels, wanted map[string]string) bool {
	for key, value := range wanted {
		if got, ok := labels[key]; !ok || got != value {
			return false
		}
	}
	return true
}

// copyLabels returns a copy of labels that the caller may keep.
func copyLabels(labels map[string]string) map[string]string {
	copied := make(map[string]string, len(labels))
	for key, value := range labels {
		copied[key] = value
	}
	return copied
}
