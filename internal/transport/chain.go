package transport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/stop"
)

// This file holds what a connection through jump servers needs beside a
// direct one. The client reaches a server with the option ProxyJump: it
// starts a process of its own for the last jump server, which starts one
// for the jump server before it, and so on. Each of these processes reads
// the generated file, checks the host key of its jump server,
// authenticates there and then relays the connection to the next hop. They
// write to one log, and because a hop is reached only through the hops
// before it, their lines follow each other in route order. A server can
// write into this log as well, with the text that it shows before the
// authentication. The log therefore decides only how a failure is described
// and which limit applies within the limit of the whole attempt, and never
// whether a hop is trusted: each process checks the host key itself.

const (
	// jumpLogSuffix ends the name of the log of the processes for the jump
	// servers of one client.
	jumpLogSuffix = ".jump" + logSuffix
	// jumpProgram is the name under which the client is started for a
	// server behind jump servers. The client starts the processes for the
	// jump servers by the name under which it was started itself, without
	// quotes and through a shell, and a path of the search path can hold
	// characters with a meaning for a shell. The shell finds the name
	// through the same absolute entries of PATH as starshift.
	jumpProgram = clientProgram

	// optionVerbose is the option of the client for its debug lines.
	// Unlike LogLevel it also reaches the processes of the jump servers.
	// The option LogLevel has no effect beside it.
	optionVerbose = "-v"

	// textAuthenticated begins the message of a client that has
	// authenticated.
	textAuthenticated = "Authenticated to "
	// debugImplicitProxy begins the debug line of a client that starts a
	// further client for a jump server.
	debugImplicitProxy = "Setting implicit ProxyCommand from ProxyJump: "

	// The messages of a client whose jump server did not relay the
	// connection: textOpenFailed stands before the reason.
	textOpenFailed     = ": open failed: "
	textProhibited     = "administratively prohibited"
	textConnectFailed  = "connect failed: "
	textRelayFailed    = "stdio forwarding failed"
	textIdentification = "kex_exchange_identification:"
	// textNoAddress lies in the messages of a client that reached its
	// server through another process and therefore knows no address of it.
	textNoAddress = "UNKNOWN port"
	textKilled    = "Killed by signal"
)

// hopLimitError is the reason for which the transport ends a client behind
// jump servers: a hop did not complete a step within its time limit.
type hopLimitError struct {
	// index is the position of the hop on the route, from 0.
	index int
	// authentication states that the time limit of the authentication was
	// reached, and not that of the connection to the hop.
	authentication bool
}

// Error states which limit was reached.
func (e *hopLimitError) Error() string {
	if e.authentication {
		return fmt.Sprintf("the authentication on hop %d did not complete within its time limit", e.index+1)
	}
	return fmt.Sprintf("hop %d was not reached within its time limit", e.index+1)
}

// hopTexts is the log of the processes for the jump servers of a server,
// divided by hops.
type hopTexts struct {
	// of holds the text of each hop, the server itself last.
	of []clientText
	// passed is the number of jump servers on which the authentication is
	// complete.
	passed int
}

// splitHops divides the log of the processes for the jump servers of a
// server into one text for each hop, the server itself last. The text of a
// hop ends with the message that its authentication is complete. What
// follows the last of these messages concerns the next hop: the jump
// server before it says there why it did not relay the connection.
//
// The SSH configuration of the operator can name further jump servers
// before the first one. Each of them states its authentication as well;
// what concerns them counts as the text of the first hop.
func splitHops(log []byte, jumps int) hopTexts {
	parts := make([]strings.Builder, jumps+1)
	// A client that starts another one says so before any hop is reached:
	// one process more runs than there are such lines.
	further := 1 - jumps
	current := 0
	for line := range strings.Lines(string(log)) {
		if rest, ok := debugLine(line); ok && current == 0 && strings.HasPrefix(rest, debugImplicitProxy) {
			further++
		}
		_, _ = parts[current].WriteString(line)
		switch {
		case !strings.HasPrefix(line, textAuthenticated):
		case further > 0:
			further--
		case current < jumps:
			current++
		}
	}
	texts := hopTexts{of: make([]clientText, 0, len(parts)), passed: current}
	for i := range parts {
		texts.of = append(texts.of, parseClientText([]byte(parts[i].String())))
	}
	return texts
}

