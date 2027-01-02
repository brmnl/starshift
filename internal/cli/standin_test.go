package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/script"
)

// What the stand-in for the client does for a shared connection: it
// opens one, answers the control commands to its master and runs the
// sessions. It opens no connection and starts no shell. The master of a
// stand-in is a process that waits, and its control socket is a file that
// holds the process identifier. A session answers what the behaviour of
// the server states for a fixed script, and records what it received.

const (
	// standInMasterArgument starts the stand-in as the master that a
	// client leaves in the background. The name of the control socket
	// follows it.
	standInMasterArgument = "--stand-in-master"
	// standInMasterLife limits the life of a master of the stand-in, so
	// that a test that fails leaves no process behind for long.
	standInMasterLife = 2 * time.Minute
	// standInSessionsFile holds one record for every session of a
	// stand-in.
	standInSessionsFile = "sessions.jsonl"
	// standInEngineStream ends the remote command of the session that
	// carries the requests to the Docker Engine of a server.
	standInEngineStream = "system dial-stdio"
)

// standInConnection is what a client does that opens the shared
// connection to a server.
type standInConnection struct {
	// Log is what the client writes to its log in place of a connection.
	// With a log, the client ends with the status of a failure and leaves
	// no master.
	Log string `json:"log"`
	// Hang makes the client stay until it is killed, as the field Hang of
	// the server does for the fetch of a host key.
	Hang bool `json:"hang"`
	// Ends makes the connection end at once after it was opened: the
	// client ends without a failure and leaves no master.
	Ends bool `json:"ends"`
}

// standInScript is what a fixed script does in a session.
type standInScript struct {
	// Stdout is what the shell of the script writes to its standard
	// output, and Status its exit status.
	Stdout string `json:"stdout"`
	Status int    `json:"status"`
	// Stderr is what the shell writes to its standard error.
	Stderr string `json:"stderr"`
	// Log is what the client of the session writes to its log in place of
	// a session. With a log, the client ends with the status of a
	// failure, and the shell does not run.
	Log string `json:"log"`
	// Hang makes the session stay until it is killed.
	Hang bool `json:"hang"`
	// Lost makes the connection end while the session runs: the master
	// ends, and the client of the session ends with the status of a
	// failure.
	Lost bool `json:"lost"`
}

// standInSessionRecord is one session of a stand-in: the server, the
// remote command and what the session received on its standard input.
type standInSessionRecord struct {
	Destination string `json:"destination"`
	Command     string `json:"command"`
	Input       string `json:"input"`
}

// standInShared acts as a client of a shared connection, when the
// arguments ask for one: a control command, a client that opens the
// connection, or a session. It returns the exit status, and false for
// the arguments of a client that fetches a host key or prints its
// effective configuration.
func standInShared(directory *os.Root, b standInBehaviour, arguments []string) (int, bool) {
	separator := slices.Index(arguments, "--")
	if separator < 0 || separator+1 >= len(arguments) {
		return 0, false
	}
	destination := arguments[separator+1]
	host := b.Hosts[destination]
	socket := standInArgumentAfter(arguments, "-S")
	switch {
	case slices.Contains(arguments, "-G"):
		// A client that prints its effective configuration opens no
		// connection.
		return 0, false
	case slices.Contains(arguments, "-O"):
		return standInControl(standInArgumentAfter(arguments, "-O"), socket), true
	case slices.Contains(arguments, "ControlMaster=yes"):
		return standInOpen(directory, b, destination, arguments, socket), true
	case socket != "" && separator+2 < len(arguments):
		return standInSession(directory, host, destination, arguments, socket), true
	default:
		return 0, false
	}
}

// standInIdentities returns the lines of the effective configuration of
// a client that state the identities of a server: the identity file that
// the generated file holds for it, and then the lines that the behaviour
// of the server adds.
func standInIdentities(host standInHost, destination string, arguments []string) string {
	content, err := os.ReadFile(standInArgumentAfter(arguments, "-F")) //nolint:gosec // The path is an argument that the transport built: the generated file in the runtime directory of the test.
	if err != nil {
		panic(err)
	}
	output := ""
	_, section, _ := strings.Cut(string(content), "\nHost "+destination+"\n")
	for line := range strings.Lines(section) {
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if file, ok := strings.CutPrefix(line, "IdentityFile "); ok {
			output += "identityfile " + strings.Trim(file, `"`) + "\n"
		}
	}
	return output + host.Effective
}

