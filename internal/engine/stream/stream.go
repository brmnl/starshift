// Package stream implements engine.Engine over the engine stream of a
// server, with the Go client of the Moby project
// (docs/decisions/0022-moby-client-for-the-engine-api.md).
//
// # The engine stream
//
// An engine stream is one session of the shared SSH connection of a server
// that runs the relay command of HST-032, a constant: the session passes
// its standard input and output to the socket of the engine. The requests
// of the Engine API are HTTP on that stream. No other way to an engine
// exists in this package: the HTTP client has one dialler, which opens an
// engine stream, and it is created with none of the options of the library
// that read the environment, with no proxy and with a fixed user agent. No
// variable of the operator machine changes where a request goes
// (docs/spec/02-servers-and-ssh.md, HST-032; docs/spec/16-security.md,
// SEC-020).
//
// # One stream for each request
//
// Every request opens a stream of its own and closes it before its method
// returns, so the session of a request is given back when the request
// ends. No stream is kept for a later request: a kept stream would hold
// one of the eight sessions of the connection (HST-039), which the lock
// sessions and the fixed scripts of the same invocation need as well. The
// streams of an Engine are counted in a pool that never holds more of them
// than a connection has sessions; a request that finds no free place waits
// for one, and its context ends the wait. A request that takes over its
// connection, the start of an exec, keeps its stream until the streams of
// the process have closed or its context has ended.
//
// # The API version
//
// The version of the Engine API is negotiated once for an Engine, before
// its first request: the client asks the engine for its highest version
// and uses the lower of that and its own (F-446). A negotiation that got
// no answer is made again by the next request.
//
// # Errors
//
// Every method returns one of the five error types of package engine. The
// status of an error answer comes from the response hook of the library,
// which sees every answer; the message is the text that the engine sent.
// A status 404 is a NotFoundError or a NoSuchImageError only when the
// message names an object in the form that a fact of
// docs/design/assumptions.md states for the request, and a status 409 is
// a ConflictError whose reason is read from the message. Every other error
// answer is a ResponseError with its status. A request that ended without
// an answer, because the connection was lost, the relay failed or the
// context ended, is a NoAnswerError that wraps the cause: the error of the
// context, a *transport.ConnectionLostError, or a *RelayError.
//
// # Deadlines
//
// A request ends when its context ends: its stream is closed, which ends
// the session, and the method returns a NoAnswerError. What the daemon
// does with a request whose client is gone differs by request
// (docs/design/design.md, section 2, item 7).
package stream

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/transport"
)

// Stream is one engine stream: the two directions of a connection to the
// socket of the engine of a server.
type Stream interface {
	io.Reader
	io.Writer
	// CloseWrite ends the direction to the engine and leaves the other
	// open. The standard input of an exec ends this way.
	CloseWrite() error
	// Close ends the stream. A Read or a Write that waits returns. A
	// second call does nothing.
	Close() error
}

// Dial opens one engine stream. The context bounds the opening only: the
// stream lasts until it is closed.
type Dial func(ctx context.Context) (Stream, error)

// ErrClosed reports a request to an Engine after Close.
var ErrClosed = errors.New("stream: the engine is closed")

// userAgent is the User-Agent header of every request. Without it the
// library sends the version of its module and the operating system and
// architecture of the operator machine.
const userAgent = "starshift"

// pingPath ends the path of the request that negotiates the API version.
const pingPath = "/_ping"

// Engine is the Docker Engine of one server, reached over engine streams.
// It is safe for use by several goroutines.
type Engine struct {
	client *client.Client
	pool   *pool

	// turn holds one entry while a request negotiates the API version,
	// and negotiated states that the version is settled.
	turn       chan struct{}
	negotiated atomic.Bool
}

var _ engine.Engine = (*Engine)(nil)

// New returns the engine behind the dialler. It sends no request. The
// caller closes the Engine before it closes what the dialler opens
// streams on.
func New(dial Dial) (*Engine, error) {
	if dial == nil {
		return nil, errors.New("stream: the engine has no dialler")
	}
	e := &Engine{pool: newPool(dial, transport.MaxSessions), turn: make(chan struct{}, 1)}
	// The one transport of the client. It keeps no stream for a later
	// request, uses no proxy and speaks HTTP/1.1 only.
	requests := &http.Transport{
		DialContext:        e.dial,
		DisableKeepAlives:  true,
		DisableCompression: true,
		Proxy:              nil,
	}
	c, err := client.New(
		client.WithHTTPClient(&http.Client{Transport: requests, CheckRedirect: client.CheckRedirect}),
		client.WithHTTPResponseHook(recordStatus),
		client.WithUserAgent(userAgent),
	)
	if err != nil {
		return nil, err
	}
	e.client = c
	return e, nil
}

