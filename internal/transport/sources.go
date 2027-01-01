package transport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// noKnownHosts is the value of a setting of the client that names no
	// known hosts file and no program for known host keys.
	noKnownHosts = "none"
	// maxKnownHostsFiles is the number of files that the client accepts
	// in one list of known hosts files.
	maxKnownHostsFiles = 32

	// observedNotRecorded is the observed state of a server whose host
	// keys were read and not recorded.
	observedNotRecorded = "nothing was recorded for the server, and no server was changed"
)

// sourceProblem is one reason why it cannot be told which keys a trust
// source of the operator holds for a server.
type sourceProblem struct {
	// what names the file or the setting.
	what string
	// reason states what stands in the way.
	reason string
}

// shown returns a path or an entry of a list of paths in a form that is
// safe to show: quoted, with every control character escaped. Unlike a
// text of the client it is not shortened below the length of a path, so
// that a message names the whole file.
func shown(path string) string {
	const limit = 4096
	if len(path) > limit {
		path = strings.ToValidUTF8(path[:limit], "") + "..."
	}
	return strconv.Quote(path)
}

// String states the problem for a message.
func (p sourceProblem) String() string {
	return p.what + " " + p.reason
}

// defaultGlobalKnownHosts returns the global known hosts files of the
// client where no configuration names others: the system-wide files. An
// effective configuration that states exactly these has no setting of the
// operator for them, and the system-wide files of the trust sources stand
// in their place.
func defaultGlobalKnownHosts() []string {
	return []string{"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}
}

// operatorSources is where the client looks known host keys up for one
// server with the operator profile, besides the files that starshift
// supplies.
type operatorSources struct {
	// files holds the known hosts files in the order in which they are
	// read: the files of the user and then the global files of the
	// effective configuration, which are the system-wide files where the
	// operator names no others.
	files []string
	// problems holds the reasons why a list of files cannot be told.
	problems []sourceProblem
	// command states that the client would start a program for known
	// host keys.
	command bool
}

// knownHostsEntries returns the entries of one list of known hosts files
// as the client prints it in its effective configuration: the paths on
// one line, with one space between two of them, and "none" alone for a
// list without a file. The client has replaced "~", its tokens and the
// variables of its environment in the files of the user; it takes a
// global file as the configuration writes it.
//
// The client does not quote an entry, so a path with a space cannot be
// told from two entries, and a relative path or a path that the client
// did not expand cannot be told from a part of such a path. Every entry
// must therefore be an absolute path without a control character. It
// reports false with the reason for a list that it cannot tell, and never
// guesses.
func knownHostsEntries(value string) (entries []string, reason string, ok bool) {
	entries = strings.Split(value, " ")
	if len(entries) == 1 && strings.EqualFold(entries[0], noKnownHosts) {
		return nil, "", true
	}
	if len(entries) > maxKnownHostsFiles {
		return nil, fmt.Sprintf("lists more than the %d files that the client accepts", maxKnownHostsFiles), false
	}
	for _, entry := range entries {
		if !filepath.IsAbs(entry) || !utf8.ValidString(entry) || strings.ContainsFunc(entry, unicode.IsControl) {
			return nil, fmt.Sprintf("holds the entry %s, which is not read as a file: the entries of the list are separated by spaces, so only an absolute path without a space and without a control character names a file", shown(entry)), false
		}
	}
	return entries, "", true
}

// spacedPath returns a path that two or more consecutive entries of a
// list form when spaces join them, and that exists. Such a list can be
// read in two ways: as the entries, or as one path with spaces.
func spacedPath(entries []string) (string, bool) {
	for first := range entries {
		joined := entries[first]
		for _, next := range entries[first+1:] {
			joined += " " + next
			if _, err := os.Lstat(joined); err == nil {
				return joined, true
			}
		}
	}
	return "", false
}

// listed returns the files of one list of known hosts files of the
// effective configuration, in their order and each once, and the reasons
// for which a value of the list cannot be told.
func listed(setting string, values []string) (files []string, problems []sourceProblem) {
	for _, value := range values {
		what := "the setting " + setting + " of the effective configuration of the OpenSSH client"
		entries, reason, ok := knownHostsEntries(value)
		if !ok {
			problems = append(problems, sourceProblem{what: what, reason: reason})
			continue
		}
		if joined, exists := spacedPath(entries); exists {
			problems = append(problems, sourceProblem{
				what:   what,
				reason: fmt.Sprintf("can be read in two ways: its entries are separated by spaces, and %s, which several entries form together, exists as well", shown(joined)),
			})
			continue
		}
		for _, entry := range entries {
			if !slices.Contains(files, entry) {
				files = append(files, entry)
			}
		}
	}
	return files, problems
}

// operatorGlobal returns the global known hosts files that the client
// reads for a server by the configuration of the operator, and the
// reasons for which the list cannot be told. They are the files that the
// setting GlobalKnownHostsFile names, and the system-wide files of the
// trust sources where the effective configuration states the default of
// the client. A connection is given these files after those of starshift,
// so that it accepts the servers that the client of the operator accepts
// (HST-023). With a reason, the list is not known and no file of it is
// returned: nothing is guessed.
func (t *Trust) operatorGlobal(effective effectiveConfiguration) (files []string, problems []sourceProblem) {
	if len(effective.globalKnownHosts) == 0 {
		// The client stated no list: it reads its default.
		return slices.Clone(t.system), nil
	}
	files, problems = listed("GlobalKnownHostsFile", effective.globalKnownHosts)
	switch {
	case len(problems) > 0:
		return nil, problems
	case slices.Equal(files, defaultGlobalKnownHosts()):
		return slices.Clone(t.system), nil
	}
	return files, nil
}

// operatorSources returns where the client looks known host keys up for
// the server whose effective configuration is given. It reports false
// when the configuration does not state both lists of known hosts files:
// the output is then not what is read here.
func (t *Trust) operatorSources(effective effectiveConfiguration) (operatorSources, bool) {
	if len(effective.userKnownHosts) == 0 || len(effective.globalKnownHosts) == 0 {
		return operatorSources{}, false
	}
	sources := operatorSources{command: effective.knownHostsCommand}
	sources.files, sources.problems = listed("UserKnownHostsFile", effective.userKnownHosts)
	global, problems := t.operatorGlobal(effective)
	sources.problems = append(sources.problems, problems...)
	for _, file := range global {
		if !slices.Contains(sources.files, file) {
			sources.files = append(sources.files, file)
		}
	}
	return sources, true
}

// held is what the trust sources hold for one lookup name.
type held struct {
	// keys holds the key lines without a marker whose names hold the name.
	keys []RecordedKey
	// authorities and revoked hold the lines with the marker
	// @cert-authority and @revoked that can apply to the name.
	authorities []RecordedKey
	revoked     []RecordedKey
	// problems holds the files of the operator that exist and cannot be
	// read.
	problems []sourceProblem
}

// held returns what the trust sources hold for the lookup name: in the
// files that starshift supplies and in the further files given, which are
// the files of the operator. A name is matched as OpenSSH matches it,
// also against a pattern and a hashed name.
//
// A line with a marker can apply to the name when its names hold the
// lookup name or, for a name with a port, the address alone: the client
// looks a server with a port of its own up a second time without the
// port.
//
// A file of the operator that does not exist holds nothing, as for the
// client. One that exists and cannot be read, is no regular file or is
// larger than the limit is a problem of the result. A file of starshift
// that cannot be read is an error.
func (t *Trust) held(name string, further []string) (held, error) {
	var found held
	own := t.files()
	files := slices.Clone(own)
	for _, file := range further {
		if !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	address := name
	if inner, ok := strings.CutPrefix(name, "["); ok {
		address, _, _ = strings.Cut(inner, "]:")
	}
	for i, file := range files {
		content, err := t.content(file)
		switch {
		case err == nil:
		case i < len(own):
			return held{}, err
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			continue
		default:
			found.problems = append(found.problems, sourceProblem{what: "the known hosts file " + shown(file), reason: unreadable(err)})
			continue
		}
		for number, line := range parseKnownHosts(content) {
			if line.kind != lineKey {
				continue
			}
			key := RecordedKey{Type: line.key.keyType, Fingerprint: line.key.fingerprint, Source: t.source(file), Line: number + 1}
			switch {
			case line.marker == "" && line.names(name):
				found.keys = append(found.keys, key)
			case line.marker == markerAuthority && (line.names(name) || line.names(address)):
				found.authorities = append(found.authorities, key)
			case line.marker == markerRevoked && (line.names(name) || line.names(address)):
				found.revoked = append(found.revoked, key)
			}
		}
	}
	return found, nil
}

// unreadable states why a known hosts file that exists cannot be read.
func unreadable(err error) string {
	var failed *fs.PathError
	switch {
	case errors.Is(err, errNoRegularFile):
		return "exists and is no regular file"
	case errors.Is(err, errKnownHostsTooBig):
		return fmt.Sprintf("is larger than the %dMiB that are read of a known hosts file", maxKnownHostsSize/(1024*1024))
	case errors.As(err, &failed):
		return "cannot be read: " + visible(failed.Err.Error())
	default:
		return "cannot be read: " + visible(err.Error())
	}
}

// RecordedKeys returns the keys that the active trust sources of the
// profile hold for a server whose host keys were fetched, in the order of
// the sources and of their lines: every key line without a marker whose
// names hold the lookup name of the offer. An error states that the keys
// of the offer must not be recorded; the keys are returned with it.
//
// The sources of both profiles are the project file and the value of the
// variable STARSHIFT_KNOWN_HOSTS. With the operator profile, the sources
// are in addition the known hosts files that the effective configuration
// of the client names for the server, and the system-wide files. The
// client prints that configuration and opens no connection for it; it is
// started once for a server in an invocation, and never with the isolated
// profile. After FetchHostKeys for the server, the configuration is at
// hand and no process is started, so the call also completes when ctx
// has ended. A file that does not exist holds no key.
//
// The error is:
//
//   - ssh.host_key_revoked when a source marks an offered key as revoked,
//     whatever else the sources hold;
//   - none when a source holds an offered key: what the sources hold is
//     then enough to decide;
//   - trust.source_unreadable when it cannot be told which files the
//     client reads, or one of them exists and cannot be read;
//   - trust.known_hosts_command when the client would start a program for
//     known host keys, which is not started here;
//   - trust.certificate_authority when a source names a certificate
//     authority for the server: only the keys of a server are read, not
//     its certificate;
//   - the error of the effective configuration that could not be read, or
//     of a file of starshift that could not be read.
//
// Nothing is written, and no file of the operator is changed.
func (d *Dialer) RecordedKeys(ctx context.Context, offer HostKeyOffer) ([]RecordedKey, error) {
	server, known := d.configuration.servers[offer.Server]
	switch {
	case !known:
		return nil, errors.New("transport: the server has no section in the generated configuration")
	case offer.Hop < 0 || offer.Hop > len(server.Jump):
		return nil, errors.New("transport: the route to the server has no hop at this position")
	case !validLookupName(offer.Name):
		return nil, errors.New("transport: the lookup name is neither an address nor an address in brackets with a port")
	}
	if err := d.enter(); err != nil {
		return nil, err
	}
	defer d.connecting.Done()
	ctx, release := d.whileOpen(ctx)
	defer release()

	h := hop{server: server, index: offer.Hop}
	profile := d.configuration.settings.Profile
	var sources operatorSources
	if profile == ProfileOperator {
		effective, err := d.resolved(ctx, h)
		if err != nil {
			return nil, err
		}
		var stated bool
		if sources, stated = d.trust.operatorSources(effective); !stated {
			// The host keys of the server were read before, so the observed
			// state is that of a server that is not recorded.
			e := notResolved(h, "the effective configuration that the OpenSSH client printed does not name its known hosts files")
			e.Observed = observedNotRecorded
			return nil, e
		}
	}
	found, err := d.trust.held(offer.Name, sources.files)
	if err != nil {
		return nil, err
	}
	holds := func(recorded []RecordedKey) []RecordedKey {
		var matching []RecordedKey
		for _, key := range recorded {
			if slices.ContainsFunc(offer.Keys, key.Holds) {
				matching = append(matching, key)
			}
		}
		return matching
	}
	problems := slices.Concat(sources.problems, found.problems)
	switch revoked := holds(found.revoked); {
	case len(revoked) > 0:
		return found.keys, keyRevoked(h, offer, revoked)
	case len(holds(found.keys)) > 0:
		return found.keys, nil
	case len(problems) > 0:
		return found.keys, sourceUnreadable(h, offer, profile, problems)
	case sources.command:
		return found.keys, commandNamed(h, offer)
	case len(found.authorities) > 0:
		return found.keys, authorityNamed(h, offer, found.authorities)
	}
	return found.keys, nil
}

// lookedUp names a hop and its lookup name, for a message.
func lookedUp(h hop, offer HostKeyOffer) string {
	return fmt.Sprintf("the %s, looked up under %s", h.name(), offer.Name)
}

// places lists recorded keys with their places, for a message.
func places(keys []RecordedKey) string {
	listed := make([]string, 0, len(keys))
	for _, key := range keys {
		listed = append(listed, fmt.Sprintf("the %s key with the fingerprint %s in %s, line %d", key.Type, key.Fingerprint, key.Source, key.Line))
	}
	return strings.Join(listed, "; ")
}

// keyRevoked reports a server that offers a key which a trust source
// marks as revoked.
func keyRevoked(h hop, offer HostKeyOffer, revoked []RecordedKey) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHHostKeyRevoked,
		Message:  fmt.Sprintf("the host key of the %s is revoked", h.name()),
		Scope:    exit.Scope{Server: offer.Server},
		Cause:    fmt.Sprintf("%s, offers a key that a trust source marks as revoked: %s; a revoked key is never accepted", lookedUp(h, offer), places(revoked)),
		Observed: observedNotRecorded,
		Next:     []exit.Action{{Action: "replace the host key of the " + h.kind() + ", or correct the line that revokes it"}},
	}
}

