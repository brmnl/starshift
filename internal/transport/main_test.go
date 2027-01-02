package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

	// Attempts scripts the starts that open a connection to one
	// destination, in their order. The last entry holds for every later
	// start. Without an entry, a start opens a connection.
	Attempts []attempt `json:"attempts"`
	// Unreachable names the destinations that refuse every connection.
	Unreachable []string `json:"unreachable"`
	// Hold is the time in milliseconds that a start which opens a
	// connection takes.
	Hold int `json:"hold"`
	// IgnoreExit makes a master answer the request to exit and stay.
	IgnoreExit bool `json:"ignore_exit"`
	// SessionStatus is the exit status of a session.
	SessionStatus int `json:"session_status"`
	// SessionLog is what the client of a session writes to its log.
	SessionLog string `json:"session_log"`
	// SessionHang makes a session stay until it is killed.
	SessionHang bool `json:"session_hang"`
	// Effective scripts the starts that print the effective configuration
	// of a destination.
	Effective effectiveOutput `json:"effective"`
}

// effectiveOutput is what a start with -G does. Without a field, the
// stand-in prints what the generated file holds for the destination.
type effectiveOutput struct {
	// Added holds the lines that another configuration file adds, such as
	// "identityfile ~/.ssh/other\n".
	Added string `json:"added"`
	// Output replaces the whole output when it is not empty.
	Output string `json:"output"`
	// Log is written to standard error.
	Log string `json:"log"`
	// Status is the exit status.
	Status int `json:"status"`
	// Hang makes the client stay until it is killed.
	Hang bool `json:"hang"`
}

// attempt is what one start that opens a connection does.
type attempt struct {
	// Log is what the client writes to its log.
	Log string `json:"log"`
	// JumpLog is what the processes for the jump servers write to the
	// error output of the client.
	JumpLog string `json:"jump_log"`
	// JumpProcess starts a process that stays, as the process of a jump
	// server does which waits for a hop. Its number goes into the file
	// jumpProcessFile.
	JumpProcess bool `json:"jump_process"`
	// JumpProcesses starts up to 200 such processes, one after the
	// other, until the client is killed. Their numbers go into the file jumpProcessesFile.
	JumpProcesses bool `json:"jump_processes"`
	// Status is the exit status. With zero a connection is opened: a
	// master runs in the background.
	Status int `json:"status"`
	// Hang makes the client stay until it is killed.
	Hang bool `json:"hang"`
}

// record is how a stand-in was started.
type record struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
}

const (
	// startsFile holds one record for every start of a stand-in.
	startsFile = "starts.jsonl"
	// activeFolder holds one file for each start that is opening a
	// connection, and activeFile the number of them at each start.
	activeFolder = "active"
	activeFile   = "active.log"
	// jumpProcessFile holds the number of the process of a jump server.
	jumpProcessFile = "jump-process"
	// jumpProcessesFile holds the numbers of several of them, one on each
	// line.
	jumpProcessesFile = "jump-processes"
	// masterArgument starts the stand-in as the master that a client
	// leaves in the background.
	masterArgument = "--stand-in-master"
	// masterLife limits the life of a master of the stand-in, so that a
	// test that fails leaves no process behind for long.
	masterLife = 2 * time.Minute

	// refusedLog is what the client writes when a server refuses the
	// connection.
	refusedLog = "ssh: connect to host 203.0.113.10 port 22: Connection refused\r\n"
)

