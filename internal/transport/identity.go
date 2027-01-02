package transport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// resolveTimeout limits the time the client has to print its effective
	// configuration. The client opens no connection for it; with the
	// operator profile it reads the SSH configuration of the operator.
	resolveTimeout = 10 * time.Second

	// homePrefix begins the path of an identity file that lies in the home
	// directory of the account.
	homePrefix = "~/"
	// tokenHome is the token that the client replaces with the home
	// directory in the path of an identity file.
	tokenHome = "%d"
	// rootAccount is the account that is used only where the configuration
	// names it.
	rootAccount = "root"
	// noIdentity is the value of an identity entry that names no file.
	noIdentity = "none"

	// The keywords of the effective configuration that the transport reads.
	keywordIdentityFile    = "identityfile"
	keywordCertificateFile = "certificatefile"
	keywordHostName        = "hostname"
	keywordPort            = "port"
	keywordUser            = "user"
	// The settings that name where the client looks known host keys up.
	keywordUserKnownHosts    = "userknownhostsfile"
	keywordGlobalKnownHosts  = "globalknownhostsfile"
	keywordKnownHostsCommand = "knownhostscommand"

	observedIdentity = "the authentication was not completed and was not tried again; no server was changed"
)

// The lines that the client writes about an identity file that it cannot
// use.
const (
	// textLoadKey begins the message for a private key file that could not
	// be loaded, `Load key "<path>": <reason>`, and textLoadKeyEnd stands
	// before the reason.
	textLoadKey    = `Load key "`
	textLoadKeyEnd = `": `
	// textNoIdentity begins the message for an identity file that the
	// client did not find, "no such identity: <path>: <reason>".
	textNoIdentity = "no such identity: "
	// The reasons of the client that have a meaning of their own.
	reasonBadPermissions = "bad permissions"
	reasonNotPermitted   = "Permission denied"
	// textModesStart and textModesEnd enclose the modes and the path in
	// the message "Permissions 0644 for '<path>' are too open."
	textModesStart = "Permissions "
	textModesEnd   = " are too open."

	// The debug lines of the authentication. The client writes one of the
	// first two when it turns to a private key, and the third when a hop
	// names the methods that remain after a request that it did not accept.
	debugAcceptsKey  = "Server accepts key: "
	debugTryingKey   = "Trying private key: "
	debugOfferingKey = "Offering public key: "
	debugCanContinue = "Authentications that can continue: "
	debugNoMethods   = "No more authentication methods to try."
)

// identityPath returns the path of an identity file on the operator
// machine: the path of the configuration, with the home directory in
// place of a leading "~". It reports false for a path in the home
// directory when that directory is not known. The path is not cleaned:
// the client opens it as it is written, and a cleaned path can name
// another file where a part of it is a link.
func identityPath(file, home string) (string, bool) {
	rest, inHome := strings.CutPrefix(file, homePrefix)
	if !inHome {
		return file, true
	}
	if home == "" {
		return "", false
	}
	return strings.TrimSuffix(home, "/") + "/" + rest, true
}

// identityFileInfo looks at the identity file of a server: whether it
// exists and what kind of file it is. The file is not opened. A link is
// followed, as the client follows it.
func identityFileInfo(path string) (fs.FileInfo, error) {
	return os.Stat(path)
}

// CheckIdentity makes the checks of the identity of a server that need no
// connection. A server without an identity file passes.
//
// An identity file that does not exist is an error of the exit class 3,
// which names the server and the path. A path that names something other
// than a file is the error ssh.identity_unusable. A path that begins with
// "~/" is looked at only when the dialer knows the home directory of the
// account; otherwise the client states what it finds. With the operator
// profile, the client prints its effective configuration for every hop on
// the way to the server, and an identity file or a certificate file in it
// other than the identity file of the server is the error ssh.identity_conflict, which
// names each such entry. The file is never opened: the client reads it
// when it connects.
//
// Connect and ConnectAll make the same checks before their first attempt,
// so no connection that authenticates is opened without them. A command
// that shall stop before it contacts any server calls CheckIdentity for
// every server first.
func (d *Dialer) CheckIdentity(ctx context.Context, server string) error {
	entry, known := d.configuration.servers[server]
	if !known {
		return errors.New("transport: the server has no section in the generated configuration")
	}
	if err := d.enter(); err != nil {
		return err
	}
	defer d.connecting.Done()
	ctx, release := d.whileOpen(ctx)
	defer release()
	return d.checkIdentity(ctx, entry, entry.hops())
}

