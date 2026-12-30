//go:build integration

package switchtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// keptConnections is the number of idle connections that the load of
	// the kind http1Kept keeps open.
	keptConnections = 16
	// postEvery makes every fifth request a POST request: 20 %.
	postEvery = 5
	// heldStreams and heldSockets are the numbers of server-sent event
	// streams and of WebSocket connections held open on B.
	heldStreams = 10
	heldSockets = 10
	// silence is the time without an event after which a server-sent
	// event stream counts as closed. The application sends one event
	// every second.
	silence = 10 * time.Second
)

// rates returns the requests per second of each row of the load (ING-036).
// HTTP/3 is not part of the harness.
func rates() map[row]int {
	return map[row]int{
		{targetA, http1New}:  50,
		{targetA, http1Kept}: 100,
		{targetA, http2}:     100,
		{targetB, http1New}:  20,
		{targetB, http1Kept}: 20,
		{targetB, http2}:     20,
	}
}

// dialer opens the connections of the load to the ingress. It stands in
// for the added latency of the arrangement: what a client writes reaches
// the ingress after the delay. The opening of a connection and the
// direction from the ingress to the client are not delayed. A request on a
// new connection therefore reaches the ingress two delays after the
// connection was accepted, because the client writes twice in the TLS
// handshake, and a request on an open connection one delay after it was
// written.
type dialer struct {
	// address is the address and port of the ingress.
	address string
	delay   time.Duration

	mu    sync.Mutex
	shut  bool
	conns map[*delayedConn]struct{}
	pumps sync.WaitGroup
}

func newDialer(address string, delay time.Duration) *dialer {
	return &dialer{address: address, delay: delay, conns: map[*delayedConn]struct{}{}}
}

// dial connects to the ingress, whatever address the caller names.
func (d *dialer) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	var nd net.Dialer
	conn, err := nd.DialContext(ctx, "tcp", d.address)
	if err != nil || d.delay == 0 {
		return conn, err
	}
	delayed := &delayedConn{Conn: conn, delay: d.delay, wake: make(chan struct{}, 1)}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.shut {
		return nil, errors.Join(net.ErrClosed, conn.Close())
	}
	d.conns[delayed] = struct{}{}
	d.pumps.Go(func() {
		delayed.pump()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.conns, delayed)
	})
	return delayed, nil
}

// close closes every connection that is still open and waits until all
// have ended. No connection is opened afterwards.
func (d *dialer) close() {
	d.mu.Lock()
	d.shut = true
	for conn := range d.conns {
		conn.closeAfter(0)
	}
	d.mu.Unlock()
	d.pumps.Wait()
}

// delayedConn is a connection whose writes reach the peer after a delay,
// in their order. A write returns at once, as it does on a connection with
// latency, and the end of the connection is delayed like a write.
type delayedConn struct {
	net.Conn
	delay time.Duration

	mu     sync.Mutex
	queue  []delayedWrite
	closed bool
	err    error
	// wake tells the pump that the queue is no longer empty.
	wake chan struct{}
}

// delayedWrite is one write, or the end of the connection.
type delayedWrite struct {
	due  time.Time
	data []byte
	end  bool
}

func (c *delayedConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.err != nil:
		return 0, c.err
	case c.closed:
		return 0, net.ErrClosed
	}
	c.queue = append(c.queue, delayedWrite{due: time.Now().Add(c.delay), data: bytes.Clone(p)})
	c.signal()
	return len(p), nil
}

func (c *delayedConn) Close() error {
	c.closeAfter(c.delay)
	return nil
}

// closeAfter ends the connection after the writes that are queued, and
// not before the delay has passed.
func (c *delayedConn) closeAfter(delay time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.queue = append(c.queue, delayedWrite{due: time.Now().Add(delay), end: true})
	c.signal()
}

func (c *delayedConn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// pump passes the queued writes to the connection when they are due. It
// returns when it has closed the connection.
func (c *delayedConn) pump() {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.mu.Unlock()
			<-c.wake
			continue
		}
		next := c.queue[0]
		c.queue = c.queue[1:]
		failed := c.err != nil
		c.mu.Unlock()

		time.Sleep(time.Until(next.due))
		var err error
		switch {
		case next.end:
			err = c.Conn.Close()
		case !failed:
			_, err = c.Conn.Write(next.data)
		}
		if err != nil {
			// The next write of the owner reports the error.
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
		}
		if next.end {
			return
		}
	}
}

// client sends the requests of one row of the load.
type client struct {
	row       row
	url       string
	transport *http.Transport
	http      *http.Client
}

