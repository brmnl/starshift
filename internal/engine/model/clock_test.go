package model

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A deadline of the clock ends its context when the clock reaches it, and
// not before, with the cause context.DeadlineExceeded.
func TestClock_WithTimeout(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		advance time.Duration
		ended   bool
	}{
		{"before_the_deadline", 30 * time.Second, 29 * time.Second, false},
		{"at_the_deadline", 30 * time.Second, 30 * time.Second, true},
		{"after_the_deadline", 30 * time.Second, time.Hour, true},
		{"no_time", 0, 0, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clock := NewClock()
			ctx, cancel := clock.WithTimeout(context.Background(), test.timeout)
			defer cancel()
			clock.Advance(test.advance)
			if got := ctx.Err() != nil; got != test.ended {
				t.Fatalf("context has ended: got %t, want %t", got, test.ended)
			}
			if test.ended && !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
				t.Errorf("cause: got %v, want context.DeadlineExceeded", context.Cause(ctx))
			}
		})
	}
}

// The earlier of two deadlines applies, the function of a deadline
// releases it, and the end of the parent ends the context.
func TestClock_NestedAndReleased(t *testing.T) {
	clock := NewClock()
	outer, cancelOuter := clock.WithTimeout(context.Background(), 10*time.Second)
	defer cancelOuter()
	inner, cancelInner := clock.WithTimeout(outer, time.Minute)
	defer cancelInner()
	if at, ok := clock.deadline(inner); !ok || at.Sub(clock.Now()) != 10*time.Second {
		t.Errorf("deadline of the inner context: got %v and %t, want that of the outer one", at.Sub(clock.Now()), ok)
	}

	released, cancel := clock.WithTimeout(context.Background(), time.Second)
	cancel()
	if !errors.Is(context.Cause(released), context.Canceled) {
		t.Errorf("cause of a released context: got %v, want context.Canceled", context.Cause(released))
	}
	clock.mu.Lock()
	timers := len(clock.timers)
	clock.mu.Unlock()
	if timers != 2 {
		t.Errorf("deadlines that the clock keeps: got %d, want 2", timers)
	}

	parent, cancelParent := context.WithCancel(context.Background())
	child, cancelChild := clock.WithTimeout(parent, time.Minute)
	defer cancelChild()
	cancelParent()
	if child.Err() == nil {
		t.Error("child of an ended context: got a context that has not ended, want one that has")
	}
}

// A sleep moves the clock by its time, or to the deadline of its context
// when that comes first. A deadline of another clock, or one in real
// time, does not count.
func TestClock_Sleep(t *testing.T) {
	clock := NewClock()
	start := clock.Now()
	if err := clock.Sleep(context.Background(), 5*time.Second); err != nil {
		t.Errorf("Sleep: got %v, want no error", err)
	}
	if got := clock.Now().Sub(start); got != 5*time.Second {
		t.Errorf("time on the clock after the sleep: got %v, want 5s", got)
	}

	limited, cancel := clock.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := clock.Sleep(limited, 5*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Sleep past the deadline: got %v, want context.DeadlineExceeded", err)
	}
	if got := clock.Now().Sub(start); got != 7*time.Second {
		t.Errorf("time on the clock after the sleep to the deadline: got %v, want 7s", got)
	}
	if err := clock.Sleep(limited, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Sleep with an ended context: got %v, want context.DeadlineExceeded", err)
	}
	if got := clock.Now().Sub(start); got != 7*time.Second {
		t.Errorf("time on the clock after a sleep with an ended context: got %v, want 7s", got)
	}

	foreign, cancelForeign := NewClock().WithTimeout(context.Background(), time.Second)
	defer cancelForeign()
	inRealTime, cancelReal := context.WithTimeout(foreign, time.Hour)
	defer cancelReal()
	if err := clock.Sleep(inRealTime, 5*time.Second); err != nil {
		t.Errorf("Sleep with deadlines that are not of this clock: got %v, want no error", err)
	}
	if got := clock.Now().Sub(start); got != 12*time.Second {
		t.Errorf("time on the clock: got %v, want 12s", got)
	}
}
