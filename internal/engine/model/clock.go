package model

import (
	"context"
	"sync"
	"time"
)

// Clock is the time of a model. It moves only when a test or a request of
// the model moves it: nothing waits in real time. One clock may serve
// several servers.
//
// A deadline of the model is a deadline on this clock. WithTimeout returns
// a context that carries one; the deadline of a context of the standard
// library is in real time, which a model never reaches, so the model
// ignores it.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers map[*timer]struct{}
}

// timer is the deadline of one context of WithTimeout.
type timer struct {
	at     time.Time
	cancel context.CancelCauseFunc
}

// deadlineKey is the key under which a context carries its deadline on a
// clock.
type deadlineKey struct{}

// deadline is the value of deadlineKey.
type deadline struct {
	clock *Clock
	at    time.Time
}

// NewClock returns a clock that shows the time of the examples of the
// design: 29 December 2026, 14:30:15 UTC.
func NewClock() *Clock {
	return &Clock{
		now:    time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC),
		timers: map[*timer]struct{}{},
	}
}

// Now returns the time of the clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d. Every context of WithTimeout whose
// deadline has passed by then is cancelled with the cause
// context.DeadlineExceeded.
func (c *Clock) Advance(d time.Duration) {
	if d > 0 {
		c.advanceTo(c.Now().Add(d))
	}
}

// advanceTo moves the clock forward to a time. A time that is not later
// than the clock changes nothing.
func (c *Clock) advanceTo(to time.Time) {
	c.mu.Lock()
	if to.After(c.now) {
		c.now = to
	}
	var due []*timer
	for t := range c.timers {
		if !t.at.After(c.now) {
			due = append(due, t)
			delete(c.timers, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.cancel(context.DeadlineExceeded)
	}
}

// WithTimeout returns a context that is cancelled when the clock has moved
// forward by d, with the cause context.DeadlineExceeded. Code under test
// that bounds a request of the model takes its deadlines from here, in
// the place of context.WithTimeout. The returned function releases the
// deadline and must be called.
func (c *Clock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	c.mu.Lock()
	at := c.now.Add(d)
	if earlier, ok := c.deadline(ctx); ok && earlier.Before(at) {
		at = earlier
	}
	t := &timer{at: at, cancel: cancel}
	passed := !at.After(c.now)
	if !passed {
		c.timers[t] = struct{}{}
	}
	c.mu.Unlock()
	if passed {
		cancel(context.DeadlineExceeded)
	}
	ctx = context.WithValue(ctx, deadlineKey{}, deadline{clock: c, at: at})
	return ctx, func() {
		c.mu.Lock()
		delete(c.timers, t)
		c.mu.Unlock()
		cancel(context.Canceled)
	}
}

// Sleep moves the clock forward by d, or to the deadline that ctx carries
// on this clock when that comes first. It returns nil after the full time
// and the cause of the end of ctx otherwise. Code under test that waits
// between two observations sleeps here.
func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	target := c.Now().Add(d)
	if at, ok := c.deadline(ctx); ok && at.Before(target) {
		c.advanceTo(at)
		return context.Cause(ctx)
	}
	c.advanceTo(target)
	return nil
}

// deadline returns the deadline that ctx carries on this clock.
func (c *Clock) deadline(ctx context.Context) (time.Time, bool) {
	value, ok := ctx.Value(deadlineKey{}).(deadline)
	if !ok || value.clock != c {
		return time.Time{}, false
	}
	return value.at, true
}
