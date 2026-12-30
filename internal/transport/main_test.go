package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// updateFlag is the test flag that rewrites the golden files.
	updateFlag = "update"

	// The files of a stand-in, in the directory of the stand-in.
	behaviourFile = "behaviour.json"
	recordFile    = "started.json"
)

// TestMain runs the tests. When the test binary was started under the
// name of the OpenSSH client, it acts as a stand-in for the client: no
// test starts the real client, and no test opens a connection.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == clientProgram {
		standIn()
		return
	}
	flag.Bool(updateFlag, false, "rewrite the golden files in testdata")
	m.Run()
}

// behaviour is what a stand-in does when it is started.
type behaviour struct {
	// Output is written to standard error, as the client writes its version.
	Output string `json:"output"`
	// Hang makes the stand-in stay until it is killed.
	Hang bool `json:"hang"`
}

// record is how a stand-in was started.
type record struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// standIn records its arguments and its environment in its own directory
// and then behaves as the file beside it says.
func standIn() {
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	started, err := json.Marshal(record{Args: os.Args[1:], Env: os.Environ()})
	if err != nil {
		panic(err)
	}
	if err := directory.WriteFile(recordFile, started, 0o600); err != nil {
		panic(err)
	}
	data, err := directory.ReadFile(behaviourFile)
	if err != nil {
		panic(err)
	}
	var b behaviour
	if err := json.Unmarshal(data, &b); err != nil {
		panic(err)
	}
	if _, err := fmt.Fprint(os.Stderr, b.Output); err != nil {
		panic(err)
	}
	if b.Hang {
		time.Sleep(time.Minute)
	}
	// The stand-in is a process of its own. It ends here, without the
	// pause of one second that the race detector adds to the orderly end
	// of a process.
	syscall.Exit(0)
}

// installStandIn places a stand-in for the OpenSSH client in a new
// directory and returns the directory.
func installStandIn(t *testing.T, b behaviour) string {
	t.Helper()
	directory := t.TempDir()
	installStandInAt(t, directory, b)
	return directory
}

func installStandInAt(t *testing.T, directory string, b behaviour) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("finding the test binary: %v", err)
	}
	if err := os.Symlink(binary, filepath.Join(directory, clientProgram)); err != nil {
		t.Fatalf("placing the stand-in: %v", err)
	}
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("encoding the behaviour of the stand-in: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, behaviourFile), data, 0o600); err != nil {
		t.Fatalf("writing the behaviour of the stand-in: %v", err)
	}
}

// started returns how the stand-in in the directory was started last, and
// false when it was never started.
func started(t *testing.T, directory string) (record, bool) {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(directory), recordFile)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, false
	}
	if err != nil {
		t.Fatalf("reading the record of the stand-in: %v", err)
	}
	var r record
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("decoding the record of the stand-in: %v", err)
	}
	return r, true
}

// environment returns an Environment that reads the given variables. A
// test never writes outside its own temporary directories: TMPDIR and
// XDG_RUNTIME_DIR name new folders of the test unless the test gives them.
func environment(t *testing.T, variables map[string]string) Environment {
	t.Helper()
	values := maps.Clone(variables)
	if values == nil {
		values = map[string]string{}
	}
	if _, given := values[variableTempDir]; !given {
		values[variableTempDir] = t.TempDir()
	}
	if _, given := values[variableRuntimeDir]; !given {
		values[variableRuntimeDir] = privateDir(t)
	}
	return isolated(t, NewEnvironment(func(name string) string { return values[name] }))
}

// isolated returns env after it has checked that nothing the package
// creates for it can lie outside the temporary directories of the tests:
// the temporary directory of env is a folder below the one of the tests,
// and its runtime directory is such a folder or names nothing usable.
func isolated(t *testing.T, env Environment) Environment {
	t.Helper()
	below := filepath.Clean(os.TempDir()) + string(filepath.Separator)
	if !strings.HasPrefix(filepath.Clean(env.TempDir)+string(filepath.Separator), below) || filepath.Clean(env.TempDir) == filepath.Clean(os.TempDir()) {
		t.Fatalf("temporary directory of the test environment: got %q, want a folder of the test below %s", env.TempDir, below)
	}
	if filepath.IsAbs(env.RuntimeDir) && !strings.HasPrefix(filepath.Clean(env.RuntimeDir)+string(filepath.Separator), below) {
		t.Fatalf("runtime directory of the test environment: got %q, want a folder of the test below %s", env.RuntimeDir, below)
	}
	return env
}

