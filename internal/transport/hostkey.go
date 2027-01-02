package transport

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

// The lines of the client that state the host key of a server and what
// the client found for it.
const (
	// debugServerKey begins the debug line with the type and the
	// fingerprint of the key that a server presented. The client writes
	// it before it checks the key.
	debugServerKey = "Server host key: "
	// debugAuthenticating begins the debug line with the address, the
	// port and the account of a connection.
	debugAuthenticating = "Authenticating to "
	// debugFoundKey begins the debug line with the file and the line of
	// the key that the client accepted.
	debugFoundKey = "Found key in "
	// debugKeyCommand lies in the debug line with which the client states
	// how it would start the program of the option KnownHostsCommand for
	// the key that a server presented, and debugKeyCommandEnd ends the
	// arguments of that program. The client writes the line before it
	// looks at the program, in every supported version (F-852).
	debugKeyCommand    = `KnownHostsCommand-HOSTNAME command "`
	debugKeyCommandEnd = `" running as `

	textVerificationFailed = "Host key verification failed."
	textNoKeyType          = "no matching host key type found"
	textChangedStart       = "Host key for "
	textChangedEnd         = " has changed and you have requested strict checking."
	textOffendingStart     = "Offending "
	textOffendingKey       = " key in "
	textAddKeyStart        = "Add correct host key in "
	textAddKeyEnd          = " to get rid of this message."

	// fetchLogLevel is the log level of a client that fetches a host key:
	// the level at which the client states the key itself.
	fetchLogLevel = "DEBUG3"
	// absentProgram is the name in the runtime directory under which no
	// file exists. A client that fetches a host key is told to start it
	// for known host keys, states the key in its log and starts nothing.
	absentProgram = "no-program"

	observedHostKey = "the connection was ended before authentication and was not tried again; no server was changed"
)

// keyAlgorithms returns the groups of host key algorithms for which the
// host key of a server is fetched, one connection for each group: a
// server presents one host key in a connection.
func keyAlgorithms() []string {
	return []string{
		"ssh-ed25519",
		"ecdsa-sha2-nistp256,ecdsa-sha2-nistp384,ecdsa-sha2-nistp521",
		"rsa-sha2-512,rsa-sha2-256",
	}
}

// PresentedKey describes the host key that a server presented: its type
// and its SHA-256 fingerprint. It is what the network presented and
// proves nothing by itself.
type PresentedKey struct {
	Type        string
	Fingerprint string
}

// VerifiedKey describes the host key that the client accepted for a
// connection, and the trust source that holds it.
type VerifiedKey struct {
	PresentedKey
	// Source names the trust source: the project file, the variable
	// STARSHIFT_KNOWN_HOSTS or a known hosts file by its path. It is empty
	// when the client did not name the place of the key.
	Source string
	// Line is the number of the line in the source, from 1.
	Line int
}

// HostKeyError reports that the host key of a server was not accepted: no
// trust source holds it, it differs from every recorded key, or a trust
// source revokes it. The connection ended before authentication and is
// never tried again. The error wraps the structured error that a user
// sees.
type HostKeyError struct {
	// Code is ssh.host_key_unknown, ssh.host_key_changed or
	// ssh.host_key_revoked.
	Code exit.Code
	// Server is the name of the server, and Hop the hop that presented the
	// key: the name of the server for the server itself, and for a jump
	// server its address and its position on the route.
	Server string
	Hop    string
	// Presented is the key that the server presented. Its fields are empty
	// when the client did not report the key.
	Presented PresentedKey
	// Recorded holds the keys that the trust sources hold for the server,
	// for a changed key.
	Recorded []RecordedKey

	structured *exit.StructuredError
}

// Error returns the message and the code of the structured error.
func (e *HostKeyError) Error() string {
	return e.structured.Error()
}

// Unwrap returns the structured error.
func (e *HostKeyError) Unwrap() error {
	return e.structured
}

// hostKeyReport holds what a client stated about a host key that it did
// not accept, and what the trust sources hold for the server.
type hostKeyReport struct {
	profile Profile
	// host and port are the address and the port of the connection, as the
	// client stated them. The host is empty when the client stated none.
	host string
	port string
	// presented is the key that the server presented.
	presented PresentedKey
	recorded  []RecordedKey
	// consulted names the trust sources of the profile.
	consulted []string
}

