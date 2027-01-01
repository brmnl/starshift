package transport

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/route"
	"github.com/brmnl/starshift/internal/stop"
)

const (
	// maxRetries is the number of times the establishment of a connection
	// is tried again after a transient failure.
	maxRetries = 3
	// retryBase is the wait before the first retry, before the random
	// factor. Each further retry waits twice as long.
	retryBase = 2 * time.Second

	// The time limits for the authentication on one hop, counted from the
	// moment the client reports the connection to the hop as established.
	authenticationTimeout         = 30 * time.Second
	authenticationTimeoutTerminal = 120 * time.Second

	// controlTimeout limits one control command to the master of a shared
	// connection, which answers on a socket of the operator machine.
	controlTimeout = 5 * time.Second
	// checkInterval is the time between two checks of the master of a
	// shared connection. Each check renews the time that the master stays
	// without a session, so the interval lies well below controlPersist.
	checkInterval = 15 * time.Second
	// closeGrace is the time the master of a shared connection has to end
	// after each request to do so.
	closeGrace = 2 * time.Second
	// watchInterval is the time between two readings of the log of a
	// client that is establishing a connection.
	watchInterval = 50 * time.Millisecond
	// masterLogLimit is the size beyond which the log of the master of a
	// shared connection is emptied.
	masterLogLimit = 256 * 1024
)

// ErrDialerClosed reports the use of a dialer after Close.
var ErrDialerClosed = errors.New("transport: the dialer is closed")

// Target names one server to connect to and what the caller decides for
// its connection.
type Target struct {
	// Server is the name of a server of the configuration.
	Server string
	// Agent states that the client that opens the connection receives the
	// variable SSH_AUTH_SOCK, so that it can use the SSH agent of the
	// operator. Sessions and control commands never receive it.
	Agent bool
}

// Retry describes one retry of the establishment of a connection, for the
// log of the invocation.
type Retry struct {
	// Server is the name of the server.
	Server string
	// Hop is the hop that failed: the name of the server for the server
	// itself, and the address with the position for a jump server.
	Hop string
	// Attempt is the number of the retry, from 1.
	Attempt int
	// Code is the diagnostic of the attempt that failed.
	Code exit.Code
	// Reason states the failure in a few words.
	Reason string
	// Wait is the time before the retry starts.
	Wait time.Duration
}

// DialerOptions holds what a dialer is created from.
type DialerOptions struct {
	// Client is the OpenSSH client, as FindClient returned it.
	Client Client
	// Environment holds the variables that the client receives.
	Environment Environment
	// Configuration is the generated configuration of the invocation.
	Configuration *Configuration
	// File is the path with which the names of the generated files begin,
	// as Configuration.Write returned it.
	File string
	// RuntimeDir is the runtime directory that holds the generated file.
	// The dialer keeps its control sockets in it and removes it with
	// Close.
	RuntimeDir *RuntimeDir
	// Home is the home directory of the account that runs starshift, for
	// which "~" stands in the path of an identity file. OpenSSH takes it
	// from the account and not from the variable HOME, so the caller
	// passes that directory, as to UserConfigurationExists. A value that
	// is no absolute path means that the directory is not known: an
	// identity file in it is then not looked at before a connection.
	Home string
	// Trust holds the trust sources of the invocation, against which the
	// client verifies host keys: the project file and the value of the
	// variable STARSHIFT_KNOWN_HOSTS. With the isolated profile the client
	// reads no other known hosts file; with the operator profile it reads
	// the files of the user and the global files that its configuration
	// names as well, which are the system-wide files where the operator
	// names no others. Host key checking is in force for every
	// connection, and nothing switches it off.
	Trust *Trust
	// OnRetry is called before each retry of the establishment of a
	// connection, from the goroutine that connects. It may be nil.
	OnRetry func(Retry)
	// Sleep waits before a retry: for the duration, or until ctx ends,
	// which is an error. It may be nil: the dialer then waits on the
	// clock.
	Sleep func(ctx context.Context, wait time.Duration) error
}