// withoutEchoes returns the text without the messages that only state the
// end of another process of the chain: a client whose jump server failed
// reports that its connection was closed by a side without an address.
func (t clientText) withoutEchoes() clientText {
	var messages []string
	for _, message := range t.messages {
		switch {
		case strings.Contains(message, textNoAddress),
			strings.HasPrefix(message, textIdentification),
			strings.HasPrefix(message, textKilled),
			strings.HasPrefix(message, textAuthenticated):
		default:
			messages = append(messages, message)
		}
	}
	return clientText{messages: messages, debug: t.debug}
}

// chainText is what the processes of one attempt behind jump servers
// wrote.
type chainText struct {
	// hops holds the text of the processes for the jump servers, divided
	// by splitHops.
	hops hopTexts
	// own is the text of the client of the server itself.
	own clientText
}

// failedHop returns the hop that an attempt did not pass, with what was
// written about it.
func (c chainText) failedHop(server Server) (hop, clientText) {
	h := hop{server: server, index: c.hops.passed}
	if text := c.hops.of[h.index]; h.index < len(c.hops.of)-1 || text.says(textOpenFailed) {
		return h, text
	}
	return h, c.own
}

// diagnoseChain classifies what the processes of an attempt behind jump
// servers wrote when it failed. The failure names the hop that it
// concerns, and the text is the one of that hop.
func diagnoseChain(text chainText, settings Settings, server Server) (failure, clientText) {
	h, of := text.failedHop(server)
	if of.says(textOpenFailed) {
		return relayFailure(of, h), of
	}
	told := of.withoutEchoes()
	if len(told.messages) > 0 || h.index == 0 {
		if h.index == 0 && len(told.messages) == 0 {
			// The first hop is reached without another process, so its
			// messages about a closed connection are its own.
			told = of
		}
		return diagnose(told, settings, h), told
	}
	// Nothing but the end of the connection was stated.
	if of.reached(debugIdentified) {
		return diagnose(of, settings, h), of
	}
	failed := closedBeforeIdentification()
	failed.at = h
	return failed, of
}

// relayFailure classifies the message with which a jump server states why
// it did not relay the connection to the hop behind it. A refusal is a
// failure of the jump server; every other reason is one of the connection
// from the jump server to the hop.
func relayFailure(text clientText, h hop) failure {
	before := hop{server: h.server, index: max(h.index-1, 0)}
	var reason string
	for _, message := range text.messages {
		if _, rest, found := strings.Cut(message, textOpenFailed); found {
			reason = rest
			break
		}
	}
	from := "the " + before.kind() + " " + before.settings().Host
	kind := "the " + h.kind()
	failed := failure{at: h}
	switch rest, connecting := strings.CutPrefix(reason, textConnectFailed); {
	case strings.HasPrefix(reason, textProhibited):
		failed.at = before
		failed.code, failed.reason = exit.SSHForwardingDenied, "relaying refused"
		failed.cause = fmt.Sprintf("the jump server does not permit the account to relay the connection to %s; it answered: %s", h.settings().Host, visible(reason))
	case !connecting:
		failed = unclassified(text)
		failed.at = before
	case strings.Contains(rest, "Connection refused"):
		failed.code, failed.transient, failed.reason = exit.SSHRefused, true, "connection refused"
		failed.cause = kind + " refused the connection that " + from + " relays"
	case strings.Contains(rest, "timed out"):
		failed.code, failed.transient, failed.reason = exit.SSHTimeout, true, "connection timed out"
		failed.cause = "the connection from " + from + " to " + kind + " timed out"
	case strings.Contains(rest, "Network is unreachable"), strings.Contains(rest, "No route to host"), strings.Contains(rest, "Address family not supported"):
		failed.code, failed.reason = exit.SSHUnreachable, "network or address family unreachable"
		failed.cause = "no route leads from " + from + " to " + kind + ", or the address family is not available there: " + visible(rest)
	case strings.Contains(rest, "Temporary failure in name resolution"), strings.Contains(rest, "Try again"):
		failed.code, failed.transient, failed.reason = exit.SSHNameTemporary, true, "temporary failure of name resolution"
		failed.cause = from + " could not resolve the name of " + kind + " for now"
	case strings.Contains(rest, "Name or service not known"), strings.Contains(rest, "not known"), strings.Contains(rest, "No address associated with hostname"), strings.Contains(rest, "Name does not resolve"):
		failed.code, failed.reason = exit.SSHNameUnresolved, "name does not exist"
		failed.cause = "the name of " + kind + " does not exist for " + from
	default:
		failed = unclassified(text)
		failed.at = h
	}
	return failed
}

