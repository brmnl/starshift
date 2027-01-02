package transport

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/stop"
)

const (
	// maxThroughFirstJump is the number of connections that are being
	// established through one first jump server at the same time.
	maxThroughFirstJump = 4
	// MaxSessions is the number of sessions that can be open at the same
	// time on the shared connection of one server.
	MaxSessions = 8

	// controlPersist is the time in seconds that the master of a shared
	// connection stays without a client. While the invocation lives, it
	// checks the master more often than that. After the invocation was
	// killed, the master ends by itself when this time has passed since
	// its last client left. The time lies below 60 seconds, so that the
	// master has ended when 60 seconds have passed.
	controlPersist = 55

	// The log levels of the client processes. The master writes debug
	// lines, from which the transport reads how far an attempt came. A
	// session writes its messages only.
	masterLogLevel  = "DEBUG1"
	sessionLogLevel = "INFO"

	// sessionConnectTimeout is the time limit in seconds that a session
	// process has for a connection of its own, which it never completes.
	sessionConnectTimeout = 1

	// maxSocketName limits the name of a control socket. The client is
	// started in the runtime directory and reaches the socket by its name
	// alone, so the path that it uses is this short on every system.
	maxSocketName = 16

	logSuffix = ".log"

	// masterRunning begins the answer of a master to a check.
	masterRunning = "Master running (pid="
)

// The control commands that the transport sends to a master.
const (
	controlCheck   = "check"
	controlExit    = "exit"
	controlForward = "forward"
	controlCancel  = "cancel"
)

// ErrConnectionClosed reports the use of a connection after Close.
var ErrConnectionClosed = errors.New("transport: the connection is closed")

// The reasons for which the transport ends a client that is establishing
// a connection.
var (
	errAuthenticationDeadline = errors.New("the authentication did not complete within its time limit")
	errEstablishmentDeadline  = errors.New("the connection was not established within its time limit")
	errNoMultiplexing         = errors.New("the client continued without a control socket")
)

// ConnectionLostError reports that the shared connection to a server
// ended while it was in use, or that it had ended before. A request that
// was in progress has an unknown outcome and may still take effect.
type ConnectionLostError struct {
	// Server is the name of the server.
	Server string
}

// Error names the server.
func (e *ConnectionLostError) Error() string {
	return fmt.Sprintf("the connection to the server %s ended", e.Server)
}

// Structured returns the error in the form that a user sees, with the
// code ssh.connection_lost. The caller states whether it had changed
// something on the server in this invocation, and names the last change
// that it attempted, or gives the empty string for none. While nothing
// was changed the exit class is 4; afterwards the outcome of the server
// is unknown and the class is 5.
func (e *ConnectionLostError) Structured(changed bool, lastChange string) *exit.StructuredError {
	result := &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHConnectionLost,
		Message:  fmt.Sprintf("the connection to the server %s ended", e.Server),
		Scope:    exit.Scope{Server: e.Server},
		Cause:    "the connection ended, or the server left keep-alives unanswered for 45s",
		Observed: "nothing was changed on the server by this invocation",
		Next:     []exit.Action{{Action: "run the command again"}},
	}
	if !changed {
		return result
	}
	result.Class = exit.Partial
	result.Observed = "the outcome on the server is not known; the request in progress was not sent again, and no further change was made on the server"
	if lastChange != "" {
		result.Observed = fmt.Sprintf("the last change attempted was: %s; its outcome is not known, it was not sent again, and no further change was made on the server", lastChange)
	}
	result.Next = []exit.Action{
		{Action: "see what the server holds", Command: commandStatus},
		{Action: "complete or undo an interrupted operation", Command: commandRecover},
	}
	return result
}

