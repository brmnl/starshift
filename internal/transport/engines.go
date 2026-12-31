package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

const (
	// enginesName is the name of the record of engine identities in the
	// folder of the project, and enginesPath names the file in messages.
	// The path is a constant: no value of the configuration names it.
	enginesName = "engines"
	enginesPath = projectFolder + "/" + enginesName

	// enginesReplacementStart is the start of the name of the file in
	// which a new content of the record is written before it replaces
	// the file.
	enginesReplacementStart = "." + enginesName + "."

	// maxEnginesSize is the number of bytes read of the record, the limit
	// of the project file of host keys.
	maxEnginesSize = maxKnownHostsSize

	// maxEngineIdentityLength is the greatest length of an engine
	// identity that is recorded.
	maxEngineIdentityLength = 128
)

// ProjectEngines is the record of the engine identities of a project: the
// file .starshift/engines in the project root (HST-034). The file is text
// with one line per server of an environment: the environment, the server
// name and the engine identity, separated by single spaces. A line that
// begins with '#' is a comment. The file holds public data.
//
// A line is read as a record when it holds exactly three fields, separated
// by spaces or tabs, that are the name of an environment, the name of a
// server and an engine identity; a carriage return at its end is not
// counted. Every other line records nothing and is kept as it stands.
// When several lines record the same server of an environment, the first
// one is the record.
//
// Every access goes through the project root, so that no link can lead it
// outside the project. A change replaces the file in one step, under the
// exclusive lock on .starshift/trust.lock that the record of host keys
// uses, after the file was read again.
type ProjectEngines struct {
	projectFile
}

// NewProjectEngines returns the record of the project whose root is the
// given directory, the one that contains the configuration file. It reads
// and creates nothing.
func NewProjectEngines(root string) (*ProjectEngines, error) {
	file, err := newProjectFile(root, enginesName, enginesReplacementStart, maxEnginesSize)
	if err != nil {
		return nil, err
	}
	return &ProjectEngines{projectFile: file}, nil
}

// WithSleep returns the record of the same project with another way to
// wait between two attempts to take its lock: a function that waits for
// the duration, or until ctx ends, which is an error. The time that a
// writer waits for the lock is counted in these waits. A nil function
// leaves the wait on the clock.
func (p *ProjectEngines) WithSleep(wait func(ctx context.Context, wait time.Duration) error) *ProjectEngines {
	if wait == nil {
		return p
	}
	other := *p
	other.sleep = wait
	return &other
}

// File returns the absolute path of the record. The file need not exist.
func (p *ProjectEngines) File() string {
	return p.absolute()
}

// Identities returns the engine identity recorded for each server of the
// environment, by server name. A file that does not exist records none.
// The file is read once, and nothing is written.
func (p *ProjectEngines) Identities(environment string) (map[string]string, error) {
	if err := checkEngineEnvironment(environment); err != nil {
		return nil, err
	}
	content, err := p.read()
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, line := range parseEngines(content) {
		if !line.record || line.environment != environment {
			continue
		}
		if _, recorded := found[line.server]; !recorded {
			found[line.server] = line.identity
		}
	}
	return found, nil
}

// Record records the identity of each given server of the environment
// that has no record yet, under the lock, after reading the file again.
// It returns the names of the servers whose identity it wrote, in
// ascending order. A server whose record exists is left as it is, whether
// its identity equals the given one or not: the caller compares with
// Identities and decides. The new lines are appended in the order of the
// server names, and every other line stays as it stands.
//
// Without a server nothing is read or created. A context that has ended
// begins no change, and a context that ends while the lock is awaited
// ends the wait: nothing is written then, and the error wraps the cause
// of the context. From the lock on the change is completed whatever
// becomes of the context.
func (p *ProjectEngines) Record(ctx context.Context, environment string, identities map[string]string) ([]string, error) {
	if ctx.Err() != nil {
		return nil, fmt.Errorf("recording engine identities in the file %s: %w", enginesPath, context.Cause(ctx))
	}
	if err := checkEngineEnvironment(environment); err != nil {
		return nil, err
	}
	servers := slices.Sorted(maps.Keys(identities))
	for _, server := range servers {
		if err := checkEngine(server, identities[server]); err != nil {
			return nil, err
		}
	}
	if len(servers) == 0 {
		return nil, nil
	}
	var recorded []string
	_, err := p.update(ctx, func(content []byte) ([]byte, bool, error) {
		lines := parseEngines(content)
		held := make(map[string]bool, len(lines))
		for _, line := range lines {
			if line.record && line.environment == environment {
				held[line.server] = true
			}
		}
		for _, server := range servers {
			if held[server] {
				continue
			}
			lines = append(lines, parseEngineLine(engineLineText(environment, server, identities[server])))
			recorded = append(recorded, server)
		}
		if len(recorded) == 0 {
			return nil, false, nil
		}
		return formatEngines(lines), true, nil
	})
	if err != nil {
		return nil, err
	}
	return recorded, nil
}