// newClient returns the client of a row. The kinds differ in the protocol
// and in how connections are used. No client follows a redirect.
func newClient(r row, d *dialer, roots *x509.CertPool) *client {
	transport := &http.Transport{
		DialContext:         d.dial,
		TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second,
		Protocols:           new(http.Protocols),
		DisableCompression:  true,
	}
	switch r.kind {
	case http1New:
		transport.Protocols.SetHTTP1(true)
		transport.DisableKeepAlives = true
	case http1Kept:
		// The pool keeps this number of idle connections. A request that
		// finds none idle opens a further connection, so that the rate
		// does not depend on response times.
		transport.Protocols.SetHTTP1(true)
		transport.MaxIdleConnsPerHost = keptConnections
	case http2:
		transport.Protocols.SetHTTP2(true)
	}
	host := hostA
	if r.target == targetB {
		host = hostB
	}
	return &client{
		row:       r,
		url:       "https://" + host + "/",
		transport: transport,
		http: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// load is the load of one period: requests at constant rates on A and B
// and, where wanted, long-lived connections on B.
type load struct {
	name     string
	timeout  time.Duration
	postBody []byte
	postSum  string
	dialer   *dialer
	clients  []*client

	// stop ends the generators. Requests that were sent are completed.
	stop       chan struct{}
	generators sync.WaitGroup
	pending    sync.WaitGroup
	// release ends the long-lived connections.
	release context.CancelFunc
	held    sync.WaitGroup

	mu          sync.Mutex
	requests    []request
	streams     []string
	connections []connection
	refused     []string
}

// startLoad starts the load. The caller ends it with finish.
func startLoad(ctx context.Context, name, address string, delay, timeout time.Duration, roots *x509.CertPool, longLived bool) *load {
	l := &load{
		name:     name,
		timeout:  timeout,
		postBody: bytes.Repeat([]byte("starshift switchtest "), postSize/21+1)[:postSize],
		dialer:   newDialer(address, delay),
		stop:     make(chan struct{}),
	}
	l.postSum = checksum(l.postBody)
	for r, rate := range rates() {
		c := newClient(r, l.dialer, roots)
		l.clients = append(l.clients, c)
		l.generators.Go(func() { l.generate(ctx, c, rate) })
	}
	heldContext, release := context.WithCancel(ctx)
	l.release = release
	if longLived {
		events := newClient(row{targetB, http1New}, l.dialer, roots)
		l.clients = append(l.clients, events)
		for range heldStreams {
			l.held.Go(func() { l.holdStreams(heldContext, events) })
		}
		for range heldSockets {
			l.held.Go(func() { l.holdSockets(heldContext, roots) })
		}
	}
	return l
}

// finish stops the generators, waits until every request has ended, and
// ends the long-lived connections.
func (l *load) finish() {
	close(l.stop)
	l.generators.Wait()
	l.pending.Wait()
	l.release()
	l.held.Wait()
	for _, c := range l.clients {
		c.transport.CloseIdleConnections()
	}
	l.dialer.close()
}

// generate sends requests at a constant rate, each at its own time and
// whatever became of the earlier ones.
func (l *load) generate(ctx context.Context, c *client, rate int) {
	interval := time.Second / time.Duration(rate)
	start := time.Now()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for i := 0; ; i++ {
		timer.Reset(time.Until(start.Add(time.Duration(i) * interval)))
		select {
		case <-l.stop:
			return
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		id := fmt.Sprintf("%s-%s-%d-%07d", l.name, c.row.target, c.row.kind, i)
		post := i%postEvery == postEvery-1
		l.pending.Go(func() {
			r := l.do(ctx, c, id, post)
			l.mu.Lock()
			defer l.mu.Unlock()
			l.requests = append(l.requests, r)
		})
	}
}

// do sends one request and checks its response.
func (l *load) do(ctx context.Context, c *client, id string, post bool) request {
	r := request{id: id, target: c.row.target, kind: c.row.kind, post: post}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	// The client library can write a request a second time without
	// telling its caller. The trace counts the writes.
	var attempts atomic.Int32
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { attempts.Add(1) },
	})
	method, body := http.MethodGet, io.Reader(http.NoBody)
	if post {
		method, body = http.MethodPost, bytes.NewReader(l.postBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url, body)
	if err != nil {
		r.failure, r.detail = "request not built", err.Error()
		return r
	}
	if post {
		// Without a way to read the body again, the library does not
		// send a POST request a second time.
		req.GetBody = nil
	}
	req.Header.Set(headerID, id)

	r.sent = time.Now()
	resp, err := c.http.Do(req)
	r.attempts = int(attempts.Load())
	if err != nil {
		r.failure, r.detail = describe(err), err.Error()
		return r
	}
	r.release = resp.Header.Get(headerRelease)
	content, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	r.attempts = int(attempts.Load())
	switch {
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		r.failure = fmt.Sprintf("status %d", resp.StatusCode)
	case err != nil:
		r.failure, r.detail = "truncated body", err.Error()
	case checksum(content) != resp.Header.Get(headerChecksum):
		r.failure = "wrong checksum"
	case !bytes.Equal(content, responseBody(id)):
		r.failure = "response of another request"
	case post && resp.Header.Get(headerReceived) != l.postSum:
		r.failure = "request body altered"
	}
	return r
}

// describe names the kind of an error of a client.
func describe(err error) string {
	var (
		timeout     net.Error
		certificate *tls.CertificateVerificationError
		record      tls.RecordHeaderError
		alert       tls.AlertError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.As(err, &certificate), errors.As(err, &record), errors.As(err, &alert):
		return "TLS error"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "closed without a response"
	default:
		return "connection error"
	}
}

// holdStreams keeps one server-sent event stream of B open. A stream that
// ends is recorded and opened again.
func (l *load) holdStreams(ctx context.Context, c *client) {
	for ctx.Err() == nil {
		err := readEvents(ctx, c)
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		l.streams = append(l.streams, fmt.Sprintf("%s: %v", time.Now().Format(time.TimeOnly), err))
		l.mu.Unlock()
		sleep(ctx, 100*time.Millisecond)
	}
}

// readEvents reads one server-sent event stream until it ends. It always
// returns an error, because the stream of the application never ends.
func readEvents(ctx context.Context, c *client) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := errors.New("no event within " + silence.String())
	watchdog := time.AfterFunc(silence, func() { cancel(quiet) })
	defer watchdog.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+hostB+eventsPath, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return errors.Join(fmt.Errorf("status %d", resp.StatusCode), resp.Body.Close())
	}
	buffer := make([]byte, 512)
	for {
		_, err := resp.Body.Read(buffer)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				err = cause
			}
			return errors.Join(err, resp.Body.Close())
		}
		watchdog.Reset(silence)
	}
}