// Connection is the shared connection to one server: one process of the
// OpenSSH client that is authenticated once and carries every session of
// the invocation to that server.
type Connection struct {
	dialer      *Dialer
	server      string
	destination string
	// name is the name of the control socket in the runtime directory.
	name string
	// master is the process of the client that holds the connection.
	master *os.Process
	// forget ends the note of the master as a process of the invocation.
	forget  func()
	pid     int
	address netip.Addr
	hostKey VerifiedKey
	// jumps holds what the client reported about each jump server.
	jumps []PassedHop

	// places holds one entry for each open session.
	places chan struct{}
	// lost is closed when the connection has ended by itself.
	lost     chan struct{}
	lostOnce sync.Once
	// done is closed when Close has been called.
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error

	mu       sync.Mutex
	closed   bool
	sequence int
	sessions map[*Session]struct{}
	// work counts the goroutines of the connection: the one that checks
	// the master and one for each session.
	work sync.WaitGroup
	stop context.CancelFunc
}

// Server returns the name of the server.
func (c *Connection) Server() string {
	return c.server
}

// Address returns the address to which the client connected, and false
// when the client did not report one, as with a proxy command of the SSH
// configuration of the operator.
func (c *Connection) Address() (netip.Addr, bool) {
	return c.address, c.address.IsValid()
}

// HostKey returns the host key that the client accepted for the
// connection, with the trust source that holds it, and false when the
// client did not report the key.
func (c *Connection) HostKey() (VerifiedKey, bool) {
	return c.hostKey, c.hostKey.Fingerprint != ""
}

// PassedHop is a jump server through which a connection was established.
type PassedHop struct {
	// Host is the address of the jump server as the configuration names it.
	Host string
	// Port and Account are those that the client used. The port is zero and
	// the account empty when the client did not report them.
	Port    int
	Account string
	// Key is the host key that the client accepted, with the trust source
	// that holds it. It is empty when the client did not report the key.
	Key VerifiedKey
}

// Jumps returns the jump servers of the connection in the order in which
// they are traversed. It is empty for a server that is reached directly.
func (c *Connection) Jumps() []PassedHop {
	return slices.Clone(c.jumps)
}

// Lost returns a channel that is closed when the connection has ended by
// itself: the server or the network ended it, or keep-alives stayed
// unanswered for 45s. No session can be started afterwards.
func (c *Connection) Lost() <-chan struct{} {
	return c.lost
}

func (c *Connection) isLost() bool {
	select {
	case <-c.lost:
		return true
	default:
		return false
	}
}

func (c *Connection) markLost() {
	c.lostOnce.Do(func() { close(c.lost) })
}

// masterArguments returns the argument list of the client process that
// opens the shared connection to a server and stays as its master.
//
// global holds the global known hosts files of the operator for the
// server, which follow the files of starshift with the operator profile.
func (d *Dialer) masterArguments(server Server, name string, global []string) []string {
	arguments := d.configuration.enforced(d.file, server.Name)
	arguments = append(arguments,
		"-o", "LogLevel="+masterLogLevel,
		"-E", name+logSuffix,
		"-S", name,
		"-o", "ControlMaster=yes",
		"-o", "ControlPersist="+strconv.Itoa(controlPersist),
	)
	arguments = append(arguments, commandLine(d.trust.options(d.configuration.settings.Profile, global))...)
	return append(arguments, "-N", "--", server.destination())
}

// sessionArguments returns the argument list of a client process that
// runs one remote command as a session of a shared connection.
//
// A client that cannot open its session through the master would open a
// connection of its own. The list leaves it no trusted host key and one
// second, so such a connection ends before authentication, and the remote
// command runs through the master or not at all. For a server behind jump
// servers it takes the jump servers away as well: the generated file holds
// their trust sources, so such a client would authenticate to them.
func (c *Connection) sessionArguments(log string, command Command) []string {
	arguments := c.dialer.configuration.enforced(c.dialer.file, c.server)
	if len(c.dialer.configuration.servers[c.server].Jump) > 0 {
		arguments = append(arguments, "-o", "ProxyJump=none")
	}
	return append(arguments,
		"-o", "LogLevel="+sessionLogLevel,
		"-E", log,
		"-S", c.name,
		"-o", "UserKnownHostsFile=none",
		"-o", "GlobalKnownHostsFile=none",
		"-o", "KnownHostsCommand=none",
		"-o", "ConnectTimeout="+strconv.Itoa(sessionConnectTimeout),
		"--", c.destination, command.text,
	)
}