// reportHostKey collects the report for a failure of the host key check
// from the text of the client and from the trust sources.
func (d *Dialer) reportHostKey(text clientText, code exit.Code) *hostKeyReport {
	profile := d.configuration.settings.Profile
	report := &hostKeyReport{profile: profile, consulted: d.trust.consulted(profile)}
	report.host, report.port = text.endpoint()
	report.presented, _ = text.presentedKey()
	if code != exit.SSHHostKeyChanged {
		return report
	}
	offending, files := text.offending()
	if name, ok := text.changedName(); ok {
		report.recorded = d.trust.recorded(name, files)
	}
	if len(report.recorded) == 0 {
		// The lines that the client named, when the names of the files
		// could not be compared with the name of the server.
		for _, named := range offending {
			if key, ok := d.trust.lineKey(named.file, named.line); ok {
				report.recorded = append(report.recorded, key)
			}
		}
	}
	return report
}

// presentedKey returns the type and the fingerprint of the key that the
// server presented, from the debug line of the client.
func (t clientText) presentedKey() (PresentedKey, bool) {
	for _, line := range t.debug {
		rest, ok := strings.CutPrefix(line, debugServerKey)
		if !ok {
			continue
		}
		keyType, fingerprint, found := strings.Cut(rest, " ")
		if _, valid := ParseFingerprint(fingerprint); !found || !valid || !validKeyType(keyType) {
			continue
		}
		return PresentedKey{Type: keyType, Fingerprint: fingerprint}, true
	}
	return PresentedKey{}, false
}

// endpoint returns the address and the port of the connection, from the
// debug line "Authenticating to <address>:<port> as '<account>'". Both
// are empty when the client wrote no such line in that form.
func (t clientText) endpoint() (host, port string) {
	for _, line := range t.debug {
		rest, ok := strings.CutPrefix(line, debugAuthenticating)
		if !ok {
			continue
		}
		address, _, found := strings.Cut(rest, " as '")
		separator := strings.LastIndexByte(address, ':')
		if !found || separator < 1 {
			continue
		}
		host, port = address[:separator], address[separator+1:]
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > maxPort || !validHost(host) {
			continue
		}
		return host, port
	}
	return "", ""
}

// account returns the account of the connection, from the same debug line
// as endpoint. It is empty when the client wrote no such line,
// and for an account with a character that is not printable.
func (t clientText) account() string {
	for _, line := range t.debug {
		rest, ok := strings.CutPrefix(line, debugAuthenticating)
		if !ok {
			continue
		}
		_, quoted, _ := strings.Cut(rest, " as '")
		account, closed := strings.CutSuffix(strings.TrimRight(quoted, "\r\n"), "'")
		if closed && !strings.ContainsFunc(account, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return account
		}
	}
	return ""
}

// lastClient returns the text from the last client on that began to
// authenticate. The text of the first hop can hold further clients before
// it: those of jump servers that the SSH configuration of the operator
// names.
func (t clientText) lastClient() clientText {
	for i := len(t.debug) - 1; i >= 0; i-- {
		if strings.HasPrefix(t.debug[i], debugAuthenticating) {
			return clientText{messages: t.messages, debug: t.debug[i:]}
		}
	}
	return t
}

// changedName returns the lookup name of a changed host key, from the
// message "Host key for <name> has changed and you have requested strict
// checking."
func (t clientText) changedName() (string, bool) {
	for _, message := range t.messages {
		rest, ok := strings.CutPrefix(message, textChangedStart)
		if !ok {
			continue
		}
		if name, found := strings.CutSuffix(rest, textChangedEnd); found && validLookupName(name) {
			return name, true
		}
	}
	return "", false
}

// place is a line of a known hosts file.
type place struct {
	file string
	line int
}