// deadlineFailure returns the failure of a hop that did not complete a
// step within its time limit.
func (d *Dialer) deadlineFailure(reached *hopLimitError, server Server) failure {
	h := hop{server: server, index: reached.index}
	if !reached.authentication {
		failed := timedOut(d.configuration.settings)
		failed.at = h
		return failed
	}
	return failure{
		at:     h,
		code:   exit.SSHTimeout,
		reason: "authentication timed out",
		cause:  fmt.Sprintf("the authentication did not complete within %s of the moment the connection was established; this time limit cannot be changed", spell(d.authentication)),
	}
}

// chainWatch follows one attempt behind jump servers: it keeps the time
// limits of each hop, and it knows the processes of the jump servers, so
// that none of them outlives an attempt that is given up.
type chainWatch struct {
	dialer *Dialer
	jumps  int
	// log and jumpLog name the log of the client of the server and the
	// log of the processes for the jump servers.
	log     string
	jumpLog string

	// index is the hop that is being reached, since is the moment from
	// which its limit counts, and authenticating states which limit it is.
	index          int
	since          time.Time
	authenticating bool
}

// readJumpLog returns what the processes for the given number of jump
// servers wrote, each with the limit of the text of one client.
func (d *Dialer) readJumpLog(name string, jumps int) ([]byte, error) {
	return d.runtime.readFile(name, int64(jumps)*clientTextLimit)
}

// progress returns the hop that is being reached and what was written
// about it, and false when a log cannot be read.
func (w *chainWatch) progress() (int, clientText, bool) {
	content, err := w.dialer.readJumpLog(w.jumpLog, w.jumps)
	if err != nil {
		return 0, clientText{}, false
	}
	hops := splitHops(content, w.jumps)
	if hops.passed < w.jumps {
		return hops.passed, hops.of[hops.passed], true
	}
	own, err := w.dialer.runtime.readFile(w.log, clientTextLimit)
	return hops.passed, parseClientText(own), err == nil
}

// look reads the logs and returns the limit that a hop has reached, or
// nil. A log that cannot be read at one moment is read again at the next
// one, and the limit of the whole attempt holds in any case.
func (w *chainWatch) look(now time.Time) *hopLimitError {
	index, text, read := w.progress()
	if !read {
		return nil
	}
	if index != w.index || w.since.IsZero() {
		w.index, w.since, w.authenticating = index, now, false
	}
	// A hop behind a jump server states no connection of its own: that it
	// was reached shows in its identification.
	if !w.authenticating && (text.reached(debugEstablished) || text.reached(debugIdentified)) {
		w.since, w.authenticating = now, true
	}
	limit := w.dialer.authentication
	if !w.authenticating {
		if index == 0 {
			// The client of the first hop keeps this limit itself.
			return nil
		}
		limit = w.dialer.connectLimit
	}
	if now.Sub(w.since) < limit {
		return nil
	}
	return &hopLimitError{index: index, authentication: w.authenticating}
}

// jumpProcesses holds the processes that a client started for the jump
// servers of one attempt. The client does not end them when a signal ends
// it, and one of them can wait for a hop that no longer answers, or at the
// terminal for a passphrase.
type jumpProcesses struct {
	mu    sync.Mutex
	noted map[int]jumpProcess
}