// standIn records its arguments and its environment in its own directory
// and then behaves as the file beside it says. It never opens a
// connection: a master of the stand-in is a process that waits, and its
// control socket is a file that holds the process identifier.
func standIn() {
	// A client for a server behind jump servers is started under its plain
	// name, which the shell of the client finds through PATH.
	if !strings.ContainsRune(os.Args[0], filepath.Separator) {
		path, err := exec.LookPath(os.Args[0])
		if err != nil {
			panic(err)
		}
		os.Args[0] = path
	}
	if len(os.Args) > 1 && os.Args[1] == masterArgument {
		time.Sleep(masterLife)
		syscall.Exit(0)
	}
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	started, err := json.Marshal(record{Args: os.Args[1:], Env: os.Environ(), Dir: dir})
	if err != nil {
		panic(err)
	}
	if err := directory.WriteFile(recordFile, started, 0o600); err != nil {
		panic(err)
	}
	appendTo(directory, startsFile, append(started, '\n'))
	data, err := directory.ReadFile(behaviourFile)
	if err != nil {
		panic(err)
	}
	var b behaviour
	if err := json.Unmarshal(data, &b); err != nil {
		panic(err)
	}
	arguments := os.Args[1:]
	socket := argumentAfter(arguments, "-S")
	status := 0
	switch {
	case slices.Contains(arguments, "-G"):
		status = standInEffective(b.Effective, arguments)
	case slices.Contains(arguments, "-O"):
		status = standInControl(b, argumentAfter(arguments, "-O"), socket)
	case slices.Contains(arguments, "-N"):
		status = standInMaster(directory, b, arguments, socket)
	case socket != "":
		status = standInSession(b, arguments, socket)
	default:
		if _, err := fmt.Fprint(os.Stderr, b.Output); err != nil {
			panic(err)
		}
		if b.Hang {
			time.Sleep(time.Minute)
		}
	}
	// The stand-in is a process of its own. It ends here, without the
	// pause of one second that the race detector adds to the orderly end
	// of a process.
	syscall.Exit(status)
}

// standInEffective acts as a client that prints its effective
// configuration for a destination: the values of the section that the
// generated file holds for it, in the form of the client, and then the
// lines that the behaviour adds.
func standInEffective(e effectiveOutput, arguments []string) int {
	if e.Hang {
		time.Sleep(time.Minute)
	}
	if _, err := fmt.Fprint(os.Stderr, e.Log); err != nil {
		panic(err)
	}
	if e.Status != 0 {
		return e.Status
	}
	output := e.Output
	if output == "" {
		destination := arguments[len(arguments)-1]
		content, err := os.ReadFile(argumentAfter(arguments, "-F")) //nolint:gosec // The path is an argument that the transport built: the generated file in the runtime directory of the test.
		if err != nil {
			panic(err)
		}
		directives, err := parseConfiguration(content)
		if err != nil {
			panic(err)
		}
		lines, _ := section(directives, directive{"Host", []string{destination}})
		port := "22"
		if given := value(lines, "Port"); given != "" {
			port = given
		}
		output = "host " + destination + "\n"
		if user := value(lines, "User"); user != "" {
			output += "user " + user + "\n"
		}
		output += "hostname " + destination + "\nport " + port + "\nbatchmode yes\n"
		for _, d := range lines {
			if d.keyword == "IdentityFile" && len(d.arguments) == 1 {
				output += "identityfile " + d.arguments[0] + "\n"
			}
		}
		output += e.Added
	}
	if _, err := fmt.Fprint(os.Stdout, output); err != nil {
		panic(err)
	}
	return 0
}