// offending returns the lines that the client named for a changed host
// key, "Offending <type> key in <file>:<line>", and the known hosts files
// that its messages name.
func (t clientText) offending() (places []place, files []string) {
	add := func(file string) {
		if filepath.IsAbs(file) && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	for _, message := range t.messages {
		if rest, ok := strings.CutPrefix(message, textAddKeyStart); ok {
			if file, found := strings.CutSuffix(rest, textAddKeyEnd); found {
				add(loggedPath(file))
			}
			continue
		}
		rest, ok := strings.CutPrefix(message, textOffendingStart)
		if !ok {
			continue
		}
		_, rest, found := strings.Cut(rest, textOffendingKey)
		separator := strings.LastIndexByte(rest, ':')
		if !found || separator < 1 {
			continue
		}
		number, err := strconv.Atoi(rest[separator+1:])
		if err != nil || number < 1 {
			continue
		}
		file := loggedPath(rest[:separator])
		if !filepath.IsAbs(file) {
			continue
		}
		add(file)
		places = append(places, place{file: file, line: number})
	}
	return places, files
}

// verifiedKey returns the key that the client accepted and the place
// where it found the key, from its debug lines.
func (t clientText) verifiedKey() (PresentedKey, place, bool) {
	presented, ok := t.presentedKey()
	if !ok {
		return PresentedKey{}, place{}, false
	}
	for _, line := range t.debug {
		rest, found := strings.CutPrefix(line, debugFoundKey)
		separator := strings.LastIndexByte(rest, ':')
		if !found || separator < 1 {
			continue
		}
		if number, err := strconv.Atoi(rest[separator+1:]); err == nil && number > 0 {
			return presented, place{file: loggedPath(rest[:separator]), line: number}, true
		}
	}
	return presented, place{}, true
}

// loggedPath returns a path as the client holds it, from the form in
// which the client writes it to its log: with a backslash doubled.
func loggedPath(path string) string {
	return strings.ReplaceAll(path, `\\`, `\`)
}

// place states where the hop is, for a message.
func (r *hostKeyReport) place(h hop) string {
	if r == nil {
		return h.at("", "")
	}
	return h.at(r.host, r.port)
}

// key states the presented key, for a message.
func (r *hostKeyReport) key() string {
	if r == nil || r.presented.Fingerprint == "" {
		return "a host key whose fingerprint the OpenSSH client did not report"
	}
	return fmt.Sprintf("the %s host key with the SHA-256 fingerprint %s", r.presented.Type, r.presented.Fingerprint)
}

// sources states the trust sources that were consulted, for a message.
func (r *hostKeyReport) sources() string {
	if r == nil {
		return "no trust source holds it"
	}
	if len(r.consulted) == 0 {
		return fmt.Sprintf("the %s profile has no trust source: the invocation has no project file %s, and the variable %s is not set", r.profile, projectKnownHostsPath, variableKnownHosts)
	}
	return fmt.Sprintf("none of the trust sources of the %s profile holds it: %s", r.profile, strings.Join(r.consulted, "; "))
}

// records states the recorded keys with their places, for a message.
func (r *hostKeyReport) records() string {
	if r == nil || len(r.recorded) == 0 {
		return "which differs from every key recorded for it"
	}
	listed := make([]string, 0, len(r.recorded))
	for _, key := range r.recorded {
		listed = append(listed, fmt.Sprintf("the %s key with the fingerprint %s in %s, line %d", key.Type, key.Fingerprint, key.Source, key.Line))
	}
	return "which differs from every key recorded for it: " + strings.Join(listed, "; ")
}

// hostKeyForm returns the error of a failure of the host key check with
// its message, its cause and its next actions.
func hostKeyForm(code exit.Code, h hop, report *hostKeyReport) *exit.StructuredError {
	switch code {
	case exit.SSHHostKeyRevoked:
		return &exit.StructuredError{
			Code:     exit.SSHHostKeyRevoked,
			Message:  fmt.Sprintf("the host key of the %s is revoked", h.name()),
			Cause:    fmt.Sprintf("%s presented %s, which a trust source marks as revoked", report.place(h), report.key()),
			Observed: observedHostKey,
			Next:     []exit.Action{{Action: "replace the host key of the " + h.kind() + ", or correct the line that revokes it"}},
		}
	case exit.SSHHostKeyChanged:
		next := []exit.Action{{
			Action:  "obtain the fingerprint of the new key through a trusted channel and compare it with the one shown, which is only what the network presented; then record the key in the project file",
			Command: commandTrust + h.server.Name + " --replace",
		}}
		if report != nil && slices.ContainsFunc(report.recorded, func(key RecordedKey) bool { return key.Source != sourceProject }) {
			next = append(next, exit.Action{Action: "remove the stale key from every other trust source by hand: starshift changes the project file only"})
		}
		return &exit.StructuredError{
			Code:     exit.SSHHostKeyChanged,
			Message:  fmt.Sprintf("the host key of the %s has changed", h.name()),
			Cause:    fmt.Sprintf("%s presented %s, %s; either the %s was replaced or reinstalled, or the connection is intercepted", report.place(h), report.key(), report.records(), h.kind()),
			Observed: observedHostKey,
			Next:     next,
		}
	default:
		return &exit.StructuredError{
			Code:     exit.SSHHostKeyUnknown,
			Message:  fmt.Sprintf("the host key of the %s is not known", h.name()),
			Cause:    fmt.Sprintf("%s presented %s, and %s", report.place(h), report.key(), report.sources()),
			Observed: observedHostKey,
			Next: []exit.Action{{
				Action:  "obtain the fingerprint of the host key through a trusted channel and compare it with the one shown, which is only what the network presented; then record the key",
				Command: commandTrust + h.server.Name,
			}},
		}
	}
}

// HostKeyOffer is what a server offered when its host keys were fetched.
// Nothing of it is trusted: the keys are what the network presented.
type HostKeyOffer struct {
	// Server is the name of the server.
	Server string
	// Hop is the position on the route of the hop that presented the keys,
	// from 0. It is 0 for a server that is reached directly.
	Hop int
	// Attempts is the number of connections that were attempted. It is set
	// with an error as well, and 0 when none was started.
	Attempts int
	// Name is the lookup name under which the client looks the host key of
	// the hop up, and under which a key is recorded: the address, or
	// "[address]:port" for a port other than 22, or the route identifier
	// of a hop behind jump servers.
	Name string
	// Keys holds the host keys that the hop presented, one for each
	// key type that it has and that the client accepts.
	Keys []HostKey
}

// FetchHostKeys reads the host keys that a server presents. For a server
// behind jump servers, FetchHopKeys reads those of one hop.
func (d *Dialer) FetchHostKeys(ctx context.Context, server string) (HostKeyOffer, error) {
	return d.FetchHopKeys(ctx, Target{Server: server}, len(d.configuration.servers[server].Jump))
}

// FetchHopKeys reads the host keys that one hop on the way to a server
// presents, without trusting one and without authenticating on that hop:
// for each group of key types it starts a client that is given no trust
// source for the hop, so that the client ends the connection when it has
// received the host key, before it sends a credential. Host key checking
// is in force as for every connection. The index is the position of the
// hop on the route, from 0; the server itself is the last hop.
//
// The hops before it are reached as for Connect: each of them is accepted
// only with a host key that a trust source holds, and the client
// authenticates there, with the identity of the server or, where the
// target states it, with the SSH agent of the operator. A hop before it
// that is not trusted ends the connection there.
//
// With the operator profile, the client first prints its effective
// configuration for the hop, which names the trust sources of the
// operator: RecordedKeys reads them from it afterwards, without another
// start of the client and also when ctx has ended meanwhile. A
// configuration that cannot be read is reported before a connection is
// opened.
//
// A failure to reach the hop is reported as for Connect, and a transient
// failure is tried again in the same way.
func (d *Dialer) FetchHopKeys(ctx context.Context, target Target, index int) (HostKeyOffer, error) {
	entry, known := d.configuration.servers[target.Server]
	if !known {
		return HostKeyOffer{}, errors.New("transport: the server has no section in the generated configuration")
	}
	if index < 0 || index > len(entry.Jump) {
		return HostKeyOffer{}, errors.New("transport: the route to the server has no hop at this position")
	}
	if err := d.enter(); err != nil {
		return HostKeyOffer{}, err
	}
	defer d.connecting.Done()
	ctx, release := d.whileOpen(ctx)
	defer release()

	h := hop{server: entry, index: index}
	if d.configuration.settings.Profile == ProfileOperator {
		if _, err := d.resolved(ctx, h); err != nil {
			return HostKeyOffer{}, err
		}
	}
	file, err := d.fetchFile(ctx, h)
	if err != nil {
		return HostKeyOffer{}, err
	}
	offer := HostKeyOffer{Server: entry.Name, Hop: index}
	for _, algorithms := range keyAlgorithms() {
		var fetched *fetchedKey
		attempts, err := d.retry(ctx, entry, func(ctx context.Context) *failure {
			var failed *failure
			fetched, failed = d.fetch(ctx, h, file, algorithms, target.Agent)
			return failed
		})
		offer.Attempts += attempts
		if err != nil {
			return HostKeyOffer{Attempts: offer.Attempts}, err
		}
		if fetched == nil {
			// The hop has no key of this group.
			continue
		}
		if offer.Name != "" && offer.Name != fetched.name {
			return HostKeyOffer{}, fetchFailure(h, "the OpenSSH client looked the host key up under two names in two connections")
		}
		offer.Name = fetched.name
		if !slices.Contains(offer.Keys, fetched.key) {
			offer.Keys = append(offer.Keys, fetched.key)
		}
	}
	if len(offer.Keys) == 0 {
		return HostKeyOffer{}, fetchFailure(h, "the "+h.kind()+" presented no host key of a type that the OpenSSH client accepts: ED25519, ECDSA or RSA")
	}
	return offer, nil
}

// fetchFile returns the path of the generated file with which the host
// keys of a hop are read, in the form for the option -F.
//
// A server that is reached directly has its own file. For a hop of a
// server behind jump servers a further file is written, in which the hop
// stands as the server and is reached through the hops before it: those
// have their trust sources in it, and the hop has none. The client
// authenticates on the hops before it, so the checks of their identity and
// of their account are made first.
func (d *Dialer) fetchFile(ctx context.Context, h hop) (string, error) {
	if h.direct() {
		return d.configuration.named(d.file, h.server.Name), nil
	}
	before := h.server.hops()[:h.index]
	if len(before) > 0 {
		if err := d.checkIdentity(ctx, h.server, before); err != nil {
			return "", err
		}
	}
	global, err := d.operatorFiles(ctx, before)
	if err != nil {
		return "", err
	}
	settings := d.configuration.settings
	trust := make([][]option, 0, len(before)+1)
	for _, files := range global {
		trust = append(trust, d.trust.options(settings.Profile, files))
	}
	trust = append(trust, []option{{name: "UserKnownHostsFile", value: noKnownHosts}, {name: "GlobalKnownHostsFile", value: noKnownHosts}})
	// The name of a server holds no dot, so the file is that of no server.
	name := configurationName + "." + h.server.Name + "." + strconv.Itoa(h.index+1)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.runtime.replaceFile(name, render(settings, h.alone(), trust)); err != nil {
		return "", err
	}
	return "./" + name, nil
}

// fetchedKey is the host key that a server presented in one connection,
// with the lookup name of the client.
type fetchedKey struct {
	name string
	key  HostKey
}

// fetchArguments returns the argument list of a client that fetches the
// host key of a hop with the given generated file. The client is given no
// known hosts file for the hop, so it accepts no key. It is told to start
// a program that does not exist for known host keys: it then states the
// lookup name, the type and the key in its log, and it starts nothing.
// These options concern the hop alone: the processes of the jump servers
// before it receive none of them.
func (d *Dialer) fetchArguments(h hop, file, name, algorithms string) []string {
	var arguments []string
	if h.index > 0 {
		arguments = append(arguments, optionVerbose, optionVerbose, optionVerbose)
	}
	arguments = append(arguments, d.configuration.enforcedWith(file)...)
	return append(arguments,
		"-o", "LogLevel="+fetchLogLevel,
		"-E", name+logSuffix,
		"-o", "UserKnownHostsFile=none",
		"-o", "GlobalKnownHostsFile=none",
		"-o", "KnownHostsCommand="+quoteArgument(filepath.Join(d.runtime.Path(), absentProgram))+" %H %t %K",
		"-o", "HostKeyAlgorithms="+algorithms,
		"-o", "IdentityAgent=none",
		"-N", "--", h.settings().Host,
	)
}

// fetch makes one attempt to read the host key that a hop presents for
// one group of key types. It returns no key and no failure when the hop
// has no key of the group.
func (d *Dialer) fetch(ctx context.Context, h hop, file, algorithms string, agent bool) (*fetchedKey, *failure) {
	name := d.next()
	directory := d.runtime.Path()
	if d.runtime.has(absentProgram) || !utf8.ValidString(directory) || strings.ContainsFunc(directory, unicode.IsControl) {
		return nil, &failure{at: h, code: exit.SSHUnclassified, reason: "host key not fetched", cause: "the runtime directory cannot be named to the OpenSSH client, or it holds a file under a name that is kept free"}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, d.establishmentOf(h), errEstablishmentDeadline)
	defer cancel()
	// The text of a hop that is reached directly is that of its client.
	text := chainText{hops: splitHops(nil, 0)}
	var err error
	arguments := d.fetchArguments(h, file, name, algorithms)
	if h.index > 0 {
		text, err = d.runChain(ctx, h.index, name, arguments, d.environment.Client(agent, false), false)
		_ = d.runtime.removeFile(name + jumpLogSuffix)
	} else {
		text.own, err = d.runFetch(ctx, name, arguments)
	}
	// A file that cannot be removed goes with the runtime directory.
	_ = d.runtime.removeFile(name + logSuffix)

	var reached *hopLimitError
	switch {
	case err == nil:
		// A client without a trust source cannot complete a connection.
		return nil, &failure{at: h, code: exit.SSHUnclassified, reason: "host key not fetched", cause: "the OpenSSH client completed a connection although it was given no trust source"}
	case errors.As(err, &reached):
		failed := d.deadlineFailure(reached, h.server)
		return nil, &failed
	case errors.Is(err, errEstablishmentDeadline):
		return nil, &failure{
			at:     h,
			code:   exit.SSHTimeout,
			reason: "establishment timed out",
			cause:  fmt.Sprintf("the host key was not received within %s, the time limit of --connect-timeout and the time limit of the authentication together%s", spell(d.establishmentOf(h)), ofEveryHop(h)),
		}
	case !errors.As(err, new(*exec.ExitError)):
		return nil, &failure{at: h, code: exit.SSHUnclassified, reason: "client not run", cause: "the OpenSSH client could not be run: " + visible(err.Error())}
	}
	if at, _ := text.failedHop(h.server); at.index == h.index {
		if text.own.says(textNoKeyType) {
			return nil, nil
		}
		if fetched, ok := text.own.fetchedKey(); ok {
			return fetched, nil
		}
	}
	var failed failure
	of := text.own
	if h.index > 0 {
		failed, of = diagnoseChain(text, d.configuration.settings, h.server)
	} else {
		failed = diagnose(text.own, d.configuration.settings, h)
	}
	switch {
	case failed.at.index == h.index && failed.code == exit.SSHHostKeyUnknown:
		// The client reached the check of the host key and did not state
		// the key in the form that is read here.
		failed = failure{at: h, code: exit.SSHUnclassified, reason: "host key not fetched", cause: "the OpenSSH client did not state the host key that the " + h.kind() + " presented: " + of.shown()}
	case failed.at.index < h.index:
		failed = d.explain(failed, of, Target{Server: h.server.Name, Agent: agent}, name)
	}
	return nil, &failed
}

// ofEveryHop ends the statement of a time limit that holds the limits of
// the hops before the given one as well.
func ofEveryHop(h hop) string {
	if h.index == 0 {
		return ""
	}
	return ", for this hop and every hop before it"
}

// runFetch runs a client that fetches the host key of a hop that is
// reached directly, and returns what it wrote to its log.
func (d *Dialer) runFetch(ctx context.Context, name string, arguments []string) (clientText, error) {
	log, err := d.runtime.createFile(name + logSuffix)
	if err != nil {
		return clientText{}, err
	}
	cmd := command(ctx, d.client.Path, arguments, d.environment.Client(false, false))
	cmd.Dir = d.runtime.Path()
	cmd.Stderr = log
	err = run(ctx, cmd)
	closeErr := log.Close()
	content, readErr := d.runtime.readFile(name+logSuffix, clientTextLimit)
	text := parseClientText(content)
	if err != nil && errors.Is(context.Cause(ctx), errEstablishmentDeadline) {
		return text, errEstablishmentDeadline
	}
	if readErr != nil || closeErr != nil {
		return text, fmt.Errorf("read the log of the client: %w", errors.Join(readErr, closeErr))
	}
	return text, err
}

// fetchedKey returns the key that the client stated for the program of
// the option KnownHostsCommand: the last three arguments of that program
// are the lookup name, the key type and the key. The key is accepted only
// when its fingerprint is the one that the client states for the key of
// the server.
func (t clientText) fetchedKey() (*fetchedKey, bool) {
	presented, ok := t.presentedKey()
	if !ok {
		return nil, false
	}
	for _, line := range t.debug {
		_, rest, found := strings.Cut(line, debugKeyCommand)
		if !found {
			continue
		}
		arguments, _, found := strings.Cut(rest, debugKeyCommandEnd)
		fields := strings.Fields(arguments)
		if !found || len(fields) < 4 {
			continue
		}
		name, keyType, encoded := fields[len(fields)-3], fields[len(fields)-2], fields[len(fields)-1]
		key, err := ParseHostKey(keyType, encoded)
		if err != nil || !validLookupName(name) || key.keyType != presented.Type || key.fingerprint != presented.Fingerprint {
			continue
		}
		return &fetchedKey{name: name, key: key}, true
	}
	return nil, false
}

// fetchFailure reports that the host keys of a server could not be read
// although the server was reached.
func fetchFailure(h hop, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHUnclassified,
		Message:  fmt.Sprintf("the host keys of the %s could not be read", h.name()),
		Scope:    exit.Scope{Server: h.server.Name},
		Cause:    cause,
		Observed: "no key was recorded and no server was changed",
		Next:     []exit.Action{{Action: "check the SSH service of the " + h.kind() + " and the version of the OpenSSH client, then run the command again"}},
	}
}