// Replace replaces (or adds) the record of one server of the environment.
// It reports whether the file changed. The record takes the place of the
// first line that records the server; later lines that record the same
// server of the environment are removed, and a record that is new is
// appended. Every other line stays as it stands. A context that ends is
// treated as Record treats it.
func (p *ProjectEngines) Replace(ctx context.Context, environment, server, identity string) (bool, error) {
	if ctx.Err() != nil {
		return false, fmt.Errorf("recording engine identities in the file %s: %w", enginesPath, context.Cause(ctx))
	}
	if err := errors.Join(checkEngineEnvironment(environment), checkEngine(server, identity)); err != nil {
		return false, err
	}
	return p.update(ctx, func(content []byte) ([]byte, bool, error) {
		next, changed := replaceEngine(parseEngines(content), environment, server, identity)
		if !changed {
			return nil, false, nil
		}
		return formatEngines(next), true, nil
	})
}

// checkEngineEnvironment reports an environment that cannot stand in a
// record.
func checkEngineEnvironment(environment string) error {
	if !state.ValidName(environment) {
		return errors.New("transport: the environment of an engine record is not the name of an environment")
	}
	return nil
}

// checkEngine reports a server name or an engine identity that cannot
// stand in a record.
func checkEngine(server, identity string) error {
	switch {
	case !validName(server):
		return errors.New("transport: the server of an engine record is not the name of a server")
	case !validEngineIdentity(identity):
		return fmt.Errorf("transport: the engine identity of an engine record is not 1 to %d letters, digits and the characters ':', '_' and '-'", maxEngineIdentityLength)
	}
	return nil
}

// validEngineIdentity reports whether s can be recorded as an engine
// identity: 1 to 128 letters, digits and the characters ':', '_' and
// '-'. A Docker Engine reports a UUID, an older one twelve groups of
// four characters separated by colons.
func validEngineIdentity(s string) bool {
	if s == "" || len(s) > maxEngineIdentityLength {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isLetter(c) && !isDigit(c) && c != ':' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// engineLine is one line of the record of engine identities.
type engineLine struct {
	// text is the line as it stands in the file, without its line break.
	text string
	// record says whether the line records an identity. The three fields
	// follow, and they are empty for every other line.
	record      bool
	environment string
	server      string
	identity    string
}

// parseEngines splits the content of the record into its lines. Every
// line is returned, also one that records nothing, so that the file can
// be written again with every line that it held.
func parseEngines(content []byte) []engineLine {
	if len(content) == 0 {
		return nil
	}
	texts := strings.Split(string(content), "\n")
	if texts[len(texts)-1] == "" {
		// The last line ended with a line break.
		texts = texts[:len(texts)-1]
	}
	lines := make([]engineLine, 0, len(texts))
	for _, text := range texts {
		lines = append(lines, parseEngineLine(text))
	}
	return lines
}

// parseEngineLine reads one line: the environment, the server name and
// the engine identity, separated by spaces or tabs. A line that begins
// with '#' is a comment. A line with another number of fields, or with a
// field that is not valid, records nothing.
func parseEngineLine(text string) engineLine {
	line := engineLine{text: text}
	if strings.HasPrefix(text, "#") {
		return line
	}
	fields := strings.FieldsFunc(strings.TrimSuffix(text, "\r"), func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) != 3 || !state.ValidName(fields[0]) || !validName(fields[1]) || !validEngineIdentity(fields[2]) {
		return line
	}
	line.record, line.environment, line.server, line.identity = true, fields[0], fields[1], fields[2]
	return line
}

// engineLineText returns the line that records the identity of a server
// of an environment, without a line break.
func engineLineText(environment, server, identity string) string {
	return environment + " " + server + " " + identity
}

// formatEngines returns the content of a record with the given lines,
// each as it stands and ended by a line break.
func formatEngines(lines []engineLine) []byte {
	var b bytes.Buffer
	for _, line := range lines {
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// replaceEngine returns the lines of the record after the identity of the
// server of the environment was recorded in place of its earlier record,
// and whether they differ from the lines given. Every line that is not
// replaced or removed stays as it stands.
func replaceEngine(lines []engineLine, environment, server, identity string) ([]engineLine, bool) {
	kept := make([]engineLine, 0, len(lines)+1)
	placed, changed := false, false
	for _, line := range lines {
		switch {
		case !line.record || line.environment != environment || line.server != server:
			kept = append(kept, line)
		case placed:
			// A later line of the same server records nothing that is
			// read, and is removed.
			changed = true
		case line.identity == identity:
			kept = append(kept, line)
			placed = true
		default:
			kept = append(kept, parseEngineLine(engineLineText(environment, server, identity)))
			placed, changed = true, true
		}
	}
	if !placed {
		kept = append(kept, parseEngineLine(engineLineText(environment, server, identity)))
		changed = true
	}
	return kept, changed
}