// standInOpen acts as a client that opens the shared connection to a
// server and leaves a master in the background.
func standInOpen(directory *os.Root, b standInBehaviour, destination string, arguments []string, socket string) int {
	host, known := b.Hosts[destination]
	if host.Connection.Hang {
		hang(directory, destination)
	}
	passed, jumpLog := standInJumps(b, arguments)
	if _, err := fmt.Fprint(os.Stderr, jumpLog); err != nil {
		panic(err)
	}
	text := host.Connection.Log
	switch {
	case !passed:
		text = standInClosedEcho
	case !known:
		text = fmt.Sprintf("ssh: connect to host %s port 22: Connection refused\r\n", destination)
	}
	if text != "" {
		standInAppend(standInArgumentAfter(arguments, "-E"), text)
		return 255
	}
	if host.Connection.Ends {
		return 0
	}
	master := exec.Command(os.Args[0], standInMasterArgument, socket) //nolint:gosec,noctx // The stand-in starts itself as a master that outlives it, as the client does.
	master.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := master.Start(); err != nil {
		panic(err)
	}
	// The client ends when its master answers.
	for range 500 {
		if _, running := standInMasterOf(socket); running {
			return 0
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := master.Process.Kill(); err != nil {
		panic(err)
	}
	return 255
}

// standInMaster is the master of a shared connection of the stand-in: it
// writes its control socket, a file that holds its process identifier,
// and waits until it is ended. While it lives, it holds the lock of a
// file of its own, so that a test finds out without a signal whether a
// master was left behind.
func standInMaster(directory *os.Root, socket string) {
	alive, err := directory.OpenFile(standInAlivePrefix+strconv.Itoa(os.Getpid()), os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if err := syscall.Flock(int(alive.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	if err := os.WriteFile(socket, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil { //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
		panic(err)
	}
	time.Sleep(standInMasterLife)
	syscall.Exit(0)
}

// standInMasterOf returns the process of the master whose control socket
// has the given name, and false when no such master runs.
func standInMasterOf(socket string) (int, bool) {
	data, err := os.ReadFile(socket) //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil || syscall.Kill(pid, 0) != nil {
		return 0, false
	}
	return pid, true
}

// standInEndMaster ends the master of a control socket and removes the
// socket, as a master does that ends.
func standInEndMaster(pid int, socket string) {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		panic(err)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) { //nolint:gosec // The name is an argument that the transport built, relative to the runtime directory of the test.
		panic(err)
	}
}

// standInControl acts as a control command to a master.
func standInControl(operation, socket string) int {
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
		standInEndMaster(pid, socket)
		if _, err := fmt.Fprint(os.Stderr, "Exit request sent.\r\n"); err != nil {
			panic(err)
		}
	}
	return 0
}

// standInSession acts as a client that runs a remote command through a
// master. It records the remote command and what it received on its
// standard input, and answers what the behaviour of the server states.
func standInSession(directory *os.Root, host standInHost, destination string, arguments []string, socket string) int {
	log := standInArgumentAfter(arguments, "-E")
	pid, running := standInMasterOf(socket)
	if !running {
		// Without its master the client would open a connection of its
		// own, which the arguments of a session let fail.
		standInAppend(log, "Host key verification failed.\r\n")
		return 255
	}
	if host.Script.Log != "" {
		standInAppend(log, host.Script.Log)
		return 255
	}
	if strings.HasSuffix(arguments[len(arguments)-1], standInEngineStream) {
		// The server of a stand-in holds no Docker Engine: the session of
		// an engine stream ends as the login shell of a server without the
		// docker program ends it, at once and before it reads its input.
		if _, err := fmt.Fprint(os.Stderr, "env: 'docker': No such file or directory\n"); err != nil {
			panic(err)
		}
		return 127
	}
	// The probe of a session waits for the end of its input after its
	// line, so its text is read first: a session that received it answers
	// before the input ends.
	probe := script.SessionProbe().Text()
	head := make([]byte, len(probe))
	n, _ := io.ReadFull(os.Stdin, head)
	input := head[:n]
	probing := string(input) == probe
	if !probing {
		rest, err := io.ReadAll(os.Stdin)
		if err != nil {
			panic(err)
		}
		input = append(input, rest...)
	}
	command := arguments[len(arguments)-1]
	record, err := json.Marshal(standInSessionRecord{Destination: destination, Command: command, Input: string(input)})
	if err != nil {
		panic(err)
	}
	sessions, err := openShared(func() (*os.File, error) {
		return directory.OpenFile(standInSessionsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	})
	if err != nil {
		panic(err)
	}
	if _, err := sessions.Write(append(record, '\n')); err != nil {
		panic(err)
	}
	if err := sessions.Close(); err != nil {
		panic(err)
	}
	answer := host.Script
	if named, found := host.Scripts[standInScriptName(string(input), command)]; found {
		answer = named
	}
	if answer.Hang {
		hang(directory, destination)
	}
	if answer.Lost {
		standInEndMaster(pid, socket)
		return 255
	}
	if found, reads := standInState(directory, host, string(input)); reads {
		answer = found
	}
	if _, err := fmt.Fprint(os.Stdout, answer.Stdout); err != nil {
		panic(err)
	}
	if _, err := fmt.Fprint(os.Stderr, answer.Stderr); err != nil {
		panic(err)
	}
	if probing {
		// The session stays open until its input ends.
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	return answer.Status
}

// standInScriptName returns the name under which the behaviour of a
// server states the answer of a fixed script: the stable name of the
// script whose text the input begins with, after the word "root" and a
// space for a session whose remote command starts the shell as root. The
// setup script has one name for every set of its steps.
func standInScriptName(input, command string) string {
	name := ""
	title, _, _ := strings.Cut(script.SetupScript(script.AllSetupSteps()).Text(), "\n")
	if first, _, _ := strings.Cut(input, "\n"); first == title {
		name = script.SetupScript(script.AllSetupSteps()).Name()
	}
	for _, known := range script.Scripts() {
		if name == "" && strings.HasPrefix(input, known.Text()) {
			name = known.Name()
		}
	}
	if command == script.RootCommand {
		return "root " + name
	}
	return name
}

// standInState returns what a script that reads the state directory
// answers for the files that the behaviour of the server states, in the
// form in which the script answers. It reports false for the input of
// another script, and for a server whose behaviour states nothing about
// its state directory. The stand-in reads the files that the site wrote
// for the server and nothing of the machine: the scripts themselves, with
// the real shell, are tested in the package script.
func standInState(directory *os.Root, host standInHost, input string) (standInScript, bool) {
	if host.StateFolder == "" && !host.NoStateDirectory && !host.StateLink {
		return standInScript{}, false
	}
	values, listing := strings.CutPrefix(input, script.StateList().Text())
	reading := false
	if !listing {
		values, reading = strings.CutPrefix(input, script.StateRead().Text())
	}
	if _, status := strings.CutPrefix(input, script.LockStatus().Text()); status && (host.NoStateDirectory || host.StateLink) {
		// The script that reads the status of locks tells a state
		// directory that does not exist from one that is refused.
		if host.NoStateDirectory {
			return standInScript{Stdout: "starshift missing\n", Status: 91}, true
		}
		return standInScript{Stdout: "starshift refused root\n", Status: 82}, true
	}
	fields := strings.Split(values, "\x00")
	// The script that lists takes the state directory and the path, and
	// the script that reads a file takes the offset and the length of a
	// piece besides.
	if (!listing && !reading) || (listing && len(fields) != 3) || (reading && len(fields) != 5) || fields[len(fields)-1] != "" {
		return standInScript{}, false
	}
	path := fields[1]
	if host.NoStateDirectory {
		// The scripts that read tell a state directory that does not
		// exist from one that is refused, as the script of the locks does.
		return standInScript{Stdout: "starshift no-root\n", Status: 93}, true
	}
	if host.StateLink {
		return standInScript{Stdout: "starshift refused root\n", Status: 82}, true
	}
	state, err := directory.OpenRoot(host.StateFolder)
	if err != nil {
		panic(err)
	}
	defer func() {
		if err := state.Close(); err != nil {
			panic(err)
		}
	}()
	// The files of the server are the regular files below its folder,
	// and a directory exists where a file lies below it. A path in
	// another form names nothing.
	if !fs.ValidPath(path) || path == "." {
		return standInScript{Stdout: "starshift missing\n", Status: 91}, true
	}
	if reading {
		info, err := state.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return standInScript{Stdout: "starshift missing\n", Status: 91}, true
		}
		// The script prints nothing of a file above the size that is
		// read, and otherwise one piece with the size and the digest of
		// the file.
		if info.Size() > script.MaxFile {
			return standInScript{Stdout: "starshift too-large\n", Status: 92}, true
		}
		offset, offsetErr := strconv.Atoi(fields[2])
		length, lengthErr := strconv.Atoi(fields[3])
		if offsetErr != nil || lengthErr != nil || offset < 0 || length < 1 || length > script.MaxRead {
			return standInScript{Stdout: "starshift malformed\n", Status: 83}, true
		}
		data, err := state.ReadFile(path)
		if err != nil {
			panic(err)
		}
		content := string(data)
		digest := sha256.Sum256(data)
		piece := content[min(offset, len(content)):min(offset+length, len(content))]
		return standInScript{Stdout: fmt.Sprintf("starshift piece %d %x\n%sstarshift end\n", len(content), digest, piece)}, true
	}
	entries, err := fs.ReadDir(state.FS(), path)
	if err != nil || len(entries) == 0 {
		return standInScript{Stdout: "starshift missing\n", Status: 91}, true
	}
	var names []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	listed := ""
	for _, name := range names {
		listed += name + "\x00"
	}
	return standInScript{Stdout: fmt.Sprintf("starshift names %d %d\n", len(names), len(listed)) + listed}, true
}

// standInArgumentAfter returns the argument that follows the given
// option, or the empty string.
func standInArgumentAfter(arguments []string, option string) string {
	if i := slices.Index(arguments, option); i >= 0 && i+1 < len(arguments) {
		return arguments[i+1]
	}
	return ""
}

// standInAppend adds text to a log of a client, which the transport names
// relative to the runtime directory, in which it starts the client.
func standInAppend(name, text string) {
	file, err := openShared(func() (*os.File, error) {
		return os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // The name is an argument that the transport built, in the runtime directory of the test.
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

// sessions returns the sessions of the stand-in of a site, in the order
// in which they received their input.
func (s *site) sessions() []standInSessionRecord {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.client, standInSessionsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.t.Fatalf("read the sessions of the stand-in: got error %v, want none", err)
	}
	var records []standInSessionRecord
	for line := range strings.Lines(string(data)) {
		var record standInSessionRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			s.t.Fatalf("decode a session of the stand-in: got error %v, want none", err)
		}
		records = append(records, record)
	}
	return records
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