// Dialer opens the shared connections of one invocation: one connection
// per server, established within the limits and the deadlines of the
// invocation, and retried after a transient failure.
type Dialer struct {
	client        Client
	environment   Environment
	configuration *Configuration
	file          string
	runtime       *RuntimeDir
	home          string
	trust         *Trust
	onRetry       func(Retry)

	// establishing holds one entry for each connection that is being
	// established.
	establishing chan struct{}
	// through holds, for each first jump server in use, one entry for each
	// connection that is being established through it.
	through map[string]chan struct{}

	// The waits and the limits that tests shorten.
	authentication time.Duration
	connectLimit   time.Duration
	controlLimit   time.Duration
	resolveLimit   time.Duration
	check          time.Duration
	grace          time.Duration
	watch          time.Duration
	sessions       int
	sleep          func(ctx context.Context, wait time.Duration) error
	factor         func() float64

	// closing is closed when Close has been called, and connecting counts
	// the connections that are being established.
	closing    chan struct{}
	connecting sync.WaitGroup
	closeOnce  sync.Once
	closeErr   error

	mu       sync.Mutex
	closed   bool
	sequence int
	// servers holds the servers that have a connection or are being
	// connected to; the value is nil while a connection is established.
	servers map[string]*Connection
	// prepared holds the servers behind jump servers whose generated file
	// holds the trust sources of every hop.
	prepared map[string]bool
	// resolutions holds, by its hop, each effective configuration that
	// the client printed or is printing.
	resolutions map[resolutionKey]*resolution
}

// NewDialer returns a dialer for the servers of the configuration. From
// here on the dialer owns the runtime directory: Close ends every
// connection and removes the directory.
func NewDialer(options DialerOptions) (*Dialer, error) {
	switch {
	case !filepath.IsAbs(options.Client.Path):
		return nil, errors.New("transport: the dialer has no OpenSSH client")
	case options.Configuration == nil:
		return nil, errors.New("transport: the dialer has no generated configuration")
	case options.RuntimeDir == nil:
		return nil, errors.New("transport: the dialer has no runtime directory")
	case options.File != filepath.Join(options.RuntimeDir.Path(), configurationName):
		return nil, errors.New("transport: the generated configuration files do not lie in the runtime directory")
	case options.Trust == nil:
		return nil, errors.New("transport: the dialer has no trust sources")
	case options.Trust.runtime != options.RuntimeDir:
		return nil, errors.New("transport: the trust sources were prepared for another runtime directory")
	}
	settings := options.Configuration.settings
	authentication := settings.authenticationTimeout()
	wait := options.Sleep
	if wait == nil {
		wait = sleep
	}
	home := options.Home
	if !filepath.IsAbs(home) {
		home = ""
	}
	return &Dialer{
		client:         options.Client,
		environment:    options.Environment,
		configuration:  options.Configuration,
		file:           options.File,
		runtime:        options.RuntimeDir,
		home:           home,
		trust:          options.Trust,
		onRetry:        options.OnRetry,
		establishing:   make(chan struct{}, settings.connectParallel()),
		through:        map[string]chan struct{}{},
		authentication: authentication,
		connectLimit:   time.Duration(settings.connectTimeoutSeconds()) * time.Second,
		controlLimit:   controlTimeout,
		resolveLimit:   resolveTimeout,
		check:          checkInterval,
		grace:          closeGrace,
		watch:          watchInterval,
		sessions:       MaxSessions,
		sleep:          wait,
		factor:         randomFactor,
		closing:        make(chan struct{}),
		servers:        map[string]*Connection{},
		prepared:       map[string]bool{},
		resolutions:    map[resolutionKey]*resolution{},
	}, nil
}

// throughFirst returns the places for the connections that are being
// established through the first jump server of a server, and nil for a
// server that is reached directly. Two servers have the same first jump
// server when its host and its port are equal, as HST-004 compares them.
func (d *Dialer) throughFirst(server Server) chan struct{} {
	if len(server.Jump) == 0 {
		return nil
	}
	first := route.Identifier([]route.Hop{{Host: server.Jump[0].Host, Port: server.Jump[0].Port}})
	d.mu.Lock()
	defer d.mu.Unlock()
	places, known := d.through[first]
	if !known {
		places = make(chan struct{}, min(maxThroughFirstJump, d.Parallel()))
		d.through[first] = places
	}
	return places
}