// checkIdentity makes the checks of CheckIdentity for a server of the
// configuration and those of its hops on which the client authenticates.
func (d *Dialer) checkIdentity(ctx context.Context, server Server, hops []hop) error {
	if server.IdentityFile == "" {
		return nil
	}
	// Without the home directory of the account, a path in it cannot be
	// looked at, and the client states what it finds.
	if path, known := identityPath(server.IdentityFile, d.home); known {
		info, err := identityFileInfo(path)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return identityMissing(server, path)
		case err != nil:
			// The file cannot be looked at, for example below a directory
			// that the account may not search. The client states what it
			// finds.
		case !info.Mode().IsRegular():
			return identityNoFile(server, path, info.Mode())
		}
	}
	if d.configuration.settings.Profile != ProfileOperator {
		// The client reads the generated file only, so no other file adds
		// an identity.
		return nil
	}
	for _, h := range hops {
		effective, err := d.resolved(ctx, h)
		if err != nil {
			return err
		}
		if !effective.holds(server.IdentityFile) {
			// Without the entry of the generated file, the output is not
			// what the check reads, and nothing can be said about further
			// entries.
			return notResolved(h, "the effective configuration that the OpenSSH client printed does not name the identity file of the server")
		}
		if added := effective.added(server.IdentityFile, d.home); len(added) > 0 {
			return identityConflict(h, effective, added)
		}
	}
	return nil
}

// checkAccount refuses a hop whose effective account is root while the
// project configuration does not name root for it (HST-005): the account
// came from the SSH configuration of the operator or of the system, or it
// is the account that runs starshift.
func checkAccount(h hop, effective effectiveConfiguration) error {
	settings := h.settings()
	switch {
	case settings.User != "":
		return nil
	case effective.user == "":
		return notResolved(h, "the effective configuration that the OpenSSH client printed does not name the account")
	case effective.user != rootAccount:
		return nil
	}
	source := "a setting User of the SSH configuration of the operator or of the system"
	if os.Getuid() == 0 {
		source = "the local account name, root, which the OpenSSH client uses where no setting User of an SSH configuration names another"
	}
	action := fmt.Sprintf("name the account under servers.%s.user in the configuration", h.server.Name)
	if h.jump() {
		action = fmt.Sprintf("name the account of the jump server %s in %s, in the form user@host", settings.Host, h.key())
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.SSHImplicitRoot,
		Message: fmt.Sprintf("the account for the %s would be root, which the configuration does not name", h.name()),
		Scope:   exit.Scope{Server: h.server.Name},
		Cause: fmt.Sprintf("the configuration names no account for %s and with the %s profile the account comes from %s; starshift uses root only where the configuration names it",
			h.at(effective.hostName, effective.port), ProfileOperator, source),
		Observed: notStarted,
		Next:     []exit.Action{{Action: action, Command: commandValidate}},
	}
}

// identityMissing reports an identity file that does not exist.
func identityMissing(server Server, path string) *exit.StructuredError {
	key := "servers." + server.Name + ".identity.file"
	cause := fmt.Sprintf("%s names %s, and no file has this path on the operator machine", key, strconv.Quote(server.IdentityFile))
	if path != server.IdentityFile {
		cause = fmt.Sprintf("%s names %s, which is %s on the operator machine, and no file has this path", key, strconv.Quote(server.IdentityFile), strconv.Quote(path))
	}
	return &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigInvalid,
		Message:  fmt.Sprintf("the identity file of the server %s does not exist: %s", server.Name, strconv.Quote(server.IdentityFile)),
		Scope:    exit.Scope{Server: server.Name},
		Cause:    cause,
		Observed: notStarted,
		Next:     []exit.Action{{Action: fmt.Sprintf("create the key file, or correct %s in the configuration", key), Command: commandValidate}},
	}
}

// identityNoFile reports a path of an identity file that names something
// other than a file. The client is not started for it: it would wait
// without end for a writer of a named pipe.
func identityNoFile(server Server, path string, mode fs.FileMode) *exit.StructuredError {
	key := "servers." + server.Name + ".identity.file"
	kind := "neither a file nor a directory"
	if mode.IsDir() {
		kind = "a directory"
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHIdentityUnusable,
		Message:  fmt.Sprintf("the identity file of the server %s cannot be used", server.Name),
		Scope:    exit.Scope{Server: server.Name},
		Cause:    fmt.Sprintf("%s names %s, which is %s and holds no private key", key, strconv.Quote(path), kind),
		Observed: notStarted,
		Next:     []exit.Action{{Action: fmt.Sprintf("name the private key file under %s in the configuration", key), Command: commandValidate}},
	}
}

