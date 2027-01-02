package operation

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
)

// single is a server-wide lock that, as a Guard does, refuses a second taking
// while it is held.
type single struct {
	held    atomic.Bool
	taken   atomic.Int32
	refused error
}

func (s *single) TakeServerWide(context.Context) error {
	if s.refused != nil {
		return s.refused
	}
	if !s.held.CompareAndSwap(false, true) {
		return errors.New("the operation holds the server-wide lock already")
	}
	s.taken.Add(1)
	return nil
}

func (s *single) ReleaseServerWide(context.Context) error {
	s.held.Store(false)
	return nil
}

// Services of one operation that change the ingress of a server at the same
// time hold the server-wide lock one after another, also when the changes
// together take longer than the limit for another holder.
//
// Spec: REL-018
func TestTurns_OneServiceAfterAnother(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		wide := &single{}
		queue := newTurns(wide)
		var inside atomic.Int32
		var group sync.WaitGroup
		for range 4 {
			group.Go(func() {
				if err := queue.TakeServerWide(t.Context()); err != nil {
					t.Errorf("TakeServerWide: got %v, want the lock", err)
					return
				}
				if got := inside.Add(1); got != 1 {
					t.Errorf("services that hold the lock: got %d, want 1", got)
				}
				time.Sleep(20 * time.Second)
				inside.Add(-1)
				if err := queue.ReleaseServerWide(t.Context()); err != nil {
					t.Errorf("ReleaseServerWide: got %v, want no error", err)
				}
			})
		}
		group.Wait()
		if got := wide.taken.Load(); got != 4 {
			t.Errorf("times the lock was taken: got %d, want 4", got)
		}
	})
}

// A service that does not get the lock passes its turn on, and the wait for
// the turn ends with the context.
//
// Spec: REL-018
func TestTurns_PassedOnAndEnded(t *testing.T) {
	t.Parallel()
	refused := errors.New("another operation holds the lock")
	wide := &single{refused: refused}
	queue := newTurns(wide)
	for range 2 {
		if err := queue.TakeServerWide(t.Context()); !errors.Is(err, refused) {
			t.Fatalf("TakeServerWide: got %v, want %v", err, refused)
		}
	}
	wide.refused = nil
	if err := queue.TakeServerWide(t.Context()); err != nil {
		t.Fatalf("TakeServerWide: got %v, want the lock", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := queue.TakeServerWide(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("TakeServerWide behind a service that holds the lock: got %v, want %v", err, context.Canceled)
	}
}

// Services that work at the same time tell their ends at the same time.
//
// Spec: REL-018
func TestWatch_ServicesAtTheSameTime(t *testing.T) {
	t.Parallel()
	d := &deployment{request: Request{Events: &recorder{}}}
	s := &site{told: map[string]bool{}}
	watch := d.watch(s)
	var group sync.WaitGroup
	names := []string{"a", "b", "c", "d"}
	for _, name := range names {
		group.Go(func() { watch(deploy.Progress{Service: name, Ended: true}) })
	}
	group.Wait()
	for _, name := range names {
		if !s.wasTold(name) {
			t.Errorf("end of %s: got none, want it noted", name)
		}
	}
}
