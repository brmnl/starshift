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
	"slices"
	"strconv"
	"strings"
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
	// Engine changes what the daemon reports about itself and its server,
	// which is otherwise what a server that passes its checks reports: the
	// host name and the kernel release of the machine of the test, on
	// which the fixed scripts of the model run, control groups version 2,
	// the built-in seccomp profile, no swarm and no insecure registry but
	// the loopback ranges (F-950, F-951).
	Engine func(info *engine.Info)
}

// Request is one request to a registry that the server was asked to
// make, with the credentials that the request carried.
type Request struct {
	// Op is ImagePull or ImageResolve.
	Op string
	// Reference is the reference of the image.
	Reference string
	// Auth holds the credentials of the request.
	Auth engine.RegistryAuth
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
	refused    map[string]bool
	execs      map[string]*exec
	bound      []engine.Port
	requests   []Request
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
func (s *Server) Runner() Runner {
	return NewRunner(os.Getenv("PATH"))
}

// NewRunner returns the runner of a model server with the given search
// path for the shell and the utilities. A test that replaces a utility of
// a server by a stand-in names a path that holds the stand-in first.
func NewRunner(path string) Runner {
	return Runner{LocalRunner: script.LocalRunner{Path: path}, user: strconv.Itoa(os.Getuid())}
}

// Runner runs the fixed scripts of a model server on the machine of the
// test, unchanged, and translates one answer. The account of the test
// owns the state directory of the model, where root owns that of a server
// (docs/spec/05-state-locking-and-recovery.md, STA-003), and a test
// cannot make root the owner of a directory. In the answer of the script
// of the facts the runner therefore states the user of the test as root.
// The checks of the state directory then read the group and the mode that
// the directory has, and the owner that it has on a server.
type Runner struct {
	script.LocalRunner
	// user is the number of the user of the test.
	user string
}

// Run runs the script as the LocalRunner does. In the lines of the facts
// that state the rights of a path, "NAME UID GID MODE USER GROUP", it
// replaces the user of the test by root. The default routes of the
// machine of the test are not those of a model server, which has none
// from a router advertisement and is reached over IPv4.
func (r Runner) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	if s.Name() == script.ServerRoutes().Name() {
		return script.Output{Stdout: []byte("starshift routes yes ipv4\n")}, ctx.Err()
	}
	out, err := r.LocalRunner.Run(ctx, s, values)
	if err != nil || s.Name() != script.ServerFacts().Name() {
		return out, err
	}
	lines := strings.Split(string(out.Stdout), "\n")
	for i, line := range lines {
		words := strings.Split(line, " ")
		if len(words) == 6 && strings.HasSuffix(words[0], "rights") && words[1] == r.user {
			words[1], words[4] = "0", "root"
			lines[i] = strings.Join(words, " ")
		}
	}
	out.Stdout = []byte(strings.Join(lines, "\n"))
	return out, nil
}

// BindPort marks a port of the server as used by a program outside the
// engine, so that the start of a container that publishes it fails.
func (s *Server) BindPort(port engine.Port) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bound = append(s.bound, port)
}

// Info returns the identifier of the daemon (F-112), its version and
// whether it reports the containerd image store (F-580). The security
// options are those of a daemon with its default settings (F-950), which
// lists no registry as insecure but the loopback ranges (F-951). It names
// itself as a Docker Engine does (F-960) and reports the settings of a
// daemon of a Tier 1 server without AppArmor (F-961).
func (s *Server) Info(ctx context.Context) (engine.Info, error) {
	if err := s.enter(ctx, "Info"); err != nil {
		return engine.Info{}, err
	}
	defer s.mu.Unlock()
	info := engine.Info{
		ID:                   s.id,
		Version:              s.options.Version,
		ContainerdImageStore: !s.options.ClassicImageStore,
		Name:                 machineName(),
		Kernel:               kernelRelease(),
		CgroupVersion:        "2",
		SecurityOptions:      []string{engine.SecuritySeccompBuiltin, "name=cgroupns"},
		Swarm:                engine.SwarmInactive,
		InsecureRegistries:   []string{"127.0.0.0/8", "::1/128"},
		Platform:             "Docker Engine - Community",
		Components:           []string{engine.ComponentEngine, "containerd", "runc", "docker-init"},
		OperatingSystem:      "Debian GNU/Linux 13 (trixie)",
		OSType:               "linux",
		Architecture:         "x86_64",
		CPUs:                 2,
		Memory:               4 << 30,
		DataRoot:             "/var/lib/docker",
		CgroupDriver:         "systemd",
		StorageDriver:        "overlayfs",
		LoggingDriver:        "json-file",
		FirewallBackend:      "iptables",
	}
	if s.options.Engine != nil {
		s.options.Engine(&info)
	}
	return info, nil
}

// The directory and the file that hold the release of the kernel of a
// Linux machine.
const (
	kernelDir  = "/proc/sys/kernel"
	kernelFile = "osrelease"
)

// machineName returns the host name of the machine of the test, or the
// empty text where it cannot be read.
func machineName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

// kernelRelease returns the release of the kernel of the machine of the
// test, or the empty text where it cannot be read.
func kernelRelease() string {
	root, err := os.OpenRoot(kernelDir)
	if err != nil {
		return ""
	}
	content, err := root.ReadFile(kernelFile)
	if closeErr := root.Close(); err != nil || closeErr != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

// Requests returns the requests to a registry that the server was asked
// to make, in their order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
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

// mergedLabels returns the labels of a container: those of its image, each
// replaced by a label of the same name that its specification sets.
func mergedLabels(image, spec map[string]string) map[string]string {
	merged := copyLabels(image)
	for key, value := range spec {
		merged[key] = value
	}
	return merged
}

// copyLabels returns a copy of labels that the caller may keep.
func copyLabels(labels map[string]string) map[string]string {
	copied := make(map[string]string, len(labels))
	for key, value := range labels {
		copied[key] = value
	}
	return copied
}