// effectiveConfiguration holds what the client states as its effective
// configuration for one hop, as far as the transport reads it.
type effectiveConfiguration struct {
	// hostName and port are the address and the port to which the client
	// would connect. They are empty when the client stated none in the
	// expected form.
	hostName string
	port     string
	// user is the account with which the client would log in. It is empty
	// when the client stated none.
	user string
	// identityFiles and certificateFiles hold the entries in the order of
	// the client, as the configuration files write them: with "~" and the
	// tokens of the client in place.
	identityFiles    []string
	certificateFiles []string
	// userKnownHosts and globalKnownHosts hold the values of the two
	// settings that list known hosts files, each value as the client
	// prints it: the entries of the setting on one line, with a space
	// between two of them. They are empty when the client printed no such
	// setting.
	userKnownHosts   []string
	globalKnownHosts []string
	// knownHostsCommand states that the client would start a program for
	// known host keys: the setting is printed with a value other than
	// "none". The value itself is not kept.
	knownHostsCommand bool
}

// parseEffective reads the output of "ssh -G": one setting on each line,
// the keyword in lower case, a space and the value. A line that has no
// value, and a keyword that the transport does not read, is passed over.
func parseEffective(output string) effectiveConfiguration {
	var effective effectiveConfiguration
	for text := range strings.Lines(output) {
		keyword, value, found := strings.Cut(strings.TrimSuffix(text, "\n"), " ")
		if !found || value == "" {
			continue
		}
		switch strings.ToLower(keyword) {
		case keywordIdentityFile:
			effective.identityFiles = append(effective.identityFiles, value)
		case keywordCertificateFile:
			effective.certificateFiles = append(effective.certificateFiles, value)
		case keywordUserKnownHosts:
			effective.userKnownHosts = append(effective.userKnownHosts, value)
		case keywordGlobalKnownHosts:
			effective.globalKnownHosts = append(effective.globalKnownHosts, value)
		case keywordKnownHostsCommand:
			if !strings.EqualFold(value, noKnownHosts) {
				effective.knownHostsCommand = true
			}
		case keywordUser:
			if effective.user == "" {
				effective.user = value
			}
		case keywordHostName:
			if effective.hostName == "" && validHost(value) {
				effective.hostName = value
			}
		case keywordPort:
			if number, err := strconv.Atoi(value); effective.port == "" && err == nil && number >= 1 && number <= maxPort {
				effective.port = strconv.Itoa(number)
			}
		}
	}
	return effective
}

// holds reports whether the effective configuration names the identity
// file of the configuration, in the form in which the generated file
// writes it.
func (e effectiveConfiguration) holds(file string) bool {
	for _, entry := range e.identityFiles {
		if entry == literalPath(file) {
			return true
		}
	}
	return false
}

// addedEntry is one entry of the effective configuration of a hop that
// the identity of the configuration does not account for.
type addedEntry struct {
	// certificate is true for a certificate file and false for an identity
	// file.
	certificate bool
	// value is the entry as the client states it.
	value string
}

// String names the entry for a message.
func (a addedEntry) String() string {
	if a.certificate {
		return "the certificate file " + visible(a.value)
	}
	return "the identity file " + visible(a.value)
}

// added returns the entries that another configuration file adds to the
// identity of a hop: every identity file other than the given one, and
// every certificate file. An entry that names no file is none, and an
// entry that names the given file in another spelling is none either. The
// certificate beside an identity file is no entry: the client looks for
// it by itself.
func (e effectiveConfiguration) added(file, home string) []addedEntry {
	own, known := identityPath(file, home)
	var added []addedEntry
	for _, entry := range e.identityFiles {
		if strings.EqualFold(entry, noIdentity) || entry == literalPath(file) {
			continue
		}
		if path, ok := entryPath(entry, home); ok && known && path == own {
			continue
		}
		added = append(added, addedEntry{value: entry})
	}
	for _, entry := range e.certificateFiles {
		if strings.EqualFold(entry, noIdentity) {
			continue
		}
		added = append(added, addedEntry{certificate: true, value: entry})
	}
	return added
}

