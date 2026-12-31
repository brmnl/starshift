package fault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/script"
)

// ErrNoSessions is the error of Runner.Start when the runner of the
// server starts no lock session.
var ErrNoSessions = errors.New("fault: the runner of the server starts no lock session")

// Runner is the runner of the fixed scripts of one server behind an
// injector. It runs a script as script.Runner does and starts a lock
// session as script.StreamRunner does.
type Runner struct {
	injector *Injector
	server   string
	inner    script.Runner
}

var (
	_ script.Runner       = (*Runner)(nil)
	_ script.StreamRunner = (*Runner)(nil)
)

// Runner returns the runner of the fixed scripts of a server as the run
// sees it: every script that runs to its end is a step boundary. After an
// interruption a script fails with an error that wraps ErrProcessDied or
// ErrConnectionLost.
//
// A fixed script is never carried out late: it ends before the next
// holder of the lock begins (docs/design/locking.md, section 5).
func (i *Injector) Runner(server string, inner script.Runner) *Runner {
	return &Runner{injector: i, server: server, inner: inner}
}

// pathValue is the position of the path among the values of a script
// that changes a file: the state directory and the operation come before
// it (package script, Directory). readPathValue is its position among the
// values of a script that reads: only the state directory comes before it
// (package script, Reader).
const (
	pathValue     = 2
	readPathValue = 1
)

// statePrefix is the first part of the name of every script that changes
// or reads a file of the state directory.
const statePrefix = "state-"

// readsOnly reports whether a script reads the state directory and
// changes nothing.
func readsOnly(s script.Script) bool {
	return s.Name() == script.StateRead().Name() || s.Name() == script.StateList().Name()
}

// Run passes a script through the injector.
func (r *Runner) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	call := Call{Server: r.server, Interface: FixedScript, Op: s.Name(), Changes: !readsOnly(s)}
	if strings.HasPrefix(s.Name(), statePrefix) {
		position := pathValue
		if readsOnly(s) {
			position = readPathValue
		}
		if fields := bytes.SplitN(values, []byte{0}, position+2); len(fields) == position+2 {
			call.Path = string(fields[position])
		}
	}
	var out script.Output
	var err error
	cause := r.injector.step(ctx, call, func(ctx context.Context) (string, error) {
		out, err = r.inner.Run(ctx, s, values)
		return "", err
	})
	if cause != nil {
		return script.Output{}, fmt.Errorf("%s: %w", s.Name(), cause)
	}
	return out, err
}

// Start starts a lock session on the server. The start is no step
// boundary: a lock session is the lock of the run, and its loss is the
// interruption LockLost. After the death of the process, and after the
// loss of the connection to the server, no session is started. A session
// that runs at an interruption is not ended here: the run ends it when it
// returns, as the end of the program does.
func (r *Runner) Start(ctx context.Context, s script.Script, values []byte) (script.Stream, error) {
	starter, ok := r.inner.(script.StreamRunner)
	if !ok {
		return nil, ErrNoSessions
	}
	if cause := r.injector.unreachable(r.server); cause != nil {
		return nil, fmt.Errorf("%s: %w", s.Name(), cause)
	}
	return starter.Start(ctx, s, values)
}
