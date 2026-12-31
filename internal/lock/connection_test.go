package lock

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/transport"
)

// cutting is a runner whose connection can end. From then on it runs no
// script and starts no session, and it fails as the runner of a real
// connection does: with an error that wraps a
// *transport.ConnectionLostError.
type cutting struct {
	Runner
	server string

	mu   sync.Mutex
	gone bool
}

// cut ends the connection.
func (c *cutting) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gone = true
}

func (c *cutting) lost() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.gone {
		return nil
	}
	return fmt.Errorf("run the fixed script: %w", &transport.ConnectionLostError{Server: c.server})
}

func (c *cutting) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	if err := c.lost(); err != nil {
		return script.Output{}, err
	}
	return c.Runner.Run(ctx, s, values)
}

func (c *cutting) Start(ctx context.Context, s script.Script, values []byte) (script.Stream, error) {
	if err := c.lost(); err != nil {
		return nil, err
	}
	return c.Runner.Start(ctx, s, values)
}

// A fixed script reports that the connection to the server has ended: the
// server is lost at once, before a heartbeat fails. The change that met
// the end has an unknown outcome and keeps the error of the connection;
// every later change is refused as on a lost server.
//
// Spec: STA-012
func TestGuard_ConnectionEnds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// meet makes the call that meets the end of the connection.
		meet func(t *testing.T, guard *Guard, path string) error
		// unknown is true when the call may have changed the server, so
		// that its error is the one of the connection and no LostError.
		unknown bool
	}{
		{
			name: "change_of_a_file",
			meet: func(t *testing.T, guard *Guard, path string) error {
				t.Helper()
				return guard.WriteFile(within(t), path, []byte("late"))
			},
			unknown: true,
		},
		{
			name: "server_wide_lock",
			meet: func(t *testing.T, guard *Guard, _ string) error {
				t.Helper()
				return guard.TakeServerWide(within(t))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sites, servers := newSites(t, "web1", "web2")
			namespace := shop(t)
			line := &cutting{Runner: sites[0].runner, server: "web1"}
			servers[0].Runner = line
			// No heartbeat is sent during the test, so that a heartbeat
			// cannot be the first to find the loss.
			timing := quick()
			timing.beat = time.Hour
			set, err := timing.take(within(t), requestOf(t, operation), servers)
			if err != nil {
				t.Fatalf("take: got %v, want the locks", err)
			}
			releaseAtEnd(t, set)
			guards := set.Guards()
			path := namespace.Dir() + "/marker"

			line.cut()
			err = tt.meet(t, guards[0], path)
			var ended *transport.ConnectionLostError
			var lost *LostError
			if !errors.As(err, &ended) || ended.Server != "web1" {
				t.Fatalf("call that met the end of the connection: got %v, want an error that states the lost connection to web1", err)
			}
			if got := errors.As(err, &lost); got == tt.unknown {
				t.Errorf("call that met the end of the connection: got %v; a LostError, which states that nothing was changed: got %t, want %t", err, got, !tt.unknown)
			}
			if got := guards[0].State(); got != Lost {
				t.Fatalf("state of web1 at once after the call: got %s, want lost", got)
			}
			lost = wantLost(t, guards[0])
			if !errors.As(lost.Cause, &ended) {
				t.Errorf("cause of the loss: got %v, want the lost connection", lost.Cause)
			}
			later := map[string]error{
				"WriteFile":      guards[0].WriteFile(within(t), path, []byte("later")),
				"MakeDir":        guards[0].MakeDir(within(t), namespace.ServicesDir()),
				"RemoveFile":     guards[0].RemoveFile(within(t), path),
				"TakeServerWide": guards[0].TakeServerWide(within(t)),
			}
			for name, err := range later {
				if !errors.As(err, &lost) || lost.Server != "web1" {
					t.Errorf("%s on the lost server: got %v, want a LostError for web1", name, err)
				}
			}
			if _, exists := sites[0].read(path); exists {
				t.Errorf("got the file, want no change after the loss")
			}

			// The session of the lost server is ended at once, and the
			// other server is not affected.
			await(t, "free lock on web1", func() bool { return sites[0].free(namespace.Lock().File) })
			if err := guards[1].WriteFile(within(t), path, []byte("on web2")); err != nil {
				t.Errorf("WriteFile on web2: got %v, want no error", err)
			}
			if err := set.Release(within(t)); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
			sites[1].wantFree(namespace.Lock())
		})
	}
}
