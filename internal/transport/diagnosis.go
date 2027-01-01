package transport

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// debugPrefix begins every line that the client writes at a debug
	// level, before the number of the level.
	debugPrefix = "debug"
	// clientTextLimit is the number of bytes kept of what a client wrote.
	clientTextLimit = 64 * 1024
	// shownTextLimit is the number of bytes of client text that an error
	// shows.
	shownTextLimit = 600

	commandTrust   = "starshift server trust --servers "
	commandStatus  = "starshift status"
	commandRecover = "starshift recover"
)

// clientText is what one process of the OpenSSH client wrote to its log:
// the messages apart from the debug lines.
type clientText struct {
	// messages holds the lines of the level INFO and above.
	messages []string
	// debug holds the debug lines without their prefix.
	debug []string
}

// parseClientText splits the log of a client into its lines. The client
// ends a line with a carriage return and a line feed.
func parseClientText(log []byte) clientText {
	var text clientText
	for line := range strings.Lines(string(log)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if rest, ok := debugLine(line); ok {
			text.debug = append(text.debug, rest)
			continue
		}
		if versionLine(line) {
			text.debug = append(text.debug, line)
			continue
		}
		text.messages = append(text.messages, line)
	}
	return text
}

// debugLine returns the text of a debug line: what follows "debug1: ",
// "debug2: " or "debug3: ".
func debugLine(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, debugPrefix)
	if !ok || len(rest) < 3 || rest[0] < '1' || rest[0] > '3' || rest[1] != ':' || rest[2] != ' ' {
		return "", false
	}
	return rest[3:], true
}

// versionLine reports whether a line is the one with which a client states
// its version and that of its cryptographic library. With the option "-v" a
// client up to 9.6 writes it without the prefix of a debug line, and one
// from 10.0 on with it (F-2907).
func versionLine(line string) bool {
	_, ok := ParseVersion(line)
	return ok && strings.Contains(line, ", ")
}