// standInMaster acts as a client that opens a shared connection.
func standInMaster(directory *os.Root, b behaviour, arguments []string, socket string) int {
	destination := arguments[len(arguments)-1]
	// The number of the starts for this destination so far.
	counter := "attempts-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, destination)
	index := 0
	if info, err := directory.Stat(counter); err == nil {
		index = int(info.Size())
	}
	appendTo(directory, counter, []byte{'.'})

	// The number of starts that are opening a connection at this moment.
	if err := directory.MkdirAll(activeFolder, 0o700); err != nil {
		panic(err)
	}
	own := filepath.Join(activeFolder, strconv.Itoa(os.Getpid()))
	if err := directory.WriteFile(own, nil, 0o600); err != nil {
		panic(err)
	}
	folder, err := directory.Open(activeFolder)
	if err != nil {
		panic(err)
	}
	names, err := folder.Readdirnames(-1)
	if err != nil {
		panic(err)
	}
	appendTo(directory, activeFile, []byte(strconv.Itoa(len(names))+"\n"))

	step := attempt{}
	if len(b.Attempts) > 0 {
		step = b.Attempts[min(index, len(b.Attempts)-1)]
	}
	if slices.Contains(b.Unreachable, destination) {
		step = attempt{Log: refusedLog, Status: 255}
	}
	if log := argumentAfter(arguments, "-E"); log != "" && step.Log != "" {
		appendToFile(log, step.Log)
	}
	// The process comes before the log: a limit that the log starts can end
	// the client at any moment after it.
	if step.JumpProcess {
		jump := exec.Command(os.Args[0], masterArgument) //nolint:gosec,noctx // The stand-in starts itself as a process that outlives it, as the client does.
		jump.Stderr = os.Stderr
		if err := jump.Start(); err != nil {
			panic(err)
		}
		if err := directory.WriteFile(jumpProcessFile, []byte(strconv.Itoa(jump.Process.Pid)), 0o600); err != nil {
			panic(err)
		}
	}
	if _, err := fmt.Fprint(os.Stderr, step.JumpLog); err != nil {
		panic(err)
	}
	for i := 0; step.JumpProcesses && i < 200; i++ {
		jump := exec.Command(os.Args[0], masterArgument) //nolint:gosec,noctx // The stand-in starts itself as a process that outlives it, as the client does.
		jump.Stderr = os.Stderr
		if err := jump.Start(); err != nil {
			panic(err)
		}
		appendTo(directory, jumpProcessesFile, []byte(strconv.Itoa(jump.Process.Pid)+"\n"))
	}
	time.Sleep(time.Duration(b.Hold) * time.Millisecond)
	if step.Hang {
		time.Sleep(time.Minute)
	}
	if err := directory.Remove(own); err != nil {
		panic(err)
	}
	if step.Status != 0 {
		return step.Status
	}
	master := exec.Command(os.Args[0], masterArgument) //nolint:gosec,noctx // The stand-in starts itself as a master that outlives it, as the client does.
	master.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := master.Start(); err != nil {
		panic(err)
	}
	if err := os.WriteFile(socket, []byte(strconv.Itoa(master.Process.Pid)), 0o600); err != nil { //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
		// Without its socket the master is of no use, as for the client.
		if killErr := master.Process.Kill(); killErr != nil {
			panic(killErr)
		}
		return 255
	}
	return 0
}

// standInControl acts as a control command to a master.
func standInControl(b behaviour, operation, socket string) int {
	pid, running := standInMasterOf(socket)
	if !running {
		if _, err := fmt.Fprintf(os.Stderr, "Control socket connect(%s): No such file or directory\r\n", socket); err != nil {
			panic(err)
		}
		return 255
	}
	switch operation {
	case "check":
		if _, err := fmt.Fprintf(os.Stderr, "Master running (pid=%d)\r\n", pid); err != nil {
			panic(err)
		}
	case "exit":
		if !b.IgnoreExit {
			if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
				panic(err)
			}
			if err := os.Remove(socket); err != nil { //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
				panic(err)
			}
		}
		if _, err := fmt.Fprint(os.Stderr, "Exit request sent.\r\n"); err != nil {
			panic(err)
		}
	}
	return 0
}

// standInSession acts as a client that runs a remote command through a
// master: it passes its standard input to its standard output.
func standInSession(b behaviour, arguments []string, socket string) int {
	log := argumentAfter(arguments, "-E")
	if _, running := standInMasterOf(socket); !running {
		appendToFile(log, "Host key verification failed.\r\n")
		return 255
	}
	if b.SessionLog != "" {
		appendToFile(log, b.SessionLog)
	}
	if b.SessionHang {
		time.Sleep(time.Minute)
	}
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		panic(err)
	}
	return b.SessionStatus
}