// jumpProcess is one noted process with the function that ends its note as
// a process of the invocation, and with its start as processTable states
// it where a process is known by its number alone.
type jumpProcess struct {
	process *os.Process
	forget  func()
	started string
}

// note looks for the processes that the client started, directly or
// through another of them, and notes each of them, so that it is ended
// also when the invocation ends at once. The client must not have been
// waited for.
func (p *jumpProcesses) note(ctx context.Context, client int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.noted == nil {
		p.noted = map[int]jumpProcess{}
	}
	if !processHandles {
		// The number of a process that has ended can belong to another one.
		// The table says so by its start, and the later process counts.
		// The client itself has to be a process of this invocation still.
		table := processTable(ctx)
		if table[client].parent != os.Getpid() {
			return
		}
		for _, pid := range descendantsOf(parentsIn(table), client) {
			p.noted[pid] = jumpProcess{forget: func() {}, started: table[pid].started}
		}
		return
	}
	for _, pid := range descendants(ctx, client) {
		if _, known := p.noted[pid]; known {
			continue
		}
		var process *os.Process
		forget, err := stop.Start(ctx, func() (*os.Process, error) {
			var err error
			process, err = os.FindProcess(pid)
			if err == nil && !slices.Contains(descendants(ctx, client), pid) {
				// The process ended, and its number can belong to another
				// one by now.
				return nil, errors.Join(os.ErrProcessDone, process.Release())
			}
			return process, err
		})
		if errors.Is(err, stop.ErrEnded) {
			// The invocation ends at once and notes nothing any more.
			if late, findErr := os.FindProcess(pid); findErr == nil {
				_ = late.Kill()
				_ = late.Release()
			}
		}
		if err != nil {
			continue
		}
		p.noted[pid] = jumpProcess{process: process, forget: forget}
	}
}

// end ends the noted processes. A process that has ended is left as it is.
func (p *jumpProcesses) end(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !processHandles {
		if len(p.noted) > 0 {
			for _, pid := range certain(p.noted, processTable(ctx)) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		return
	}
	for _, noted := range p.noted {
		_ = noted.process.Kill()
	}
}

// certain returns the processes of the table that the client started
// beyond doubt: a noted one whose number still belongs to a process with
// the same start, and what descends from it. Every other process is left.
func certain(noted map[int]jumpProcess, table map[int]tableProcess) []int {
	parents := parentsIn(table)
	var found []int
	for pid, known := range noted {
		if now, runs := table[pid]; !runs || now.started != known.started {
			continue
		}
		for _, process := range append([]int{pid}, descendantsOf(parents, pid)...) {
			if !slices.Contains(found, process) {
				found = append(found, process)
			}
		}
	}
	return found
}

// writersLimit bounds the time for which endWriters waits for processes that
// do not end, and writersPause is the time between two looks.
const (
	writersLimit = 5 * time.Second
	writersPause = 5 * time.Millisecond
)

// endWriters ends every process whose error output is the given log, on a
// system that tells which files a process has open (writersTo). The log
// belongs to one attempt, and the processes of its jump servers inherit it.
// The client has ended, so only a process that is found here can start
// another one, and a look that finds none has found them all. No process is
// stopped on the way: when starshift itself is killed meanwhile, the
// processes that are left end at their own time limits.
func endWriters(log *os.File) {
	deadline := time.Now().Add(writersLimit)
	for {
		found := writersTo(log)
		for _, process := range found {
			_ = process.Kill()
			_ = process.Release()
		}
		if len(found) == 0 || time.Now().After(deadline) {
			return
		}
		time.Sleep(writersPause)
	}
}

// release gives the notes up: the processes belong to the connection that
// was opened and end with its master, or they have been ended.
func (p *jumpProcesses) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, noted := range p.noted {
		noted.forget()
		if noted.process != nil {
			_ = noted.process.Release()
		}
	}
	p.noted = nil
}