// holdSockets keeps one WebSocket connection of B open. The life of every
// connection that ends is recorded, and the connection is opened again at
// once.
func (l *load) holdSockets(ctx context.Context, roots *x509.CertPool) {
	for ctx.Err() == nil {
		c, err := l.holdSocket(ctx, roots)
		if ctx.Err() != nil {
			return
		}
		l.mu.Lock()
		if c.opened.IsZero() {
			l.refused = append(l.refused, fmt.Sprintf("%s: %v", time.Now().Format(time.TimeOnly), err))
		} else {
			l.connections = append(l.connections, c)
		}
		l.mu.Unlock()
		if c.opened.IsZero() {
			sleep(ctx, 100*time.Millisecond)
		}
	}
}

// holdSocket opens a WebSocket connection to B through the ingress and
// reads it until it ends. The returned connection has no opening time when
// it could not be opened.
func (l *load) holdSocket(ctx context.Context, roots *x509.CertPool) (connection, error) {
	var c connection
	raw, err := l.dialer.dial(ctx, "", "")
	if err != nil {
		return c, err
	}
	conn := tls.Client(raw, &tls.Config{RootCAs: roots, ServerName: hostB, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
	// The end of the load closes the connection, which ends the read.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() {
		stop()
		// The connection is closed twice when the load has ended. The
		// error of the read or of the handshake is the one that counts.
		_ = conn.Close()
	}()
	if err := conn.HandshakeContext(ctx); err != nil {
		return c, err
	}

	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return c, err
	}
	key := base64.StdEncoding.EncodeToString(nonce)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+hostB+socketPath, http.NoBody)
	if err != nil {
		return c, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if err := req.Write(conn); err != nil {
		return c, err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return c, err
	}
	if err := resp.Body.Close(); err != nil {
		return c, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != acceptKey(key) {
		return c, fmt.Errorf("no WebSocket connection: status %d", resp.StatusCode)
	}

	c.opened = time.Now()
	for {
		opcode, payload, err := readFrame(reader)
		c.ended = time.Now()
		if err != nil {
			return c, err
		}
		if opcode == opcodeClose {
			c.closeFrame = true
			return c, writeFrame(conn, opcodeClose, payload, true)
		}
	}
}
