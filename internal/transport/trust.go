package transport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// variableKnownHosts is the variable whose value is the content of a
	// known hosts file: a trust source with both profiles.
	variableKnownHosts = "STARSHIFT_KNOWN_HOSTS"
	// knownHostsName is the name of the file in the runtime directory that
	// holds the value of the variable for the client.
	knownHostsName = "known_hosts"

	// The names of the trust sources in messages.
	sourceProject  = "the project file " + projectKnownHostsPath
	sourceVariable = "the variable " + variableKnownHosts
	sourceOperator = "the known hosts files of the operator and of the system, as the OpenSSH client resolves them"
)

// Trust holds the trust sources of one invocation that starshift itself
// supplies: the project file and the value of the variable
// STARSHIFT_KNOWN_HOSTS. The profile decides whether the known hosts
// files of the operator and of the system are trust sources as well.
type Trust struct {
	// project is the record of the project. It is nil for an invocation
	// without a project.
	project *ProjectTrust
	// variable is the path of the file in the runtime directory that holds
	// the value of the variable. It is empty when the variable is not set.
	variable string
	runtime  *RuntimeDir
	// system holds the system-wide known hosts files, which the client is
	// given with the operator profile. The invocation names them.
	system []string
}

// NewTrust prepares the trust sources of an invocation. The project may
// be nil. The text is the value of the variable STARSHIFT_KNOWN_HOSTS,
// empty when the variable is not set: it is validated and written to the
// runtime directory, never into the project. The system files are the
// system-wide known hosts files, the ones that OpenSSH reads when no
// configuration names others: the invocation names them, each by an
// absolute path, and with none the client is given no such file.
//
// A line of the value that is no line of a known hosts file is a usage
// error (exit class 2) that names the number of the line. A project file
// that cannot be opened below the project root is refused (exit class 4).
func NewTrust(project *ProjectTrust, knownHosts string, system []string, runtime *RuntimeDir) (*Trust, error) {
	if runtime == nil {
		return nil, errors.New("transport: the trust sources have no runtime directory")
	}
	for _, file := range system {
		// The client takes the path of a global known hosts file as it
		// stands, so a relative path would name a file of the directory in
		// which the client is started.
		if !filepath.IsAbs(file) {
			return nil, errors.New("transport: a system-wide known hosts file is not named by an absolute path")
		}
	}
	trust := &Trust{project: project, runtime: runtime, system: slices.Clone(system)}
	if project != nil {
		// The file is read once here, so that a file that leads outside the
		// project is refused before the client is given its path.
		if _, err := project.read(); err != nil {
			return nil, err
		}
	}
	if knownHosts == "" {
		return trust, nil
	}
	if err := ValidateKnownHosts(knownHosts); err != nil {
		return nil, err
	}
	file, err := runtime.WriteFile(knownHostsName, []byte(knownHosts))
	if err != nil {
		return nil, err
	}
	trust.variable = file
	return trust, nil
}

// ValidateKnownHosts checks the value of the variable
// STARSHIFT_KNOWN_HOSTS: every line is empty, a comment or a line of a
// known hosts file in the format of OpenSSH. The error for the first line
// that is none is a usage error (exit class 2) that names the number of
// the line. It does not repeat the line.
func ValidateKnownHosts(text string) error {
	for i, line := range parseKnownHosts([]byte(text)) {
		if line.kind != lineInvalid {
			continue
		}
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageInvalidEnvironmentVariable,
			Message:  fmt.Sprintf("the environment variable %s has an invalid value: line %d is no line of a known hosts file", variableKnownHosts, i+1),
			Cause:    fmt.Sprintf("line %d: %s", i+1, line.problem),
			Observed: notStarted,
			Next:     []exit.Action{{Action: fmt.Sprintf("set %s to the content of a known hosts file in the format of OpenSSH, with keys that were compared with fingerprints obtained through a trusted channel, or unset it", variableKnownHosts)}},
		}
	}
	return nil
}

// files returns the known hosts files that starshift supplies, in the
// order in which the client is given them: the project file, whether it
// exists or not, and the file with the value of the variable.
func (t *Trust) files() []string {
	var files []string
	if t.project != nil {
		files = append(files, t.project.File())
	}
	if t.variable != "" {
		files = append(files, t.variable)
	}
	return files
}