// sourceUnreadable reports a server for which it cannot be told what a
// trust source of the operator holds.
func sourceUnreadable(h hop, offer HostKeyOffer, profile Profile, problems []sourceProblem) *exit.StructuredError {
	listed := make([]string, 0, len(problems))
	for _, problem := range problems {
		listed = append(listed, problem.String())
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.TrustSourceUnreadable,
		Message: fmt.Sprintf("a trust source for the %s cannot be read", h.name()),
		Scope:   exit.Scope{Server: offer.Server},
		Cause: fmt.Sprintf("with the %s profile, the known hosts files of the operator and of the system are trust sources for %s, and it cannot be told what they hold: %s; no trust source that was read holds a key that the %s offers, so the offered keys can be new, known or changed",
			profile, lookedUp(h, offer), strings.Join(listed, "; "), h.kind()),
		Observed: observedNotRecorded,
		Next: []exit.Action{
			{Action: "make each named file a regular file that the account which runs starshift can read, and name every file of UserKnownHostsFile and GlobalKnownHostsFile in the SSH configuration of the operator by an absolute path without a space"},
			{Action: fmt.Sprintf("or run the command with --ssh-profile %s, which reads the project file and the variable %s only", ProfileIsolated, variableKnownHosts)},
		},
	}
}

// commandNamed reports a server for which the client would start a
// program for known host keys.
func commandNamed(h hop, offer HostKeyOffer) *exit.StructuredError {
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.TrustKnownHostsCommand,
		Message: fmt.Sprintf("the SSH configuration of the operator names a program for the host keys of the %s", h.name()),
		Scope:   exit.Scope{Server: offer.Server},
		Cause: fmt.Sprintf("with the %s profile, the effective configuration of the OpenSSH client holds the setting KnownHostsCommand for %s; the program is a trust source that is not started here, so the keys that it holds are not known, and no trust source that was read holds a key that the %s offers",
			ProfileOperator, lookedUp(h, offer), h.kind()),
		Observed: observedNotRecorded,
		Next: []exit.Action{
			{Action: fmt.Sprintf("run the command with --ssh-profile %s, which does not read the SSH configuration of the operator; a key in the project file is accepted with both profiles", ProfileIsolated)},
			{Action: fmt.Sprintf("or remove the setting KnownHostsCommand that applies to the host %s from the SSH configuration of the operator", h.settings().Host)},
		},
	}
}

// authorityNamed reports a server for which a trust source names a
// certificate authority, while no source holds a key that it offers.
func authorityNamed(h hop, offer HostKeyOffer, authorities []RecordedKey) *exit.StructuredError {
	listed := make([]string, 0, len(authorities))
	for _, authority := range authorities {
		listed = append(listed, fmt.Sprintf("%s, line %d, with the %s key %s", authority.Source, authority.Line, authority.Type, authority.Fingerprint))
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.TrustCertificateAuthority,
		Message: fmt.Sprintf("a trust source names a certificate authority for the %s", h.name()),
		Scope:   exit.Scope{Server: offer.Server},
		Cause: fmt.Sprintf("a line with the marker %s names %s: %s; the host keys of a server are read and not its certificate, so it cannot be told whether the server is trusted through the authority, and no trust source holds a key that the %s offers",
			markerAuthority, lookedUp(h, offer), strings.Join(listed, "; "), h.kind()),
		Observed: observedNotRecorded,
		Next: []exit.Action{
			{Action: "record nothing for a server that presents a host certificate of the authority: a connection accepts the certificate"},
			{Action: "for a server without such a certificate, change the names of the line by hand so that they no longer hold the server, then run the command again"},
		},
	}
}