// controlArguments returns the argument list of a control command to the
// master of a shared connection. A control command reads no configuration
// file and opens no connection.
func controlArguments(operation, socket, destination string, more ...string) []string {
	arguments := []string{"-F", "none", "-S", socket, "-O", operation}
	arguments = append(arguments, more...)
	return append(arguments, "--", destination)
}

// forwardingArguments returns the argument list of the control command
// that adds, or with cancel set removes, the one forwarding that
// starshift uses: from the port on the loopback address of the server to
// the same port on the loopback address of the operator machine.
func (c *Connection) forwardingArguments(port int, cancel bool) ([]string, error) {
	if port < 1 || port > maxPort {
		return nil, errors.New("transport: the port of the forwarding is not a whole number from 1 to 65535")
	}
	operation := controlForward
	if cancel {
		operation = controlCancel
	}
	const loopback = "127.0.0.1"
	text := strconv.Itoa(port)
	return controlArguments(operation, c.name, c.destination, "-R", loopback+":"+text+":"+loopback+":"+text), nil
}

// ForwardError reports a control command for the forwarding that the
// client refused or that did not complete. Text is what the client
// printed, in a form that is safe to show.
type ForwardError struct {
	Server string
	Cancel bool
	Text   string
	Err    error
}

// Error states the server, the command and the cause.
func (e *ForwardError) Error() string {
	what := "add the forwarding"
	if e.Cancel {
		what = "cancel the forwarding"
	}
	message := "the server " + e.Server + ": " + what + ": " + e.Err.Error()
	if e.Text != "" {
		message += ": " + e.Text
	}
	return message
}

// Unwrap returns the cause.
func (e *ForwardError) Unwrap() error {
	return e.Err
}

// Forward adds the one forwarding that starshift creates to the shared
// connection: from 127.0.0.1:<port> of the server to 127.0.0.1:<port> of
// the operator machine (docs/spec/02-servers-and-ssh.md, HST-016). The
// control command reads no configuration file. Its success does not
// prove where the server binds the listener (F-503): the caller verifies
// that on the server before the forwarding carries anything. The error is
// a *ForwardError, or ErrConnectionClosed.
func (c *Connection) Forward(ctx context.Context, port int) error {
	return c.forwarding(ctx, port, false)
}

// CancelForward removes the forwarding of Forward. Its success is no
// proof that a forwarding existed (HST-016). The error is a
// *ForwardError, or ErrConnectionClosed.
func (c *Connection) CancelForward(ctx context.Context, port int) error {
	return c.forwarding(ctx, port, true)
}

func (c *Connection) forwarding(ctx context.Context, port int, cancel bool) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrConnectionClosed
	}
	arguments, err := c.forwardingArguments(port, cancel)
	if err != nil {
		return &ForwardError{Server: c.server, Cancel: cancel, Err: err}
	}
	text, err := c.dialer.control(ctx, arguments)
	if err != nil {
		return &ForwardError{Server: c.server, Cancel: cancel, Text: strconv.Quote(strings.TrimSpace(text)), Err: err}
	}
	return nil
}

// control runs one control command and returns what the client printed.
func (d *Dialer) control(ctx context.Context, arguments []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, d.controlLimit)
	defer cancel()
	output := &limitedBuffer{limit: versionOutputLimit}
	cmd := command(ctx, d.client.Path, arguments, d.environment.Client(false, false))
	cmd.Dir = d.runtime.Path()
	cmd.Stdout = output
	cmd.Stderr = output
	err := run(ctx, cmd)
	return output.String(), err
}