// entryPath returns the path that an identity entry of a configuration
// file stands for, and false for an entry whose path the transport cannot
// tell: one with a token of the client other than the home directory, or
// one that is relative. The client writes "%%" for one "%". Two entries
// are the same file only when their paths are equal as they are written.
func entryPath(entry, home string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(entry); i++ {
		if entry[i] != '%' {
			b.WriteByte(entry[i])
			continue
		}
		i++
		switch {
		case i < len(entry) && entry[i] == '%':
			b.WriteByte('%')
		case i < len(entry) && entry[i] == tokenHome[1] && home != "":
			b.WriteString(home)
		default:
			return "", false
		}
	}
	path, known := identityPath(b.String(), home)
	if !known || !filepath.IsAbs(path) {
		return "", false
	}
	return path, true
}

// effectiveArguments returns the argument list of a client that prints
// its effective configuration for a hop and opens no connection.
func (d *Dialer) effectiveArguments(h hop) []string {
	arguments := append([]string{"-G"}, d.configuration.enforced(d.file, h.server.Name)...)
	return append(arguments, "--", h.operand())
}

// effective runs the client with -G and returns the effective
// configuration that it prints for the hop. The client evaluates the
// generated file and, with the operator profile, the files that it
// includes. It opens no connection.
func (d *Dialer) effective(ctx context.Context, h hop) (effectiveConfiguration, error) {
	limited, cancel := context.WithTimeout(ctx, d.resolveLimit)
	defer cancel()
	output := &limitedBuffer{limit: clientTextLimit}
	problems := &limitedBuffer{limit: versionOutputLimit}
	cmd := command(limited, d.client.Path, d.effectiveArguments(h), d.environment.Client(false, false))
	cmd.Dir = d.runtime.Path()
	cmd.Stdout = output
	cmd.Stderr = problems
	err := run(limited, cmd)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return effectiveConfiguration{}, d.ended(ctx, h.server.Name)
	case errors.Is(limited.Err(), context.DeadlineExceeded):
		return effectiveConfiguration{}, notResolved(h, fmt.Sprintf("the OpenSSH client did not print its effective configuration within %s", spell(d.resolveLimit)))
	case errors.As(err, new(*exec.ExitError)):
		return effectiveConfiguration{}, notResolved(h, "the OpenSSH client did not accept its configuration and printed: "+parseClientText(problems.data).shown())
	default:
		return effectiveConfiguration{}, notResolved(h, "the OpenSSH client could not be run: "+visible(err.Error()))
	}
	if len(output.data) >= clientTextLimit {
		// The end of the output is missing, and with it possibly an entry.
		return effectiveConfiguration{}, notResolved(h, "the effective configuration that the OpenSSH client printed is too long to be read to its end")
	}
	return parseEffective(output.String()), nil
}

// resolution is the effective configuration of one hop, once the
// client has printed it in this invocation.
type resolution struct {
	mu        sync.Mutex
	done      bool
	effective effectiveConfiguration
}

// resolutionKey names one hop of a server.
type resolutionKey struct {
	server string
	hop    int
}

// resolved returns the effective configuration of a hop with the
// operator profile. The client is started once for a hop in an
// invocation: the check of the identity and the trust sources read the
// same output. A start that failed is made again at the next call.
//
// The client is started within the limit for connections that are being
// established, so that an invocation with many servers starts no more
// processes at the same time than that.
func (d *Dialer) resolved(ctx context.Context, h hop) (effectiveConfiguration, error) {
	d.mu.Lock()
	key := resolutionKey{server: h.server.Name, hop: h.index}
	r := d.resolutions[key]
	if r == nil {
		r = &resolution{}
		d.resolutions[key] = r
	}
	d.mu.Unlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return r.effective, nil
	}
	select {
	case d.establishing <- struct{}{}:
	case <-ctx.Done():
		return effectiveConfiguration{}, d.ended(ctx, h.server.Name)
	}
	effective, err := d.effective(ctx, h)
	<-d.establishing
	if err != nil {
		return effectiveConfiguration{}, err
	}
	r.effective, r.done = effective, true
	return effective, nil
}

// notResolved reports that the effective configuration of the client for
// a hop could not be read, so that the check for further identities
// could not be made or the trust sources of the hop are not known.
func notResolved(h hop, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHUnclassified,
		Message:  fmt.Sprintf("the effective SSH configuration for the %s could not be read", h.name()),
		Scope:    exit.Scope{Server: h.server.Name},
		Cause:    cause,
		Observed: notStarted,
		Next:     []exit.Action{{Action: fmt.Sprintf("check the SSH configuration of the operator, or run the command with --ssh-profile %s, which does not read it", ProfileIsolated)}},
	}
}