// enterEstablishment waits for the places that an attempt to establish a
// connection to a server needs (HST-039) and returns the function that
// gives them up. It reports false when the context ended before. The
// place for the first jump server is taken first: an attempt that waits
// for it keeps none of the places for all servers.
func (d *Dialer) enterEstablishment(ctx context.Context, server Server) (leave func(), entered bool) {
	through := d.throughFirst(server)
	if through != nil {
		select {
		case through <- struct{}{}:
		case <-ctx.Done():
			return nil, false
		}
	}
	select {
	case d.establishing <- struct{}{}:
	case <-ctx.Done():
		if through != nil {
			<-through
		}
		return nil, false
	}
	return func() {
		<-d.establishing
		if through != nil {
			<-through
		}
	}, true
}

// Parallel returns the number of connections that the dialer establishes
// at the same time, over all servers.
func (d *Dialer) Parallel() int {
	return cap(d.establishing)
}

// ConnectResult is the result of ConnectAll for one server.
type ConnectResult struct {
	// Server is the name of the server.
	Server string
	// Connection is the shared connection to the server. It is nil when
	// none was opened.
	Connection *Connection
	// Err states why no connection was opened. It is the diagnostic of the
	// last attempt, or the reason why no attempt was made.
	Err error
	// Attempts is the number of attempts that were started. With zero
	// attempts, nothing was started for the server.
	Attempts int
}

// ConnectAll connects to the servers at the same time, within the limit
// for connections that are being established, and returns one result for
// every target, in the order of the targets. A failure for one server
// does not stop the others, and the call returns when the work for every
// server has ended.
//
// When ctx ends, no new attempt starts: a server for which none was
// started has zero attempts and the reason in its error. The connections
// that were opened stay open; the caller closes them with Close.
func (d *Dialer) ConnectAll(ctx context.Context, targets []Target) []ConnectResult {
	results := make([]ConnectResult, len(targets))
	var group sync.WaitGroup
	for i, target := range targets {
		group.Go(func() {
			connection, attempts, err := d.connect(ctx, target)
			results[i] = ConnectResult{Server: target.Server, Connection: connection, Err: err, Attempts: attempts}
		})
	}
	group.Wait()
	return results
}

// Connect opens the shared connection to one server. It waits for a free
// place among the connections that are being established, and it tries
// again after a failure that is transient: at most three times, after a
// wait that doubles with every retry. Every other failure ends the call
// at once.
//
// Before the first attempt it makes the checks of CheckIdentity. A server
// that fails them is not contacted.
//
// The context limits the establishment only. The connection lives until
// Close. When the invocation is killed, the connection ends by itself
// within 60 seconds of the end of its last session.
//
// An error is a structured error with the diagnostic of the last attempt,
// or an error that wraps the error of ctx when the caller ended the call.
// When ctx ends at the limit of the option --timeout, the error has the
// code timeout.invocation. When a signal ends ctx, the error wraps the
// reason of ctx, a *stop.EndError.
func (d *Dialer) Connect(ctx context.Context, target Target) (*Connection, error) {
	connection, _, err := d.connect(ctx, target)
	return connection, err
}

func (d *Dialer) connect(ctx context.Context, target Target) (*Connection, int, error) {
	server, known := d.configuration.servers[target.Server]
	if !known {
		return nil, 0, errors.New("transport: the server has no section in the generated configuration")
	}
	if err := d.reserve(ctx, server.Name); err != nil {
		return nil, 0, err
	}
	defer d.connecting.Done()
	ctx, release := d.whileOpen(ctx)
	defer release()

	var connection *Connection
	var global []string
	attempts, err := 0, d.checkIdentity(ctx, server, server.hops())
	if err == nil {
		global, err = d.prepare(ctx, server)
	}
	if err == nil {
		attempts, err = d.retry(ctx, server, func(ctx context.Context) *failure {
			var failed *failure
			connection, failed = d.establish(ctx, target, server, global)
			return failed
		})
	}
	if !d.settle(server.Name, connection) && connection != nil {
		// The dialer was closed at the moment the connection was opened.
		return nil, attempts, errors.Join(ErrDialerClosed, connection.Close(ctx))
	}
	return connection, attempts, err
}