// checkMaster asks the master whether it runs and returns its process
// identifier.
func (d *Dialer) checkMaster(ctx context.Context, name, destination string) (int, error) {
	output, err := d.control(ctx, controlArguments(controlCheck, name, destination))
	if err != nil {
		return 0, err
	}
	pid, ok := parseMasterPID(output)
	if !ok {
		return 0, errors.New("the master did not name its process")
	}
	return pid, nil
}

// parseMasterPID reads the process identifier from the answer of a master
// to a check, "Master running (pid=<number>)".
func parseMasterPID(output string) (int, bool) {
	_, rest, found := strings.Cut(output, masterRunning)
	if !found {
		return 0, false
	}
	digits, _, found := strings.Cut(rest, ")")
	if !found || digits == "" || len(digits) > 9 {
		return 0, false
	}
	for i := range len(digits) {
		if !isDigit(digits[i]) {
			return 0, false
		}
	}
	pid, err := strconv.Atoi(digits)
	if err != nil || pid < 2 {
		return 0, false
	}
	return pid, true
}

// establish makes one attempt to open the shared connection to a server.
// It returns the connection, or the failure of the attempt.
func (d *Dialer) establish(ctx context.Context, target Target, server Server, global []string) (*Connection, *failure) {
	name := d.next()
	if len(name) > maxSocketName {
		return nil, d.socketFailure(name, "its name is too long")
	}
	// The connection outlives the context of the call that opens it.
	background := context.WithoutCancel(ctx)
	if len(server.Jump) > 0 {
		return d.establishChain(ctx, target, server, name, global)
	}
	text, err := d.runMaster(ctx, target, server, name, global)
	if err == nil {
		connection, err := d.adopt(background, server, name, text, hopTexts{})
		if err == nil {
			return connection, nil
		}
		d.discard(background, name, server.destination())
		lost := failure{code: exit.SSHConnectionLost, reason: "connection ended", cause: "the connection ended at once after it was established: " + visible(err.Error())}
		return nil, &lost
	}
	d.discard(background, name, server.destination())

	var failed failure
	switch {
	case errors.Is(err, errNoMultiplexing):
		failed = *d.socketFailure(name, text.shown())
	case errors.Is(err, errAuthenticationDeadline):
		failed = d.deadlineFailure(&hopLimitError{authentication: true}, server)
	case errors.Is(err, errEstablishmentDeadline):
		failed = failure{
			code:   exit.SSHTimeout,
			reason: "establishment timed out",
			cause:  fmt.Sprintf("the connection was not established and authenticated within %s, the time limit of --connect-timeout and the time limit of the authentication together", spell(d.establishment())),
		}
	case errors.As(err, new(*exec.ExitError)):
		failed = d.explain(diagnose(text, d.configuration.settings, server.own()), text, target, name)
	default:
		failed = failure{code: exit.SSHUnclassified, reason: "client not run", cause: "the OpenSSH client could not be run: " + visible(err.Error())}
	}
	return nil, &failed
}

// explain completes a failure that the text of a client showed: with the
// path of a control socket that could not be created, with the keys of a
// host key that was not accepted, and with what the client stated about an
// identity file that it could not use.
func (d *Dialer) explain(failed failure, text clientText, target Target, name string) failure {
	at := failed.at
	switch {
	case failed.code == exit.SSHControlSocket:
		return *d.socketFailure(name, text.shown())
	case failed.hostKey():
		failed.report = d.reportHostKey(text, failed.code)
	case failed.code == exit.SSHAuthentication && at.server.IdentityFile != "":
		if unusable, found := unusableIdentity(text, at.server, d.configuration.settings, target.Agent); found {
			unusable.at = at
			return unusable
		}
	}
	return failed
}