// options returns the options that give a client the trust sources of
// the profile.
//
// The files of starshift are given as global known hosts files, which the
// client only reads. With the isolated profile the client is given no
// other file, so it uses the project file and the variable only, and
// nothing when neither exists. With the operator profile the client reads
// in addition its own known hosts files of the user, as its configuration
// names them, and the global files of the operator, which follow those of
// starshift in the list: the option on the command line would otherwise
// replace them. They are the files that operatorGlobal returned for the
// server, and no file with the isolated profile.
func (t *Trust) options(profile Profile, operator []string) []option {
	files := t.files()
	var options []option
	if profile == ProfileOperator {
		for _, file := range operator {
			if !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	} else {
		options = append(options, option{name: "UserKnownHostsFile", value: noKnownHosts})
	}
	value := noKnownHosts
	if len(files) > 0 {
		quoted := make([]string, 0, len(files))
		for _, file := range files {
			// The client takes the path of a global known hosts file as it
			// stands: it expands no token and no variable in it.
			quoted = append(quoted, quoteArgument(file))
		}
		value = strings.Join(quoted, " ")
	}
	return append(options, option{name: "GlobalKnownHostsFile", value: value})
}

// commandLine returns the options as arguments of a command line.
func commandLine(options []option) []string {
	arguments := make([]string, 0, 2*len(options))
	for _, o := range options {
		arguments = append(arguments, "-o", o.name+"="+o.value)
	}
	return arguments
}

// consulted names the trust sources of the profile, for a message.
func (t *Trust) consulted(profile Profile) []string {
	var sources []string
	if t.project != nil {
		sources = append(sources, sourceProject)
	}
	if t.variable != "" {
		sources = append(sources, sourceVariable)
	}
	if profile == ProfileOperator {
		sources = append(sources, sourceOperator)
	}
	return sources
}

// source names the trust source that a known hosts file is, for a
// message: the project file, the variable, or the file itself.
func (t *Trust) source(file string) string {
	switch {
	case t.project != nil && file == t.project.File():
		return sourceProject
	case t.variable != "" && file == t.variable:
		return sourceVariable
	default:
		return "the file " + strconv.Quote(file)
	}
}

// RecordedKey is a key that a trust source holds for a host.
type RecordedKey struct {
	// Type and Fingerprint describe the key.
	Type        string
	Fingerprint string
	// Source names the trust source: the project file, the variable
	// STARSHIFT_KNOWN_HOSTS or a known hosts file by its path.
	Source string
	// Line is the number of the line in the source, from 1.
	Line int
}

// InProjectFile reports whether the project file holds the key.
func (k RecordedKey) InProjectFile() bool {
	return k.Source == sourceProject
}

// Holds reports whether the recorded key is the given host key.
func (k RecordedKey) Holds(key HostKey) bool {
	return !key.IsZero() && k.Type == key.keyType && k.Fingerprint == key.fingerprint
}

// recorded returns the keys that the trust sources hold for the lookup
// name: every key line without a marker whose names hold the name, in the
// files that starshift supplies and in the further files given, which are
// the files of the operator that the client named. A file that cannot be
// read contributes no key.
func (t *Trust) recorded(name string, further []string) []RecordedKey {
	var keys []RecordedKey
	files := t.files()
	for _, file := range further {
		if !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	for _, file := range files {
		content, err := t.content(file)
		if err != nil {
			// The keys make a message complete. A file that cannot be read
			// leaves the message without its keys and changes nothing else.
			continue
		}
		for i, line := range parseKnownHosts(content) {
			if line.marker == "" && line.names(name) {
				keys = append(keys, RecordedKey{Type: line.key.keyType, Fingerprint: line.key.fingerprint, Source: t.source(file), Line: i + 1})
			}
		}
	}
	return keys
}

// lineKey returns the key of one line of a known hosts file, by the
// number of the line from 1.
func (t *Trust) lineKey(file string, number int) (RecordedKey, bool) {
	content, err := t.content(file)
	if err != nil {
		return RecordedKey{}, false
	}
	lines := parseKnownHosts(content)
	if number < 1 || number > len(lines) || lines[number-1].kind != lineKey {
		return RecordedKey{}, false
	}
	key := lines[number-1].key
	return RecordedKey{Type: key.keyType, Fingerprint: key.fingerprint, Source: t.source(file), Line: number}, true
}

// The reasons why a known hosts file that exists holds no content that
// can be read.
var (
	errNoRegularFile    = errors.New("transport: a known hosts file is no regular file")
	errKnownHostsTooBig = errors.New("transport: a known hosts file is larger than the limit")
)

// content returns the content of a known hosts file: the project file
// through the project root, the file of the variable from the runtime
// directory, and a file of the operator by the absolute path under which
// the client named it. For a file of the operator that does not exist,
// the error wraps fs.ErrNotExist; a file that is larger than the limit is
// not read in part.
func (t *Trust) content(file string) ([]byte, error) {
	switch {
	case t.project != nil && file == t.project.File():
		return t.project.read()
	case t.variable != "" && file == t.variable:
		return t.runtime.readFile(knownHostsName, maxKnownHostsSize)
	case !filepath.IsAbs(file):
		return nil, errors.New("transport: a known hosts file is not named by an absolute path")
	}
	// Only a regular file is opened: another kind of file could keep the
	// reader waiting.
	info, err := os.Stat(file)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errNoRegularFile
	}
	opened, err := os.Open(file) //nolint:gosec // The path is the one under which the OpenSSH client named a known hosts file of the operator. The file is only read.
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(opened, maxKnownHostsSize+1))
	if err = errors.Join(err, opened.Close()); err != nil {
		return nil, err
	}
	if len(content) > maxKnownHostsSize {
		return nil, errKnownHostsTooBig
	}
	return content, nil
}