// prepare makes what a connection to the server needs beside its identity
// and returns the global known hosts files of the operator for the server,
// which the command line of the client states after those of starshift.
//
// With the operator profile, the client prints its effective configuration
// for every hop, once in an invocation, and opens no connection. A hop
// whose effective account is root without the configuration naming it is
// refused (HST-005). The configuration of the operator also names the
// global known hosts files of each hop, which are the system-wide files
// where it names none. A list that cannot be told, such as one with a path
// that holds a space, gives no file: a hop whose key only such a file holds
// is then refused as unknown, and server trust states the reason
// (trust.source_unreadable). With the isolated profile there is no such
// file, and no process is started.
//
// For a server behind jump servers, the generated file then receives the
// trust sources of every hop: the client passes no option of its command
// line to the process of a jump server (F-716).
func (d *Dialer) prepare(ctx context.Context, server Server) ([]string, error) {
	hops := server.hops()
	global, err := d.operatorFiles(ctx, hops)
	if err != nil {
		return nil, err
	}
	if len(server.Jump) > 0 {
		if err := d.trustHops(server, global); err != nil {
			return nil, err
		}
	}
	return global[len(hops)-1], nil
}

// operatorFiles returns the global known hosts files of the operator for
// each of the hops, after the check of the account of each, as prepare
// states it. With the isolated profile there is none.
func (d *Dialer) operatorFiles(ctx context.Context, hops []hop) ([][]string, error) {
	global := make([][]string, len(hops))
	if d.configuration.settings.Profile != ProfileOperator {
		return global, nil
	}
	for i, h := range hops {
		effective, err := d.resolved(ctx, h)
		if err != nil {
			return nil, err
		}
		if err := checkAccount(h, effective); err != nil {
			return nil, err
		}
		global[i], _ = d.trust.operatorGlobal(effective)
	}
	return global, nil
}

// trustHops writes the trust sources of every hop into the generated file
// of a server behind jump servers, once in an invocation. global holds the
// global known hosts files of the operator for each hop.
func (d *Dialer) trustHops(server Server, global [][]string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.prepared[server.Name] {
		return nil
	}
	settings := d.configuration.settings
	trust := make([][]option, len(global))
	for i, files := range global {
		trust[i] = d.trust.options(settings.Profile, files)
	}
	if err := d.runtime.replaceFile(configurationName+"."+server.Name, render(settings, server, trust)); err != nil {
		return err
	}
	d.prepared[server.Name] = true
	return nil
}

// whileOpen returns a context that ends when ctx ends and when the dialer
// is closed. The caller calls the function that it returns when its work
// has ended.
func (d *Dialer) whileOpen(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	var watcher sync.WaitGroup
	watcher.Go(func() {
		select {
		case <-d.closing:
			cancel(ErrDialerClosed)
		case <-ctx.Done():
		}
	})
	return ctx, func() {
		cancel(nil)
		watcher.Wait()
	}
}

// enter notes work that contacts a server without a shared connection of
// its own. After a call without an error, the caller reports the end of
// the work to d.connecting.
func (d *Dialer) enter() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrDialerClosed
	}
	d.connecting.Add(1)
	return nil
}

// retry makes the attempts of one piece of work that contacts a server:
// the first and the retries after a transient failure. Each attempt takes
// a place among the connections that are being established. It returns
// the number of attempts that were started. A failure of the host key
// check is never tried again.
func (d *Dialer) retry(ctx context.Context, server Server, work func(ctx context.Context) *failure) (int, error) {
	for attempt := 1; ; attempt++ {
		leave, entered := d.enterEstablishment(ctx, server)
		if !entered {
			return attempt - 1, d.ended(ctx, server.Name)
		}
		failed := work(ctx)
		leave()
		if failed == nil {
			return attempt, nil
		}
		if ctx.Err() != nil {
			return attempt, d.ended(ctx, server.Name)
		}
		if !failed.transient || failed.hostKey() || attempt > maxRetries {
			return attempt, failed.err(server.Name, attempt)
		}
		wait := retryWait(attempt, d.factor())
		if d.onRetry != nil {
			d.onRetry(Retry{Server: server.Name, Hop: failed.hopOf(server).label(), Attempt: attempt, Code: failed.code, Reason: failed.reason, Wait: wait})
		}
		if err := d.sleep(ctx, wait); err != nil {
			return attempt, d.ended(ctx, server.Name)
		}
	}
}