// says reports whether a message holds the text.
func (t clientText) says(text string) bool {
	for _, message := range t.messages {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// saysAny reports whether a message holds one of the texts.
func (t clientText) saysAny(texts ...string) bool {
	for _, text := range texts {
		if t.says(text) {
			return true
		}
	}
	return false
}

// reached reports whether a debug line begins with the text.
func (t clientText) reached(text string) bool {
	for _, line := range t.debug {
		if strings.HasPrefix(line, text) {
			return true
		}
	}
	return false
}

// shown returns the messages in a form that is safe to show: on one
// line, shortened, and quoted with every control character escaped.
func (t clientText) shown() string {
	joined := strings.Join(t.messages, "; ")
	if len(joined) > shownTextLimit {
		joined = strings.ToValidUTF8(joined[:shownTextLimit], "") + "..."
	}
	return strconv.Quote(joined)
}

// address returns the address that the client tried last, from its debug
// lines "Connecting to <host> [<address>] port <port>." and "connect to
// address <address> port <port>: <error>".
func (t clientText) address() (netip.Addr, bool) {
	for i := len(t.debug) - 1; i >= 0; i-- {
		line := t.debug[i]
		if rest, ok := strings.CutPrefix(line, "connect to address "); ok {
			field, _, _ := strings.Cut(rest, " ")
			if address, err := netip.ParseAddr(field); err == nil {
				return address, true
			}
		}
		if !strings.HasPrefix(line, "Connecting to ") {
			continue
		}
		_, rest, found := strings.Cut(line, " [")
		if !found {
			continue
		}
		field, _, found := strings.Cut(rest, "]")
		if !found {
			continue
		}
		if address, err := netip.ParseAddr(field); err == nil {
			return address, true
		}
	}
	return netip.Addr{}, false
}

// family names the address family of an address.
func family(address netip.Addr) string {
	if address.Is4() || address.Is4In6() {
		return "IPv4"
	}
	return "IPv6"
}

// The lines that the client writes while it connects, as far as the
// transport reads them.
const (
	debugEstablished = "Connection established."
	debugIdentified  = "Remote protocol version"
	textNoMultiplex  = "disabling multiplexing"
	textRefusedPeer  = "Session open refused by peer"
)

// failure is the reason why no connection to a server was opened.
type failure struct {
	// at is the hop that the failure concerns.
	at   hop
	code exit.Code
	// transient marks a failure after which the establishment is tried
	// again.
	transient bool
	// reason states the failure in a few words, for the log of a retry.
	reason string
	// cause states the failure in one sentence.
	cause string
	// report holds the details of a failure of the host key check. It is
	// nil for every other failure.
	report *hostKeyReport
	// identity holds the details of an identity file that the client could
	// not use. It is nil for every other failure.
	identity *identityReport
}

// diagnose classifies what the client wrote when it failed to open a
// connection. Only a text that identifies its condition without doubt is
// classified; everything else is the failure ssh.unclassified, which
// carries the text.
func diagnose(text clientText, settings Settings, at hop) failure {
	failed := diagnoseText(text, settings, at.kind())
	failed.at = at
	return failed
}

// diagnoseText classifies what the client wrote. The kind names the hop in
// the cause: a server or a jump server.
func diagnoseText(text clientText, settings Settings, kind string) failure {
	switch {
	case text.saysAny(textNoMultiplex, "unix_listener:", "mux listener", "muxserver_listen"):
		return failure{
			code:   exit.SSHControlSocket,
			reason: "control socket not created",
			cause:  "the OpenSSH client could not create the control socket of the connection in the runtime directory: " + text.shown(),
		}
	case text.saysAny("is marked as revoked", "was revoked and you have requested strict checking"):
		return failure{
			code:   exit.SSHHostKeyRevoked,
			reason: "revoked host key",
			cause:  "the " + kind + " presented a host key that a trust source marks as revoked",
		}
	case text.saysAny("REMOTE HOST IDENTIFICATION HAS CHANGED", "has changed and you have requested strict checking"):
		return failure{
			code:   exit.SSHHostKeyChanged,
			reason: "changed host key",
			cause:  "the " + kind + " presented a host key that differs from every key recorded for it: the " + kind + " was replaced or reinstalled, or the connection is intercepted",
		}
	case text.says("host key is known for") && text.says("you have requested strict checking"), text.keyNotAccepted():
		return failure{
			code:   exit.SSHHostKeyUnknown,
			reason: "unknown host key",
			cause:  "the " + kind + " presented a host key that no trust source holds",
		}
	case text.saysAny("Permission denied (", "Too many authentication failures"):
		return failure{
			code:   exit.SSHAuthentication,
			reason: "authentication failed",
			cause:  "the " + kind + " accepted none of the identities that the OpenSSH client offered; only public key authentication is used",
		}
	case text.says("Could not resolve hostname"):
		return diagnoseName(text, kind)
	case text.says("connect to host"):
		return diagnoseConnect(text, settings, kind)
	case text.saysAny("timed out during banner exchange", "Connection timed out"),
		text.says("Connection to ") && text.says(" timed out"):
		return timedOut(settings)
	case closedEarly(text):
		return closedBeforeIdentification()
	default:
		return unclassified(text)
	}
}

// keyNotAccepted reports whether the client ended the connection at the
// check of the host key without a further word. A client that was given
// no known hosts file of the user states an unknown host key in this way:
// its debug lines show that it received the key, and its only message is
// that the verification failed. A changed and a revoked key have messages
// of their own.
func (t clientText) keyNotAccepted() bool {
	if len(t.messages) == 0 || !t.reached(debugServerKey) {
		return false
	}
	for _, message := range t.messages {
		if message != textVerificationFailed {
			return false
		}
	}
	return true
}

// diagnoseName classifies a failure of name resolution by the text of
// the resolver of the system.
func diagnoseName(text clientText, kind string) failure {
	switch {
	case text.saysAny("Temporary failure in name resolution", ": Try again"):
		return failure{
			code:      exit.SSHNameTemporary,
			transient: true,
			reason:    "temporary failure of name resolution",
			cause:     "the resolution of the name of the " + kind + " failed temporarily",
		}
	case text.saysAny("Name or service not known", "nodename nor servname provided, or not known", "No address associated with hostname", "Name does not resolve"):
		return failure{
			code:   exit.SSHNameUnresolved,
			reason: "name does not exist",
			cause:  "the name of the " + kind + " does not exist",
		}
	case text.says("Address family for hostname not supported"):
		return failure{
			code:   exit.SSHUnreachable,
			reason: "address family not available",
			cause:  "the name of the " + kind + " has no address of a family that the operator machine can use",
		}
	default:
		return unclassified(text)
	}
}

// diagnoseConnect classifies the line "connect to host <host> port
// <port>: <error>", which carries the error text of the system.
func diagnoseConnect(text clientText, settings Settings, kind string) failure {
	switch {
	case text.says(": Connection refused"):
		return failure{
			code:      exit.SSHRefused,
			transient: true,
			reason:    "connection refused",
			cause:     "the " + kind + " refused the connection",
		}
	case text.saysAny(": Connection timed out", ": Operation timed out"):
		return timedOut(settings)
	case text.saysAny(": Network is unreachable", ": No route to host", ": Address family not supported by protocol"):
		cause := "no route leads to the " + kind + ", or its address family is not available on the operator machine"
		if address, ok := text.address(); ok {
			cause = fmt.Sprintf("the address %s (%s) cannot be reached from the operator machine: no route leads to it, or its address family is not available", address, family(address))
		}
		return failure{code: exit.SSHUnreachable, reason: "network or address family unreachable", cause: cause}
	default:
		return unclassified(text)
	}
}

// timedOut is the failure of a connection that was not established within
// the time limit of the option --connect-timeout.
func timedOut(settings Settings) failure {
	return failure{
		code:      exit.SSHTimeout,
		transient: true,
		reason:    "connection timed out",
		cause:     fmt.Sprintf("connection timed out after %s, the time limit of --connect-timeout", spell(time.Duration(settings.connectTimeoutSeconds())*time.Second)),
	}
}

// closedEarly reports whether the other side closed the connection before
// the SSH identification exchange completed. The client names the
// exchange in its message, or its debug lines show that the connection
// was established and that no identification of the other side arrived.
func closedEarly(text clientText) bool {
	if text.says("kex_exchange_identification:") {
		return true
	}
	return text.saysAny("Connection closed by ", "Connection reset by ") &&
		text.reached(debugEstablished) && !text.reached(debugIdentified)
}

// closedBeforeIdentification is the failure of a connection that the other
// side closed before the SSH identification exchange completed.
func closedBeforeIdentification() failure {
	return failure{
		code:      exit.SSHClosedEarly,
		transient: true,
		reason:    "connection closed before the SSH identification exchange completed",
		cause:     "the other side closed the connection before the SSH identification exchange completed",
	}
}

func unclassified(text clientText) failure {
	return failure{
		code:   exit.SSHUnclassified,
		reason: "unclassified failure",
		cause:  "the OpenSSH client failed and printed: " + text.shown(),
	}
}

// structured returns the failure as the error of a server. The count is
// the number of attempts that were made.
func (f failure) structured(server string, attempts int) *exit.StructuredError {
	at := f.hopOf(Server{Name: server})
	e := f.form(at)
	e.Class = exit.Refused
	e.Scope = exit.Scope{Server: server}
	if e.Cause == "" {
		e.Cause = f.cause
		if !at.direct() {
			// The sentence of the cause names the hop (HST-052).
			e.Cause = "at the " + at.name() + ", " + at.position() + ": " + f.cause
		}
	}
	if e.Observed == "" {
		e.Observed = notStarted
	}
	if attempts > 1 {
		e.Observed = fmt.Sprintf("%d attempts were made; %s", attempts, e.Observed)
	}
	return e
}

// hopOf returns the hop that the failure of a server concerns: the server
// itself where the failure names none.
func (f failure) hopOf(server Server) hop {
	if f.at.server.Name == "" {
		return server.own()
	}
	return f.at
}

// hostKey reports whether the failure is one of the host key check.
func (f failure) hostKey() bool {
	return f.code == exit.SSHHostKeyUnknown || f.code == exit.SSHHostKeyChanged || f.code == exit.SSHHostKeyRevoked
}

// err returns the failure as the error that a caller receives: the
// structured error of the server, and for a failure of the host key check
// a *HostKeyError that wraps it and holds the keys.
func (f failure) err(server string, attempts int) error {
	e := f.structured(server, attempts)
	if !f.hostKey() {
		return e
	}
	failed := &HostKeyError{Code: f.code, Server: server, Hop: f.hopOf(Server{Name: server}).label(), structured: e}
	if f.report != nil {
		failed.Presented = f.report.presented
		failed.Recorded = slices.Clone(f.report.recorded)
	}
	return failed
}

// form returns the error of the failure with its code, its message and
// its next action.
func (f failure) form(h hop) *exit.StructuredError {
	switch f.code {
	case exit.SSHControlSocket:
		return &exit.StructuredError{
			Code:    exit.SSHControlSocket,
			Message: fmt.Sprintf("the control socket of the connection to the %s could not be created", h.name()),
			Next:    []exit.Action{{Action: "make sure that XDG_RUNTIME_DIR or the temporary directory of the system can be written to and has free space"}},
		}
	case exit.SSHHostKeyRevoked, exit.SSHHostKeyChanged, exit.SSHHostKeyUnknown:
		return hostKeyForm(f.code, h, f.report)
	case exit.SSHIdentityUnusable:
		return f.identity.form(h)
	case exit.SSHAuthentication:
		return &exit.StructuredError{
			Code:    exit.SSHAuthentication,
			Message: fmt.Sprintf("the authentication on the %s failed", h.name()),
			Next:    []exit.Action{{Action: "make sure that the account exists on the " + h.kind() + " and accepts a key that the client can offer"}},
		}
	case exit.SSHNameTemporary:
		return &exit.StructuredError{
			Code:    exit.SSHNameTemporary,
			Message: fmt.Sprintf("the name of the %s could not be resolved", h.name()),
			Next:    []exit.Action{{Action: "check the name resolution of the operator machine, then run the command again"}},
		}
	case exit.SSHNameUnresolved:
		return &exit.StructuredError{
			Code:    exit.SSHNameUnresolved,
			Message: fmt.Sprintf("the name of the %s does not exist", h.name()),
			Next:    []exit.Action{{Action: fmt.Sprintf("correct %s in the configuration", h.key()), Command: commandValidate}},
		}
	case exit.SSHRefused:
		return &exit.StructuredError{
			Code:    exit.SSHRefused,
			Message: fmt.Sprintf("the %s refused the connection", h.name()),
			Next:    []exit.Action{{Action: "check that the SSH service of the " + h.kind() + " runs and that port names its port"}},
		}
	case exit.SSHTimeout:
		return &exit.StructuredError{
			Code:    exit.SSHTimeout,
			Message: fmt.Sprintf("the connection to the %s timed out", h.name()),
			Next:    []exit.Action{{Action: "check that the " + h.kind() + " can be reached, or give --connect-timeout a longer duration"}},
		}
	case exit.SSHClosedEarly:
		return &exit.StructuredError{
			Code:    exit.SSHClosedEarly,
			Message: fmt.Sprintf("the connection to the %s was closed before the SSH identification exchange completed", h.name()),
			Next:    []exit.Action{{Action: "check the SSH service of the " + h.kind() + " and its limits for new connections, then run the command again"}},
		}
	case exit.SSHForwardingDenied:
		return &exit.StructuredError{
			Code:    exit.SSHForwardingDenied,
			Message: fmt.Sprintf("the %s refused to relay the connection", h.name()),
			Next:    []exit.Action{{Action: "permit TCP forwarding for the account on the jump server: AllowTcpForwarding and PermitOpen of its SSH service, and the options of the key in authorized_keys, decide it"}},
		}
	case exit.SSHUnreachable:
		return &exit.StructuredError{
			Code:    exit.SSHUnreachable,
			Message: fmt.Sprintf("the %s cannot be reached", h.name()),
			Next:    []exit.Action{{Action: "check the network of the operator machine and the address of the " + h.kind()}},
		}
	case exit.SSHConnectionLost:
		return &exit.StructuredError{
			Code:    exit.SSHConnectionLost,
			Message: fmt.Sprintf("the connection to the %s ended", h.name()),
			Next:    []exit.Action{{Action: "run the command again"}},
		}
	default:
		return &exit.StructuredError{
			Code:    exit.SSHUnclassified,
			Message: fmt.Sprintf("the connection to the %s failed for a reason that is not recognised", h.name()),
			Next:    []exit.Action{{Action: "read the text of the OpenSSH client in the cause, then run the command again"}},
		}
	}
}

// spell writes a duration as the command line of starshift takes it: with
// the units h, m, s and ms, and without a unit whose number is zero.
func spell(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	var b strings.Builder
	for _, unit := range []struct {
		name   string
		length time.Duration
	}{{"h", time.Hour}, {"m", time.Minute}, {"s", time.Second}, {"ms", time.Millisecond}} {
		if count := d / unit.length; count > 0 {
			b.WriteString(strconv.FormatInt(int64(count), 10) + unit.name)
			d -= count * unit.length
		}
	}
	if b.Len() == 0 {
		return "0s"
	}
	return b.String()
}
