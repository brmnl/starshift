package stream

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// connection stands for a shared connection: it counts the streams that
// its dialler opened and those that are open.
type connection struct {
	opened atomic.Int32
	open   atomic.Int32
	fail   error
}

func (c *connection) dial(context.Context) (Stream, error) {
	if c.fail != nil {
		return nil, c.fail
	}
	c.opened.Add(1)
	c.open.Add(1)
	return &counted{connection: c}, nil
}

// counted is a stream of a connection that carries nothing.
type counted struct {
	connection *connection
	once       sync.Once
}

func (*counted) Read([]byte) (int, error)    { return 0, errors.New("the stream carries nothing") }
func (*counted) Write(p []byte) (int, error) { return len(p), nil }
func (*counted) CloseWrite() error           { return nil }

func (c *counted) Close() error {
	c.once.Do(func() { c.connection.open.Add(-1) })
	return nil
}

// The pool holds at most its limit of streams. A stream that finds no
// place waits for one, and the end of its context ends the wait.
//
// Spec: HST-039
func TestPool_Limit(t *testing.T) {
	ctx := context.Background()
	c := &connection{}
	p := newPool(c.dial, 3)
	var held []*lease
	for range 3 {
		l, err := p.open(ctx)
		if err != nil {
			t.Fatalf("open: got %v, want a stream", err)
		}
		held = append(held, l)
	}
	if p.used() != 3 || c.open.Load() != 3 {
		t.Fatalf("streams: got %d places and %d open, want 3 and 3", p.used(), c.open.Load())
	}

	// A fourth stream waits, and its context ends the wait.
	reason := errors.New("the deadline of the request")
	short, cancel := context.WithCancelCause(ctx)
	time.AfterFunc(30*time.Millisecond, func() { cancel(reason) })
	if _, err := p.open(short); !errors.Is(err, reason) {
		t.Errorf("open without a free place: got %v, want the reason for which the context ended", err)
	}
	if c.opened.Load() != 3 {
		t.Errorf("streams opened: got %d, want 3: a stream without a place is not opened", c.opened.Load())
	}

	// A stream that waits takes the place that a closed stream gives
	// back.
	waiting := make(chan error, 1)
	go func() {
		l, err := p.open(ctx)
		if err == nil {
			held = append(held, l)
		}
		waiting <- err
	}()
	select {
	case err := <-waiting:
		t.Fatalf("open without a free place: got it back with %v, want it to wait", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := held[0].Close(); err != nil {
		t.Errorf("Close: got %v, want no error", err)
	}
	select {
	case err := <-waiting:
		if err != nil {
			t.Errorf("open after a place became free: got %v, want a stream", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("open after a place became free: got no stream within 10 seconds")
	}
	if p.used() != 3 || c.open.Load() != 3 || c.opened.Load() != 4 {
		t.Errorf("streams: got %d places, %d open and %d opened, want 3, 3 and 4", p.used(), c.open.Load(), c.opened.Load())
	}

	// A second Close of a stream gives no second place back.
	if err := held[0].Close(); err != nil {
		t.Errorf("Close a second time: got %v, want no error", err)
	}
	if p.used() != 3 {
		t.Errorf("places after a second Close: got %d, want 3", p.used())
	}
	for _, l := range held[1:] {
		if err := l.Close(); err != nil {
			t.Errorf("Close: got %v, want no error", err)
		}
	}
	if p.used() != 0 || c.open.Load() != 0 {
		t.Errorf("streams after every Close: got %d places and %d open, want none", p.used(), c.open.Load())
	}
}

// A stream that cannot be opened takes no place.
func TestPool_DialFails(t *testing.T) {
	cause := errors.New("the connection ended")
	c := &connection{fail: cause}
	p := newPool(c.dial, 2)
	for range 5 {
		if _, err := p.open(context.Background()); !errors.Is(err, cause) {
			t.Fatalf("open: got %v, want the error of the dialler", err)
		}
	}
	if p.used() != 0 {
		t.Errorf("places after failed openings: got %d, want none", p.used())
	}
}

// Close closes every stream of the pool, ends the wait for a place and
// refuses every later stream.
func TestPool_Close(t *testing.T) {
	ctx := context.Background()
	c := &connection{}
	p := newPool(c.dial, 2)
	for range 2 {
		if _, err := p.open(ctx); err != nil {
			t.Fatalf("open: got %v, want a stream", err)
		}
	}
	waiting := make(chan error, 1)
	go func() {
		_, err := p.open(ctx)
		waiting <- err
	}()
	time.Sleep(30 * time.Millisecond)
	if err := p.close(); err != nil {
		t.Errorf("close: got %v, want no error", err)
	}
	select {
	case err := <-waiting:
		// The wait ended with the pool, or with a place that a closed
		// stream gave back: the stream is refused in both cases.
		if !errors.Is(err, ErrClosed) {
			t.Errorf("open that waited when the pool was closed: got %v, want %v", err, ErrClosed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("open that waited when the pool was closed: got nothing within 10 seconds")
	}
	if _, err := p.open(ctx); !errors.Is(err, ErrClosed) {
		t.Errorf("open after close: got %v, want %v", err, ErrClosed)
	}
	if p.used() != 0 || c.open.Load() != 0 {
		t.Errorf("streams after close: got %d places and %d open, want none", p.used(), c.open.Load())
	}
	if err := p.close(); err != nil {
		t.Errorf("close a second time: got %v, want no error", err)
	}
}

// slow is a stream whose Close waits until it is let go.
type slow struct {
	counted
	closing chan struct{}
	release chan struct{}
}

func (s *slow) Close() error {
	close(s.closing)
	<-s.release
	return s.counted.Close()
}

// A request that ends in two goroutines at once, by the end of its
// context and by the return of its method, gives its place back before
// either call of end returns.
//
// Spec: HST-039
func TestCall_EndWaitsForTheOtherEnd(t *testing.T) {
	c := &connection{}
	stream := &slow{counted: counted{connection: c}, closing: make(chan struct{}), release: make(chan struct{})}
	p := newPool(func(context.Context) (Stream, error) {
		c.opened.Add(1)
		c.open.Add(1)
		return stream, nil
	}, 1)
	l, err := p.open(context.Background())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	request := &call{request: "ExecStart"}
	if !request.hold(l) {
		t.Fatalf("hold: got false, want the stream held by the request")
	}
	first := make(chan struct{})
	go func() {
		defer close(first)
		request.end()
	}()
	<-stream.closing
	second := make(chan struct{})
	go func() {
		defer close(second)
		request.end()
	}()
	select {
	case <-second:
		t.Fatalf("the second end returned while the first still closed the stream, with %d places taken", p.used())
	case <-time.After(100 * time.Millisecond):
	}
	close(stream.release)
	for _, done := range []chan struct{}{first, second} {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("end did not return after the stream was closed")
		}
	}
	if used := p.used(); used != 0 {
		t.Errorf("places taken after both ends: got %d, want none", used)
	}
}