// reserve notes that a connection to the server is being established. A
// server has one shared connection; a connection that was lost is closed
// first, so that it can be restored. After a call without an error, the
// caller reports the end of the establishment to d.connecting.
func (d *Dialer) reserve(ctx context.Context, server string) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrDialerClosed
	}
	existing, present := d.servers[server]
	if !present {
		d.servers[server] = nil
		d.connecting.Add(1)
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	if existing == nil || !existing.isLost() {
		return fmt.Errorf("transport: the server %s already has its shared connection", server)
	}
	if err := existing.Close(ctx); err != nil {
		return err
	}
	return d.reserve(ctx, server)
}

// settle records the outcome of the establishment for a server. It
// reports false when the dialer was closed meanwhile, so that it keeps no
// connection.
func (d *Dialer) settle(server string, connection *Connection) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if connection == nil || d.closed {
		delete(d.servers, server)
		return !d.closed
	}
	d.servers[server] = connection
	return true
}

// forget removes a closed connection from the servers of the dialer.
func (d *Dialer) forget(connection *Connection) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.servers[connection.server] == connection {
		delete(d.servers, connection.server)
	}
}

// next returns a name for the files of one client process in the runtime
// directory. The name is a number of the invocation and is not derived
// from a server.
func (d *Dialer) next() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sequence++
	return "c" + strconv.Itoa(d.sequence)
}

// ended returns the error for work that the context of the caller or the
// closing of the dialer ended. The reason of the context tells a signal
// and the limit of the option --timeout apart: after a signal the error
// wraps the reason, a *stop.EndError, and at the limit of --timeout it is
// the error timeout.invocation. Otherwise it wraps ErrDialerClosed or the
// error of the context.
func (d *Dialer) ended(ctx context.Context, server string) error {
	if errors.Is(context.Cause(ctx), ErrDialerClosed) {
		return fmt.Errorf("connecting to the server %s: %w", server, ErrDialerClosed)
	}
	reason, stopped := stop.Reason(ctx)
	if stopped && reason.Signal != 0 {
		return fmt.Errorf("connecting to the server %s: %w", server, reason)
	}
	limit := d.configuration.settings.Timeout
	if stopped {
		limit = reason.Limit
	}
	if limit > 0 && (stopped || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.TimeoutInvocation,
			Message:  fmt.Sprintf("the time limit of the invocation was reached: --timeout %s", spell(limit)),
			Scope:    exit.Scope{Server: server},
			Cause:    fmt.Sprintf("the limit of %s that --timeout sets for the work of the invocation ended it while the connection to the server %s was being established", spell(limit), server),
			Observed: notStarted,
			Next:     []exit.Action{{Action: "run the command again with a longer --timeout, or without the option"}},
		}
	}
	return fmt.Errorf("connecting to the server %s: %w", server, ctx.Err())
}

// Close ends every connection of the dialer in an orderly way and removes
// the runtime directory. A connection that is being established is given
// up first, and its call returns ErrDialerClosed. Close does this also
// when ctx has ended, so that a signal leaves no process and no file
// behind; the values of ctx are kept. A second call waits for the first
// and returns its result.
func (d *Dialer) Close(ctx context.Context) error {
	d.closeOnce.Do(func() { d.closeErr = d.close(ctx) })
	return d.closeErr
}

func (d *Dialer) close(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	close(d.closing)
	d.mu.Unlock()
	d.connecting.Wait()

	d.mu.Lock()
	connections := make([]*Connection, 0, len(d.servers))
	for _, connection := range d.servers {
		if connection != nil {
			connections = append(connections, connection)
		}
	}
	d.mu.Unlock()

	problems := make([]error, len(connections))
	var group sync.WaitGroup
	for i, connection := range connections {
		group.Go(func() {
			problems[i] = connection.Close(ctx)
		})
	}
	group.Wait()
	return errors.Join(append(problems, d.runtime.Remove())...)
}

// retryWait returns the wait before the retry with the given number: two
// seconds, doubled for every earlier retry, multiplied by the factor.
func retryWait(retry int, factor float64) time.Duration {
	base := retryBase << (retry - 1)
	return time.Duration(float64(base) * factor)
}

// randomFactor returns a factor between 0.5 and 1.5 from the random
// source of the system.
func randomFactor() float64 {
	const steps = 1000
	n, err := rand.Int(rand.Reader, big.NewInt(steps+1))
	if err != nil {
		// Without a random number the wait has its base length.
		return 1
	}
	return 0.5 + float64(n.Int64())/steps
}

// sleep waits for the duration, or until ctx ends, which is an error.
func sleep(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
