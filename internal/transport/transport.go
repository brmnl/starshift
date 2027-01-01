// Package transport reaches servers through the OpenSSH client of the
// operator machine, the only way by which starshift reaches a server. It
// finds the client and checks its version, creates the runtime directory
// of an invocation, generates the configuration file that every ssh
// process receives with -F, and builds the argument list and the
// environment of an ssh process.
//
// A Dialer opens one shared connection per server: a process of the
// client that authenticates once and stays as the master of the
// connection, with its control socket in the runtime directory. A
// Connection carries sessions, at most eight at the same time. A Session
// runs one remote command, a constant text, with its values on standard
// input. The dialer keeps the limits and the deadlines of an invocation,
// tries again after a transient failure, and reports one result for
// every server.
//
// The client verifies the host key of every server, and nothing switches
// that off. A Trust holds the trust sources that starshift supplies: the
// file .starshift/known_hosts of the project, a ProjectTrust, and the
// value of the variable STARSHIFT_KNOWN_HOSTS. A host key that no trust
// source holds, and one that differs from the recorded keys, ends the
// connection before authentication with a HostKeyError. No connection
// records a key. FetchHostKeys reads the keys that a server presents
// without trusting one, and ProjectTrust records a key that was confirmed
// in the project file, the only file that starshift writes for the trust
// in host keys. A ProjectEngines keeps the identities of the Docker
// Engines of the servers in the file .starshift/engines of the project,
// which is written by the same rules and under the same lock.
//
// A server with an identity file is offered that identity only. Before a
// connection to it is opened, the dialer looks whether the file exists,
// and with the operator profile it reads the effective configuration of
// the client for the server and refuses a connection to which another
// configuration file adds an identity. The file is never opened by
// starshift: the client reads it, and what the client states about a file
// that it cannot use is the error ssh.identity_unusable.
//
// The client is started in the runtime directory and names its control
// socket and its log relative to it. The path that the client uses for
// the socket is therefore short, whatever the path of the runtime
// directory is.
//
// Every program is started with an argument list, never through a shell.
// Every value that enters the generated file or an argument list is
// validated first, so that none is read as an option or adds a directive.
package transport

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

// Limits of the values of a server entry.
const (
	maxNameLength = 63
	maxHostLength = 253
	maxUserLength = 32
	maxPort       = 65535
)

// commandValidate is the command that checks a configuration.
const commandValidate = "starshift config validate"

// notStarted is the observed state of every refusal of this package: it
// refuses before an ssh process that opens a connection exists.
const notStarted = "no connection was opened and no server was changed"

// Server holds the connection settings of one server of the inventory, as
// the project configuration supplies them.
type Server struct {
	// Name is the name of the server in the inventory.
	Name string
	// Host is the address: a host name, an IP address without brackets or,
	// with the operator profile, an alias of the SSH configuration of the
	// operator.
	Host string
	// User is the account. It is empty when the configuration names none.
	User string
	// Port is the SSH port. It is zero when the configuration names none.
	Port int
	// IdentityFile is the path of the private key file of the identity: an
	// absolute path or one that begins with "~/". It is empty when the
	// configuration names no identity file. The file is never opened here.
	// It is offered to the server and to its jump servers.
	IdentityFile string
	// Jump holds the jump servers through which the server is reached, in
	// the order in which they are traversed. It is empty for a server that
	// is reached directly.
	Jump []Hop
}

// validate checks every value of the server against its grammar and
// against what the profile requires.
func (s Server) validate(profile Profile) error {
	if !validName(s.Name) {
		return &exit.StructuredError{
			Class:    exit.InvalidConfiguration,
			Code:     exit.ConfigInvalid,
			Message:  "a server name is not valid",
			Cause:    "a server name is 1 to 63 characters long, consists of lower-case letters, digits and hyphens, and begins and ends with a letter or a digit",
			Observed: notStarted,
			Next:     []exit.Action{{Action: "correct the name under servers in the configuration", Command: commandValidate}},
		}
	}
	if holdsPrivateKey(s.Host) || holdsPrivateKey(s.User) {
		key := "host"
		if holdsPrivateKey(s.User) {
			key = "user"
		}
		return invalidValue(s.Name, key, "the value holds the first line of a private key; a private key is never written into the configuration")
	}
	if !validHost(s.Host) {
		return invalidValue(s.Name, "host", "host is 1 to 253 characters from letters, digits, '.', '-', '_' and ':', and does not begin with '-'")
	}
	if s.User != "" && !validUser(s.User) {
		return invalidValue(s.Name, "user", "user is 1 to 32 characters from letters, digits, '_', '.' and '-', and begins with a letter, a digit or '_'")
	}
	if s.User == "" && profile == ProfileIsolated {
		return invalidValue(s.Name, "user", "the isolated profile needs user for every server, because no other configuration can supply the account")
	}
	if s.Port < 0 || s.Port > maxPort {
		return invalidValue(s.Name, "port", "port is a whole number from 1 to 65535")
	}
	if s.IdentityFile != "" {
		if rule := identityFileRule(s.IdentityFile); rule != "" {
			return invalidValue(s.Name, "identity.file", rule)
		}
	}
	return s.validateRoute(profile)
}