// structured returns err as a structured error and fails the test when it
// is none or lacks one of the parts that every error states.
func structured(t *testing.T, err error) *exit.StructuredError {
	t.Helper()
	var e *exit.StructuredError
	if !errors.As(err, &e) {
		t.Fatalf("error: got %v, want a structured error", err)
	}
	if e.Message == "" || e.Cause == "" || e.Observed == "" || len(e.Next) == 0 {
		t.Errorf("structured error: got %+v, want a message, a cause, an observed state and a next action", e)
	}
	return e
}

// golden compares got with the golden file of the given name, or rewrites
// the file when the tests run with -update.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", filepath.FromSlash(name))
	if update := flag.Lookup(updateFlag); update != nil && update.Value.String() == "true" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("creating the folder of the golden file: %v", err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatalf("writing the golden file: %v", err)
		}
		return
	}
	want, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatalf("reading the golden file (run the test with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s: got\n%s\nwant\n%s", name, got, want)
	}
}

// directive is one line of an OpenSSH configuration file: the keyword and
// its arguments after quotes and escapes were removed.
type directive struct {
	keyword   string
	arguments []string
}

func (d directive) String() string {
	return fmt.Sprintf("%s %q", d.keyword, d.arguments)
}

// parseConfiguration reads a configuration file by the rules of OpenSSH
// for lines, comments, quotes and escapes. It returns an error for a file
// that OpenSSH would not read as the generator meant it: one with a
// control character other than the line feed, or with an open quote.
func parseConfiguration(content []byte) ([]directive, error) {
	var directives []directive
	for number, text := range strings.Split(string(content), "\n") {
		for _, r := range text {
			if r < ' ' || r == 0x7f {
				return nil, fmt.Errorf("line %d holds the control character %U", number+1, r)
			}
		}
		text = strings.Trim(text, " ")
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		keyword, rest, _ := strings.Cut(text, " ")
		arguments, err := splitArguments(rest)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number+1, err)
		}
		directives = append(directives, directive{keyword: keyword, arguments: arguments})
	}
	return directives, nil
}

// splitArguments splits the arguments of a configuration line as OpenSSH
// does: at spaces outside quotes, with a backslash that escapes a quote
// or a backslash, and with '#' at the start of an argument as the start
// of a comment.
func splitArguments(s string) ([]string, error) {
	var arguments []string
	i := 0
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		if s[i] == '#' {
			break
		}
		var argument strings.Builder
		var quote byte
		for ; i < len(s); i++ {
			c := s[i]
			if c == '\\' {
				if i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '"' || s[i+1] == '\\' || (quote == 0 && s[i+1] == ' ')) {
					i++
				}
				argument.WriteByte(s[i])
				continue
			}
			if quote == 0 && (c == ' ' || c == '\t') {
				break
			}
			if quote == 0 && (c == '"' || c == '\'') {
				quote = c
				continue
			}
			if quote != 0 && c == quote {
				quote = 0
				continue
			}
			argument.WriteByte(c)
		}
		if quote != 0 {
			return nil, errors.New("a quote is not closed")
		}
		arguments = append(arguments, argument.String())
	}
	return arguments, nil
}

// section returns the directives that follow the given header of a Host
// or Match section, up to the next header.
func section(directives []directive, header directive) ([]directive, bool) {
	for i, d := range directives {
		if d.keyword != header.keyword || strings.Join(d.arguments, " ") != strings.Join(header.arguments, " ") {
			continue
		}
		var lines []directive
		for _, next := range directives[i+1:] {
			if next.keyword == "Host" || next.keyword == "Match" {
				break
			}
			lines = append(lines, next)
		}
		return lines, true
	}
	return nil, false
}

// value returns the argument of the first directive with the keyword, or
// the empty string when no directive has it with one argument.
func value(directives []directive, keyword string) string {
	for _, d := range directives {
		if d.keyword == keyword && len(d.arguments) == 1 {
			return d.arguments[0]
		}
	}
	return ""
}