// descendantsOf returns the processes that descend from the given one,
// each before the processes that it started. The map holds the parent of
// each process.
func descendantsOf(parents map[int]int, root int) []int {
	children := map[int][]int{}
	for pid, parent := range parents {
		children[parent] = append(children[parent], pid)
	}
	var found []int
	// The list of a system changes while it is read, so a process is
	// taken once, whatever the list says.
	seen := map[int]bool{root: true}
	for next := []int{root}; len(next) > 0; next = next[1:] {
		for _, child := range children[next[0]] {
			if !seen[child] {
				seen[child] = true
				found = append(found, child)
				next = append(next, child)
			}
		}
	}
	return found
}

// runChain runs a client that reaches a hop through the given number of
// jump servers and waits for it. The arguments begin with optionVerbose,
// once or more: only then does the client pass its error output on to the
// processes of the jump servers, and only then do they write their debug
// lines. The client writes to the log with the given name, and those
// processes to a log beside it. It returns what they wrote. When the
// attempt fails or is given up, no process of a jump server is left.
func (d *Dialer) runChain(ctx context.Context, jumps int, name string, arguments, environment []string, multiplexed bool) (chainText, error) {
	log, err := d.runtime.createFile(name + logSuffix)
	if err != nil {
		return chainText{hops: splitHops(nil, jumps)}, err
	}
	if err := log.Close(); err != nil {
		return chainText{hops: splitHops(nil, jumps)}, err
	}
	jumpLog, err := d.runtime.createFile(name + jumpLogSuffix)
	if err != nil {
		return chainText{hops: splitHops(nil, jumps)}, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	cmd := command(ctx, d.client.Path, arguments, environment)
	cmd.Args[0] = jumpProgram
	cmd.Dir = d.runtime.Path()
	cmd.Stderr = jumpLog
	var processes jumpProcesses
	defer processes.release()
	// A process of a jump server is found through its parent, so it is
	// looked for before the client is ended.
	background := context.WithoutCancel(ctx)
	cmd.Cancel = func() error {
		processes.note(background, cmd.Process.Pid)
		err := cmd.Process.Kill()
		processes.end(background)
		return err
	}
	if !processHandles {
		// An end at once must not signal a number that can belong to
		// another process by now, so it looks at the table as well.
		defer stop.AtOnce(ctx, func() { processes.end(background) })()
	}
	forget, err := start(ctx, cmd)
	if err != nil {
		return chainText{hops: splitHops(nil, jumps)}, errors.Join(err, jumpLog.Close())
	}
	exited := make(chan struct{})
	var watcher sync.WaitGroup
	watcher.Go(func() {
		watch := chainWatch{dialer: d, jumps: jumps, log: name + logSuffix, jumpLog: name + jumpLogSuffix}
		ticker := time.NewTicker(d.watch)
		defer ticker.Stop()
		for {
			select {
			case <-exited:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if processes.count() < watch.jumps {
				processes.note(background, cmd.Process.Pid)
			}
			if multiplexed && d.withoutSocket(name+logSuffix) {
				cancel(errNoMultiplexing)
				return
			}
			if reached := watch.look(time.Now()); reached != nil {
				cancel(reached)
				return
			}
		}
	})
	err = cmd.Wait()
	forget()
	close(exited)
	watcher.Wait()
	if err != nil {
		processes.end(background)
		// The client can have started a process after the last look for its
		// children. The client has ended now, so nothing leads from it to
		// that process any more, but the log does.
		endWriters(jumpLog)
	}
	closeErr := jumpLog.Close()

	own, readErr := d.runtime.readFile(name+logSuffix, clientTextLimit)
	before, readJumpErr := d.readJumpLog(name+jumpLogSuffix, jumps)
	text := chainText{hops: splitHops(before, jumps), own: parseClientText(own)}
	if err == nil {
		return text, errors.Join(readErr, readJumpErr, closeErr)
	}
	if cause := context.Cause(ctx); cause != nil {
		return text, cause
	}
	return text, err
}

// count returns the number of the noted processes.
func (p *jumpProcesses) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.noted)
}

// withoutSocket reports whether a client states in its log that it goes on
// without its control socket.
func (d *Dialer) withoutSocket(log string) bool {
	content, err := d.runtime.readFile(log, clientTextLimit)
	return err == nil && parseClientText(content).says(textNoMultiplex)
}