// standInMasterOf returns the process of the master whose control socket
// has the given name, and false when no such master runs.
func standInMasterOf(socket string) (int, bool) {
	data, err := os.ReadFile(socket) //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(string(data))
	// A master that has ended answers no control command, also while it
	// is a zombie.
	if err != nil || syscall.Kill(pid, 0) != nil || processEnded(pid) {
		return 0, false
	}
	return pid, true
}

// argumentAfter returns the argument that follows the given option, or
// the empty string.
func argumentAfter(arguments []string, option string) string {
	if i := slices.Index(arguments, option); i >= 0 && i+1 < len(arguments) {
		return arguments[i+1]
	}
	return ""
}

// appendTo adds data to a file in the directory of the stand-in.
func appendTo(directory *os.Root, name string, data []byte) {
	file, err := openShared(func() (*os.File, error) {
		return directory.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	})
	if err != nil {
		panic(err)
	}
	if _, err := file.Write(data); err != nil {
		panic(err)
	}
	if err := file.Close(); err != nil {
		panic(err)
	}
}

// appendToFile adds text to a log of a client, which the transport names
// relative to the runtime directory of the test.
func appendToFile(name, text string) {
	file, err := openShared(func() (*os.File, error) {
		return os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // The name is an argument that the transport built.
	})
	if err != nil {
		panic(err)
	}
	if _, err := file.WriteString(text); err != nil {
		panic(err)
	}
	if err := file.Close(); err != nil {
		panic(err)
	}
}

// starts returns how the stand-in in the directory was started, in the
// order of its starts.
func starts(t *testing.T, directory string) []record {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(directory), startsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading the records of the stand-in: %v", err)
	}
	var records []record
	for line := range strings.Lines(string(data)) {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decoding a record of the stand-in: %v", err)
		}
		records = append(records, r)
	}
	return records
}

// processGone reports whether the process with the identifier has ended
// within a few seconds. A process that has ended may take a moment to
// leave the process table.
func processGone(pid int) bool {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if processEnded(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processEnded reports whether the process with the identifier has ended:
// no process has the identifier, or the process is a zombie, which its
// parent has not collected yet. A zombie still accepts signals, but it
// runs no more and holds no connection. Its parent may be slow to collect
// it on a loaded machine.
func processEnded(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	switch {
	case err == nil:
	case !errors.Is(err, os.ErrNotExist):
		return false
	case procExists():
		return true
	default:
		return endedByPs(pid)
	}
	// The state follows the name of the program, which stands in
	// brackets and may hold a bracket itself.
	text := string(stat)
	end := strings.LastIndex(text, ") ")
	return end >= 0 && strings.HasPrefix(text[end+2:], "Z")
}

// procExists reports whether the system has the folder /proc.
func procExists() bool {
	_, err := os.Stat("/proc/self/stat")
	return err == nil
}

// endedByPs reports what ps states of the process on a system without
// /proc, such as macOS: no process with the identifier, or a zombie.
func endedByPs(pid int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // The program is ps, and the one value is a process identifier.
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		// ps ends with a failure when no process has the identifier.
		return len(bytes.TrimSpace(out)) == 0
	}
	return err == nil && bytes.HasPrefix(bytes.TrimSpace(out), []byte("Z"))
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

// sharedOpenAttempts limits the opens of a file that several stand-ins
// create and append to at the same moment. On macOS such an open can fail
// with "no such file or directory" while another process creates the
// file (docs/design/assumptions.md, F-1270); a later open finds it.
const sharedOpenAttempts = 5

// openShared opens a file for appending and creates it when it is
// missing, with the opens that F-1270 needs.
func openShared(open func() (*os.File, error)) (*os.File, error) {
	file, err := open()
	for attempt := 1; errors.Is(err, fs.ErrNotExist) && attempt < sharedOpenAttempts; attempt++ {
		file, err = open()
	}
	return file, err
}