// establishChain makes one attempt to open the shared connection to a
// server behind jump servers, as establish does.
func (d *Dialer) establishChain(ctx context.Context, target Target, server Server, name string, global []string) (*Connection, *failure) {
	background := context.WithoutCancel(ctx)
	limited, cancel := context.WithTimeoutCause(ctx, d.establishmentOf(server.own()), errEstablishmentDeadline)
	defer cancel()
	text, err := d.runChain(limited, len(server.Jump), name, append([]string{optionVerbose}, d.masterArguments(server, name, global)...), d.environment.Client(target.Agent, false), true)
	if err == nil {
		connection, err := d.adopt(background, server, name, text.own, text.hops)
		if err == nil {
			return connection, nil
		}
		d.discard(background, name, server.destination())
		return nil, &failure{at: server.own(), code: exit.SSHConnectionLost, reason: "connection ended", cause: "the connection ended at once after it was established: " + visible(err.Error())}
	}
	d.discard(background, name, server.destination())

	var reached *hopLimitError
	var failed failure
	switch {
	case errors.Is(err, errNoMultiplexing):
		failed = *d.socketFailure(name, text.own.shown())
	case errors.As(err, &reached):
		failed = d.deadlineFailure(reached, server)
	case errors.Is(err, errEstablishmentDeadline):
		failed = failure{
			at:     hop{server: server, index: text.hops.passed},
			code:   exit.SSHTimeout,
			reason: "establishment timed out",
			cause:  fmt.Sprintf("the connection was not established and authenticated within %s, the time limits of every hop together", spell(d.establishmentOf(server.own()))),
		}
	case errors.As(err, new(*exec.ExitError)):
		told, of := diagnoseChain(text, d.configuration.settings, server)
		failed = d.explain(told, of, target, name)
	default:
		failed = failure{at: server.own(), code: exit.SSHUnclassified, reason: "client not run", cause: "the OpenSSH client could not be run: " + visible(err.Error())}
	}
	return nil, &failed
}

// establishmentOf returns the time limit of one attempt as a whole to
// reach a hop: its limits and those of every hop before it.
func (d *Dialer) establishmentOf(h hop) time.Duration {
	return time.Duration(h.index+1) * d.establishment()
}

// socketFailure is the failure of a control socket that could not be
// created. It states the path of the socket and the reason.
func (d *Dialer) socketFailure(name, reason string) *failure {
	return &failure{
		code:   exit.SSHControlSocket,
		reason: "control socket not created",
		cause:  fmt.Sprintf("the control socket %s could not be created: %s", strconv.Quote(filepath.Join(d.runtime.Path(), name)), reason),
	}
}

// establishment returns the time limit of one attempt as a whole: the
// time for the connection and the time for the authentication.
func (d *Dialer) establishment() time.Duration {
	return time.Duration(d.configuration.settings.connectTimeoutSeconds())*time.Second + d.authentication
}

