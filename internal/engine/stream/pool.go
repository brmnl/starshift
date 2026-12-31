package stream

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

// pool counts the engine streams of one Engine. It holds at most limit
// streams at the same time: a stream takes a place when it is opened and
// gives it back when it is closed. The pool keeps no stream for a later
// request.
type pool struct {
	dial Dial
	// places holds one entry for each stream that is open or being
	// opened.
	places chan struct{}
	// done is closed when the pool is closed.
	done chan struct{}

	mu     sync.Mutex
	closed bool
	leases map[*lease]struct{}
}

// newPool returns a pool that opens its streams with the dialler and
// holds at most limit of them.
func newPool(dial Dial, limit int) *pool {
	return &pool{
		dial:   dial,
		places: make(chan struct{}, limit),
		done:   make(chan struct{}),
		leases: map[*lease]struct{}{},
	}
}

// open opens a stream. When the pool holds its limit of streams, it waits
// for a free place until the context ends or the pool is closed.
func (p *pool) open(ctx context.Context) (*lease, error) {
	select {
	case <-p.done:
		return nil, ErrClosed
	default:
	}
	select {
	case p.places <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-p.done:
		return nil, ErrClosed
	}
	stream, err := p.dial(ctx)
	if err != nil {
		<-p.places
		return nil, err
	}
	l := &lease{Stream: stream, pool: p}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.Join(ErrClosed, l.Close())
	}
	p.leases[l] = struct{}{}
	p.mu.Unlock()
	return l, nil
}

// used returns the number of places that are taken.
func (p *pool) used() int {
	return len(p.places)
}

// close closes every stream of the pool and refuses every later one. A
// second call does nothing.
func (p *pool) close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	close(p.done)
	streams := make([]*lease, 0, len(p.leases))
	for l := range p.leases {
		streams = append(streams, l)
	}
	p.mu.Unlock()
	var problems []error
	for _, l := range streams {
		problems = append(problems, l.Close())
	}
	return errors.Join(problems...)
}

// lease is one stream of a pool. Its place is free again when Close has
// returned.
type lease struct {
	Stream
	pool *pool

	once sync.Once
	err  error
}

// Close closes the stream and gives its place back. A second call returns
// the result of the first.
func (l *lease) Close() error {
	l.once.Do(func() {
		l.err = l.Stream.Close()
		l.pool.mu.Lock()
		delete(l.pool.leases, l)
		l.pool.mu.Unlock()
		<-l.pool.places
	})
	return l.err
}

// conn makes a stream a connection for the HTTP client. A stream has no
// addresses and no deadlines: the context of a request bounds it, and the
// stream of a request whose context has ended is closed.
type conn struct {
	*lease
}

func (conn) LocalAddr() net.Addr              { return address{} }
func (conn) RemoteAddr() net.Addr             { return address{} }
func (conn) SetDeadline(time.Time) error      { return nil }
func (conn) SetReadDeadline(time.Time) error  { return nil }
func (conn) SetWriteDeadline(time.Time) error { return nil }

// address is the address of both ends of a stream.
type address struct{}

func (address) Network() string { return "engine-stream" }
func (address) String() string  { return "engine-stream" }
