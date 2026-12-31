package transport

import (
	"os"
	"path/filepath"
	"strings"
)

// The names of the environment variables that the transport reads.
const (
	variablePath       = "PATH"
	variableHome       = "HOME"
	variableUser       = "USER"
	variableLogname    = "LOGNAME"
	variableAuthSock   = "SSH_AUTH_SOCK"
	variableTerm       = "TERM"
	variableRuntimeDir = "XDG_RUNTIME_DIR"
	variableTempDir    = "TMPDIR"
)

// Environment holds the variables of the environment of starshift that
// the transport reads. An empty field means that the variable is not set
// or is set to the empty string.
type Environment struct {
	// Path is the value of PATH.
	Path string
	// Home is the value of HOME.
	Home string
	// User is the value of USER.
	User string
	// Logname is the value of LOGNAME.
	Logname string
	// AuthSock is the value of SSH_AUTH_SOCK, the socket of the SSH agent.
	AuthSock string
	// Term is the value of TERM.
	Term string
	// RuntimeDir is the value of XDG_RUNTIME_DIR.
	RuntimeDir string
	// TempDir is the value of TMPDIR.
	TempDir string
}

// NewEnvironment reads the variables of the transport through getenv,
// which returns the empty string for a variable that is not set.
func NewEnvironment(getenv func(name string) string) Environment {
	return Environment{
		Path:       getenv(variablePath),
		Home:       getenv(variableHome),
		User:       getenv(variableUser),
		Logname:    getenv(variableLogname),
		AuthSock:   getenv(variableAuthSock),
		Term:       getenv(variableTerm),
		RuntimeDir: getenv(variableRuntimeDir),
		TempDir:    getenv(variableTempDir),
	}
}

// Client returns the complete environment of an ssh process: PATH, HOME,
// USER and LOGNAME, SSH_AUTH_SOCK when agent is true, and TERM when
// terminal is true, each only when it has a value. No other variable of
// the environment of starshift reaches the client, so the client can send
// none of them to a server, and the programs that the client starts while
// connecting inherit nothing else.
//
// The PATH of the client holds the absolute entries only. The client and
// the programs it starts therefore find no program through the current
// directory.
//
// The result is never nil: a nil environment would make the process
// inherit the environment of starshift.
func (e Environment) Client(agent, terminal bool) []string {
	variables := make([]string, 0, 6)
	add := func(name, value string) {
		if value != "" {
			variables = append(variables, name+"="+value)
		}
	}
	add(variablePath, strings.Join(e.searchPath(), string(os.PathListSeparator)))
	add(variableHome, e.Home)
	add(variableUser, e.User)
	add(variableLogname, e.Logname)
	if agent {
		add(variableAuthSock, e.AuthSock)
	}
	if terminal {
		add(variableTerm, e.Term)
	}
	return variables
}

// FindProgram looks a program up by its name in the absolute entries of
// PATH, in their order, as the client is looked up, and returns the
// absolute path of the first executable regular file with that name. It
// starts nothing. It reports false for a program that no absolute entry
// holds, and for a name that is no plain file name.
func (e Environment) FindProgram(name string) (string, bool) {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, filepath.Separator) {
		return "", false
	}
	return lookPath(e.searchPath(), name)
}

// searchPath returns the entries of PATH in which programs are looked up:
// the absolute ones, in their order. Relative and empty entries name the
// current directory or a folder below it and are left out.
func (e Environment) searchPath() []string {
	var entries []string
	for _, entry := range filepath.SplitList(e.Path) {
		if filepath.IsAbs(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}