// identityConflict reports the entries that another configuration file
// adds to the identity of a hop. The connection is not attempted.
func identityConflict(h hop, effective effectiveConfiguration, added []addedEntry) *exit.StructuredError {
	listed := make([]string, 0, len(added))
	for _, entry := range added {
		listed = append(listed, entry.String())
	}
	key := "servers." + h.server.Name + ".identity"
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.SSHIdentityConflict,
		Message: fmt.Sprintf("another SSH configuration file adds an identity for the %s, which has %s in the configuration", h.name(), key),
		Scope:   exit.Scope{Server: h.server.Name},
		Cause: fmt.Sprintf("with the %s profile, the effective configuration of the OpenSSH client for %s holds beside the file of %s: %s; with an identity in the configuration, no other identity is offered",
			ProfileOperator, h.at(effective.hostName, effective.port), key, strings.Join(listed, "; ")),
		Observed: notStarted,
		Next: []exit.Action{
			{Action: fmt.Sprintf("remove the entry from the SSH configuration of the operator: the lines IdentityFile and CertificateFile that apply to the host %s", h.settings().Host)},
			{Action: fmt.Sprintf("run the command with --ssh-profile %s, which does not read the SSH configuration of the operator", ProfileIsolated)},
		},
	}
}

// identityProblem is the reason why the client could not use the identity
// file of a server.
type identityProblem int

// The reasons. The zero value is no reason.
const (
	// identityOpenModes: the modes of the file give access to other
	// accounts, and the client ignores such a file.
	identityOpenModes identityProblem = iota + 1
	// identityUnreadable: the account may not read the file.
	identityUnreadable
	// identityNotFound: the client did not find the file.
	identityNotFound
	// identityNoKey: the client could not load a private key from the
	// file.
	identityNoKey
	// identityPassphrase: the key needs a passphrase that was not given.
	identityPassphrase
)

// identityReport holds what a client stated about an identity file that
// it could not use.
type identityReport struct {
	profile Profile
	// file is the path of the configuration.
	file    string
	problem identityProblem
	// detail is the reason in the words of the client, or the modes that
	// it stated for a file with open modes. It may be empty.
	detail string
	// host and port are the address and the port of the connection, as the
	// client stated them.
	host string
	port string
	// asked states that the client could ask for a passphrase, and agent
	// that it could use the SSH agent of the operator.
	asked bool
	agent bool
}

// unusableIdentity classifies an authentication that failed on a hop of a
// server with an identity file. It reports true when the client stated that it
// could not use the file, or when its debug lines show that it turned to
// the private key and sent no signature. A key that the server did not
// accept is no such failure.
func unusableIdentity(text clientText, server Server, settings Settings, agent bool) (failure, bool) {
	report := &identityReport{profile: settings.Profile, file: server.IdentityFile, asked: settings.Interactive, agent: agent}
	report.host, report.port = text.endpoint()
	switch reason, found := text.keyNotLoaded(); {
	case found && reason == reasonBadPermissions:
		report.problem, report.detail = identityOpenModes, text.openModes()
	case found && reason == reasonNotPermitted:
		report.problem = identityUnreadable
	case found:
		report.problem, report.detail = identityNoKey, reason
	default:
		if reason, missing := text.identityNotFound(); missing {
			report.problem, report.detail = identityNotFound, reason
			if reason == reasonNotPermitted {
				report.problem, report.detail = identityUnreadable, ""
			}
			break
		}
		if !text.notSigned() {
			return failure{}, false
		}
		// The client turned to the private key, stated no reason and sent
		// no signature: it does so for a key with a passphrase that it
		// does not have.
		report.problem = identityPassphrase
	}
	return failure{
		code:     exit.SSHIdentityUnusable,
		reason:   "identity file not usable",
		identity: report,
	}, true
}

// keyNotLoaded returns the reason of the message `Load key "<path>":
// <reason>`, with which the client states that it could not load the
// private key of a file.
func (t clientText) keyNotLoaded() (string, bool) {
	for _, message := range t.messages {
		rest, ok := strings.CutPrefix(message, textLoadKey)
		if !ok {
			continue
		}
		// The path may hold the characters that stand before the reason.
		if separator := strings.LastIndex(rest, textLoadKeyEnd); separator >= 0 {
			return rest[separator+len(textLoadKeyEnd):], true
		}
	}
	return "", false
}