// destination returns the operand that names the server on an ssh command
// line. It is the address as the configuration states it, so that the
// section of the generated file and, with the operator profile, an alias
// of the SSH configuration of the operator apply to it.
func (s Server) destination() string {
	return s.Host
}

// invalidValue reports a value of a server entry that fails its rule. The
// value itself is not repeated.
func invalidValue(server, key, rule string) *exit.StructuredError {
	path := "servers." + server + "." + key
	return &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigInvalid,
		Message:  fmt.Sprintf("the value of %s is not valid", path),
		Scope:    exit.Scope{Server: server},
		Cause:    rule,
		Observed: notStarted,
		Next:     []exit.Action{{Action: fmt.Sprintf("correct %s in the configuration", path), Command: commandValidate}},
	}
}

// validName reports whether s is a server name: 1 to 63 lower-case
// letters, digits and hyphens, with a letter or a digit at both ends.
func validName(s string) bool {
	if s == "" || len(s) > maxNameLength {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case isLower(c), isDigit(c):
		case c == '-' && i > 0 && i < len(s)-1:
		default:
			return false
		}
	}
	return true
}

// validHost reports whether s is an address: 1 to 253 letters, digits and
// the characters '.', '-', '_' and ':', the first not '-'. No character of
// this set has a meaning in a pattern of a Host line or ends an argument
// of a configuration line.
func validHost(s string) bool {
	if s == "" || len(s) > maxHostLength || s[0] == '-' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isLetter(c) && !isDigit(c) && c != '.' && c != '-' && c != '_' && c != ':' {
			return false
		}
	}
	return true
}

// validUser reports whether s is an account name: 1 to 32 letters, digits
// and the characters '_', '.' and '-', the first a letter, a digit or '_'.
func validUser(s string) bool {
	if s == "" || len(s) > maxUserLength {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case isLetter(c), isDigit(c), c == '_':
		case (c == '.' || c == '-') && i > 0:
		default:
			return false
		}
	}
	return true
}

// identityFileRule returns the rule that the path of an identity file
// breaks, or the empty string for a path that is accepted.
//
// OpenSSH replaces "${NAME}" in the path of an identity file with the
// value of an environment variable and has no way to write these two
// characters literally. A path that holds them is therefore refused.
func identityFileRule(path string) string {
	switch {
	case holdsPrivateKey(path):
		return "identity.file is the path of a key file and never the key itself: the value holds the first line of a private key"
	case !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "~/"):
		return "identity.file is an absolute path or begins with '~/'"
	case !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl):
		return "identity.file holds no control character and is valid UTF-8"
	case strings.Contains(path, "${"):
		return "identity.file does not hold the characters '${', which the OpenSSH client would replace with the value of an environment variable"
	default:
		return ""
	}
}

// holdsPrivateKey reports whether a value holds the first line of a
// private key in PEM or OpenSSH format, such as
// "-----BEGIN OPENSSH PRIVATE KEY-----".
func holdsPrivateKey(value string) bool {
	_, rest, found := strings.Cut(value, "-----BEGIN ")
	if !found {
		return false
	}
	line, _, _ := strings.Cut(rest, "\n")
	return strings.Contains(line, "PRIVATE KEY-----")
}

// quoteArgument writes s as one argument of a line of an OpenSSH
// configuration file: in double quotes, with a backslash before every
// backslash and every double quote. OpenSSH removes exactly these
// escapes, and inside the quotes neither a space nor '#' ends the
// argument. The caller excludes control characters.
func quoteArgument(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := range len(s) {
		if s[i] == '\\' || s[i] == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
	return b.String()
}

// literalPath writes a path so that OpenSSH takes every '%' in it
// literally: OpenSSH expands tokens that begin with '%' in the path of an
// identity file, and "%%" stands for one '%'.
func literalPath(path string) string {
	return strings.ReplaceAll(path, "%", "%%")
}

// visible returns text of an external program in a form that is safe to
// show: shortened, and quoted with every control character escaped.
func visible(text string) string {
	const limit = 120
	if len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "") + "..."
	}
	return strconv.Quote(text)
}

func isLower(c byte) bool  { return c >= 'a' && c <= 'z' }
func isLetter(c byte) bool { return isLower(c) || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
