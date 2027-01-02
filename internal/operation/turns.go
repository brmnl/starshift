package operation

import (
	"context"

	"github.com/brmnl/starshift/internal/deploy"
)

// turns gives the services of one server the server-wide lock one after
// another. The lock excludes other operations; a Guard holds it at most once,
// so two services of one operation that change the ingress at the same time
// wait for each other here. The time of the attempt to take the lock counts
// from the turn of the service, so that a wait for another service of the
// same operation is no reason for a refusal.
type turns struct {
	wide deploy.ServerWide
	// turn holds one value while no service has its turn.
	turn chan struct{}
}

func newTurns(wide deploy.ServerWide) *turns {
	t := &turns{wide: wide, turn: make(chan struct{}, 1)}
	t.turn <- struct{}{}
	return t
}

// TakeServerWide waits for the turn and takes the lock. Without the lock the
// turn goes on to the next service.
func (t *turns) TakeServerWide(ctx context.Context) error {
	select {
	case <-t.turn:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := t.wide.TakeServerWide(ctx); err != nil {
		t.turn <- struct{}{}
		return err
	}
	return nil
}

// ReleaseServerWide gives the lock up and passes the turn on. Only a service
// that took the lock calls it, once for each time.
func (t *turns) ReleaseServerWide(ctx context.Context) error {
	err := t.wide.ReleaseServerWide(ctx)
	t.turn <- struct{}{}
	return err
}