// identityNotFound returns the reason of the message "no such identity:
// <path>: <reason>", with which the client states that it did not find an
// identity file of its configuration.
func (t clientText) identityNotFound() (string, bool) {
	for _, message := range t.messages {
		rest, ok := strings.CutPrefix(message, textNoIdentity)
		if !ok {
			continue
		}
		if separator := strings.LastIndex(rest, ": "); separator >= 0 {
			return rest[separator+2:], true
		}
	}
	return "", false
}

// openModes returns the modes of the message "Permissions 0644 for
// '<path>' are too open.", as four octal digits, or the empty string.
func (t clientText) openModes() string {
	const digits = 4
	for _, message := range t.messages {
		rest, ok := strings.CutPrefix(message, textModesStart)
		if !ok || !strings.HasSuffix(rest, textModesEnd) || len(rest) < digits+1 || rest[digits] != ' ' {
			continue
		}
		modes := rest[:digits]
		if strings.Trim(modes, "01234567") == "" {
			return modes
		}
	}
	return ""
}

// notSigned reports whether the client turned to a private key and then
// had no method left, without an answer of the hop in between. A client
// that sends a signature which the hop does not accept writes the methods
// that can continue before it gives up; a client that cannot load the
// private key writes nothing.
func (t clientText) notSigned() bool {
	for i := len(t.debug) - 1; i >= 0; i-- {
		if !strings.HasPrefix(t.debug[i], debugNoMethods) {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			switch line := t.debug[j]; {
			case strings.HasPrefix(line, debugAcceptsKey), strings.HasPrefix(line, debugTryingKey):
				return true
			case strings.HasPrefix(line, debugCanContinue), strings.HasPrefix(line, debugOfferingKey):
				return false
			}
		}
		return false
	}
	return false
}

// form returns the error of an identity file that the client could not
// use, with its message, its cause and its next actions.
func (r *identityReport) form(h hop) *exit.StructuredError {
	if r == nil {
		r = &identityReport{}
	}
	key := "servers." + h.server.Name + ".identity.file"
	var problem string
	var next []exit.Action
	switch r.problem {
	case identityOpenModes:
		problem = "the modes of the file give access to other accounts, and the client does not use such a private key file"
		if r.detail != "" {
			problem = fmt.Sprintf("the file has the modes %s, which give access to other accounts, and the client does not use such a private key file", r.detail)
		}
		next = []exit.Action{{Action: "remove the access of the group and of other accounts from the file, so that it has the modes 0600"}}
	case identityUnreadable:
		problem = "the account that runs starshift may not read the file"
		next = []exit.Action{{Action: "give the account that runs starshift, and no other account, the permission to read the file"}}
	case identityNotFound:
		problem = "the client did not find the file: " + visible(r.detail)
		next = []exit.Action{{Action: fmt.Sprintf("create the key file, or correct %s in the configuration", key), Command: commandValidate}}
	case identityPassphrase:
		problem = "the private key needs a passphrase, and the client asks no question, because no terminal is attached or interaction is disabled"
		action := "use a key file without a passphrase for the server, or run the command at a terminal, where the client asks for the passphrase"
		if r.asked {
			problem = "the private key needs a passphrase, and none that opens the key was given"
			action = "run the command again and give the passphrase of the key, or use a key file without a passphrase for the server"
		}
		if r.agent {
			problem += "; the SSH agent of the operator did not hold the key either"
			action += ", or add the key to the SSH agent of the operator"
		}
		next = []exit.Action{{Action: action}}
	case identityNoKey:
		problem = "the client could not load a private key from the file: " + visible(r.detail)
		next = []exit.Action{{Action: fmt.Sprintf("name a file that holds a private key in OpenSSH or PEM format under %s in the configuration", key), Command: commandValidate}}
	default:
		problem = "the client could not use the private key of the file"
		next = []exit.Action{{Action: fmt.Sprintf("check the file that %s names in the configuration", key), Command: commandValidate}}
	}
	return &exit.StructuredError{
		Code:    exit.SSHIdentityUnusable,
		Message: fmt.Sprintf("the identity file of the server %s cannot be used", h.server.Name),
		Cause: fmt.Sprintf("with the %s profile, the OpenSSH client could not authenticate on %s with the file %s of %s: %s",
			r.profile, h.at(r.host, r.port), strconv.Quote(r.file), key, problem),
		Observed: observedIdentity,
		Next:     next,
	}
}