// Close ends every stream that is still open, also the stream of a request
// in progress, which then returns a NoAnswerError. No request can be sent
// afterwards.
func (e *Engine) Close() error {
	return errors.Join(e.pool.close(), e.client.Close())
}

// APIVersion returns the version of the Engine API that the requests use.
// Before the first request it is the highest version of the client.
func (e *Engine) APIVersion() string {
	return e.client.ClientVersion()
}

// dial opens the stream of one connection of the client and notes it with
// the request that asked for it. The client names a network and an
// address, which have no meaning here.
func (e *Engine) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	lease, err := e.pool.open(ctx)
	if err != nil {
		return nil, err
	}
	if c, ok := ctx.Value(callKey{}).(*call); ok && !c.hold(lease) {
		// The request has ended meanwhile: nobody would close the stream.
		_ = lease.Close()
		return nil, context.Cause(ctx)
	}
	return conn{lease}, nil
}

// callKey is the key under which the context of a request carries its
// call.
type callKey struct{}

// call is one request in progress: what the hook saw of its answer, and
// the streams that were opened for it.
type call struct {
	// request names the request, for example "ContainerCreate".
	request string
	// ping states that the request is the negotiation of the API version,
	// whose answer is otherwise not the answer of a request.
	ping bool
	// status is the HTTP status of the answer, or 0 while none came.
	status atomic.Int32

	mu      sync.Mutex
	streams []*lease
	// opened states that a stream was opened for the request, and ended
	// that the request has ended.
	opened bool
	ended  bool
}

// begin starts a request: it negotiates the API version when that is not
// done, and returns the context of the request, which carries its call.
// The caller ends the call when the request has ended.
func (e *Engine) begin(ctx context.Context, request string) (context.Context, *call, error) {
	if err := e.negotiate(ctx, request); err != nil {
		return nil, nil, err
	}
	c := &call{request: request}
	return context.WithValue(ctx, callKey{}, c), c, nil
}

// negotiate settles the API version before the first request. One request
// at a time asks the engine; the others wait for it or for the end of
// their own context.
func (e *Engine) negotiate(ctx context.Context, request string) error {
	if e.negotiated.Load() {
		return nil
	}
	select {
	case e.turn <- struct{}{}:
	case <-ctx.Done():
		return &engine.NoAnswerError{Request: request, Err: context.Cause(ctx)}
	}
	defer func() { <-e.turn }()
	if e.negotiated.Load() {
		return nil
	}
	c := &call{request: request, ping: true}
	defer c.end()
	ctx = context.WithValue(ctx, callKey{}, c)
	if _, err := e.client.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true}); err != nil {
		return c.fail(ctx, err)
	}
	e.negotiated.Store(true)
	return nil
}

// hold notes a stream that was opened for the request. It reports false
// when the request has ended.
func (c *call) hold(l *lease) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return false
	}
	c.streams = append(c.streams, l)
	c.opened = true
	return true
}

// sent reports whether a stream was opened for the request. A request
// without one did not leave this machine.
func (c *call) sent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened
}

// end closes the streams of the request, so that its session is given
// back when its method returns. The client closes the stream of a request
// that has ended in a goroutine of its own, later, and the end of the
// context of a request can call end in another goroutine; a stream is
// closed once, whoever comes first. Every call closes every stream of the
// request: a call that comes second waits until the first has given the
// places back, so that no place is still taken when the method returns.
func (c *call) end() {
	c.mu.Lock()
	c.ended = true
	streams := slices.Clone(c.streams)
	c.mu.Unlock()
	for _, l := range streams {
		// A stream that is closed is given up: why it ended matters only
		// to the request, which has its answer or its error by now.
		_ = l.Close()
	}
}

// recordStatus is the response hook of the client. The client returns the
// class of an error answer and not its status; the hook sees the answer
// itself. The answer to the negotiation of the API version travels with
// the context of the first request and is not the answer of that request.
func recordStatus(response *http.Response) {
	if response.Request == nil {
		return
	}
	c, ok := response.Request.Context().Value(callKey{}).(*call)
	if !ok {
		return
	}
	if strings.HasSuffix(response.Request.URL.Path, pingPath) != c.ping {
		return
	}
	c.status.Store(int32(response.StatusCode)) //nolint:gosec // The status of an HTTP answer has three digits.
}