// runMaster starts the client that opens the connection and waits until
// it has moved to the background as the master, which it does when the
// connection is authenticated. It returns what the client wrote. An error
// means that no master runs.
func (d *Dialer) runMaster(ctx context.Context, target Target, server Server, name string, global []string) (clientText, error) {
	log, err := d.runtime.createFile(name + logSuffix)
	if err != nil {
		return clientText{}, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ctx, cancelDeadline := context.WithTimeoutCause(ctx, d.establishment(), errEstablishmentDeadline)
	defer cancelDeadline()

	cmd := command(ctx, d.client.Path, d.masterArguments(server, name, global), d.environment.Client(target.Agent, false))
	cmd.Dir = d.runtime.Path()
	// Whatever the client and the programs it starts write to standard
	// error joins the log. The master gives the file up when it moves to
	// the background.
	cmd.Stderr = log
	forget, err := start(ctx, cmd)
	if err != nil {
		return clientText{}, errors.Join(err, log.Close())
	}
	exited := make(chan struct{})
	var watcher sync.WaitGroup
	watcher.Go(func() { d.watchMaster(ctx, cancel, name, exited) })
	err = cmd.Wait()
	forget()
	close(exited)
	watcher.Wait()
	closeErr := log.Close()

	content, readErr := d.runtime.readFile(name+logSuffix, clientTextLimit)
	text := parseClientText(content)
	if err == nil {
		return text, errors.Join(readErr, closeErr)
	}
	if cause := context.Cause(ctx); cause != nil {
		return text, cause
	}
	return text, err
}

// watchMaster reads the log of a client that is establishing a connection
// until the client has exited. It starts the time limit of the
// authentication when the client reports the connection as established,
// and it ends a client that continues without a control socket, which
// would never move to the background.
func (d *Dialer) watchMaster(ctx context.Context, cancel context.CancelCauseFunc, name string, exited <-chan struct{}) {
	ticker := time.NewTicker(d.watch)
	defer ticker.Stop()
	var authentication <-chan time.Time
	for {
		select {
		case <-exited:
			return
		case <-ctx.Done():
			return
		case <-authentication:
			cancel(errAuthenticationDeadline)
			return
		case <-ticker.C:
		}
		content, err := d.runtime.readFile(name+logSuffix, clientTextLimit)
		if err != nil {
			continue
		}
		text := parseClientText(content)
		if text.says(textNoMultiplex) {
			cancel(errNoMultiplexing)
			return
		}
		if authentication == nil && text.reached(debugEstablished) {
			timer := time.NewTimer(d.authentication)
			defer timer.Stop()
			authentication = timer.C
		}
	}
}

// adopt takes the master that a client left in the background: it reads
// the process of the master, and starts the goroutine that checks it.
func (d *Dialer) adopt(ctx context.Context, server Server, name string, text clientText, before hopTexts) (*Connection, error) {
	pid, err := d.checkMaster(ctx, name, server.destination())
	if err != nil {
		return nil, err
	}
	// The master is noted as a process of the invocation: it is ended when
	// the invocation ends at once, which closes no connection in an
	// orderly way.
	var master *os.Process
	forget, err := stop.Start(ctx, func() (*os.Process, error) {
		var err error
		master, err = os.FindProcess(pid)
		return master, err
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	connection := &Connection{
		dialer:      d,
		server:      server.Name,
		destination: server.destination(),
		name:        name,
		master:      master,
		forget:      forget,
		pid:         pid,
		places:      make(chan struct{}, d.sessions),
		lost:        make(chan struct{}),
		done:        make(chan struct{}),
		sessions:    map[*Session]struct{}{},
		stop:        cancel,
	}
	if address, ok := text.address(); ok && text.reached(debugEstablished) {
		connection.address = address
	}
	connection.hostKey = d.acceptedKey(text)
	for i, jump := range server.Jump {
		passed := before.of[i].lastClient()
		_, port := passed.endpoint()
		hop := PassedHop{Host: jump.Host, Account: passed.account(), Key: d.acceptedKey(passed)}
		if number, err := strconv.Atoi(port); err == nil {
			hop.Port = number
		}
		connection.jumps = append(connection.jumps, hop)
	}
	connection.work.Go(func() { connection.keepAlive(ctx) })
	return connection, nil
}

// acceptedKey returns the host key that a client states to have accepted,
// with the trust source that holds it.
func (d *Dialer) acceptedKey(text clientText) VerifiedKey {
	presented, found, ok := text.verifiedKey()
	if !ok {
		return VerifiedKey{}
	}
	key := VerifiedKey{PresentedKey: presented}
	if found.file != "" {
		key.Source, key.Line = d.trust.source(found.file), found.line
	}
	return key
}

// discard removes what a failed attempt left: a master, when one runs
// after all, and the files of the attempt.
func (d *Dialer) discard(ctx context.Context, name, destination string) {
	if d.runtime.has(name) {
		// The answer does not matter: without a master the command fails.
		_, _ = d.control(ctx, controlArguments(controlExit, name, destination))
	}
	// A file that cannot be removed goes with the runtime directory.
	_ = d.runtime.removeFile(name)
	_ = d.runtime.removeFile(name + logSuffix)
	_ = d.runtime.removeFile(name + jumpLogSuffix)
}

// keepAlive checks the master at intervals until the connection is closed
// or lost. Each check is a client of the master, so the master does not
// end for want of clients while the invocation lives. A check that fails
// means that the connection has ended.
func (c *Connection) keepAlive(ctx context.Context) {
	ticker := time.NewTicker(c.dialer.check)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.lost:
			return
		case <-ticker.C:
		}
		if !c.alive(ctx) {
			return
		}
		// The log is read only while a connection is established; a log
		// that cannot be emptied goes with the runtime directory.
		_ = c.dialer.runtime.trimFile(c.name+logSuffix, masterLogLimit)
		_ = c.dialer.runtime.trimFile(c.name+jumpLogSuffix, masterLogLimit)
	}
}

// alive asks the master whether it runs. When it does not, the connection
// is marked as lost, unless ctx ended the question.
func (c *Connection) alive(ctx context.Context) bool {
	_, err := c.dialer.checkMaster(ctx, c.name, c.destination)
	if err == nil {
		return true
	}
	if ctx.Err() == nil {
		c.markLost()
	}
	return false
}

// Close ends the connection in an orderly way: it ends the sessions that
// are still open, asks the master to exit and waits until its process has
// ended. A master that does not end is terminated. Close does this also
// when ctx has ended; the values of ctx are kept. A second call waits for
// the first and returns its result.
func (c *Connection) Close(ctx context.Context) error {
	c.closeOnce.Do(func() { c.closeErr = c.close(ctx) })
	return c.closeErr
}

func (c *Connection) close(ctx context.Context) error {
	c.mu.Lock()
	c.closed = true
	close(c.done)
	sessions := make([]*Session, 0, len(c.sessions))
	for session := range c.sessions {
		sessions = append(sessions, session)
	}
	c.mu.Unlock()

	c.stop()
	var problems []error
	for _, session := range sessions {
		problems = append(problems, session.Close())
	}
	c.work.Wait()

	ctx = context.WithoutCancel(ctx)
	// A master that has ended does not answer; its process is looked at
	// next in every case.
	_, _ = c.dialer.control(ctx, controlArguments(controlExit, c.name, c.destination))
	problems = append(problems, c.endMaster(ctx))
	c.forget()
	problems = append(problems,
		c.dialer.runtime.removeFile(c.name),
		c.dialer.runtime.removeFile(c.name+logSuffix),
		c.dialer.runtime.removeFile(c.name+jumpLogSuffix),
		c.master.Release(),
	)
	c.dialer.forget(c)
	return errors.Join(problems...)
}

// endMaster waits until the process of the master has ended, and
// terminates it when it does not end by itself.
func (c *Connection) endMaster(ctx context.Context) error {
	if c.masterEnded() {
		return nil
	}
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := c.master.Signal(signal); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("ending the master of the connection to the server %s: %w", c.server, err)
		}
		if c.masterEnded() {
			return nil
		}
	}
	// A process that has ended and that no process has collected still
	// accepts signals. It holds no connection when it answers no check.
	if _, gone := c.dialer.checkMaster(ctx, c.name, c.destination); gone == nil {
		return fmt.Errorf("the master of the connection to the server %s, the process %d, did not end", c.server, c.pid)
	}
	return nil
}

// masterEnded waits until the process of the master has ended, at most
// for the grace period, and reports whether it has.
func (c *Connection) masterEnded() bool {
	const step = 10 * time.Millisecond
	deadline := time.Now().Add(c.dialer.grace)
	for {
		if err := c.master.Signal(syscall.Signal(0)); err != nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(step)
	}
}
