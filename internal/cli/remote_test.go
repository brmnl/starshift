package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/transport"
	"github.com/brmnl/starshift/internal/version"
)

// What the tests of the commands that contact servers share. No test of
// this package starts the OpenSSH client of the machine and none opens a
// connection: the search path of an invocation holds one program, a
// stand-in for the client, which is the test binary under the name of the
// client. Every folder that an invocation uses lies below the temporary
// directory of its test.

const (
	// clientProgram is the name under which the OpenSSH client is looked
	// up.
	clientProgram = "ssh"
	// The files of a stand-in, in its own directory.
	standInBehaviourFile = "behaviour.json"
	standInStartsFile    = "starts.jsonl"
	// clientVersion is the version that a stand-in reports unless a test
	// states another.
	clientVersion = "OpenSSH_9.9p1, OpenSSL 3.0.13 30 Jan 2024\n"
)

// standInBehaviour is what a stand-in for the client does when it is
// started.
type standInBehaviour struct {
	// Version is what the stand-in writes for -V.
	Version string `json:"version"`
	// Hosts states, by its address, what each server does. A server
	// without an entry refuses the connection.
	Hosts map[string]standInHost `json:"hosts"`
}

// standInHost is one server of a stand-in.
type standInHost struct {
	// Keys holds the host keys that the server offers, each as its type
	// and the key in base64, separated by a space.
	Keys []string `json:"keys"`
	// Port is the port of the server, 22 when it is zero. With another
	// port the client looks the keys up under "[address]:port".
	Port int `json:"port"`
	// Log is what the client writes in place of a key, with its messages
	// of a failure.
	Log string `json:"log"`
	// Hang makes the client stay until it is killed.
	Hang bool `json:"hang"`
}

// standInStart is how a stand-in was started.
type standInStart struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
}

// standIn acts as the OpenSSH client. It records how it was started in
// its own directory and then does what the file beside it says. It opens
// no connection: for the fetch of a host key it writes to its log what
// the client writes, and ends as the client ends without a trust source.
func standIn() {
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	working, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	arguments := os.Args[1:]
	started, err := json.Marshal(standInStart{Args: arguments, Env: os.Environ(), Dir: working})
	if err != nil {
		panic(err)
	}
	starts, err := directory.OpenFile(standInStartsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if _, err := starts.Write(append(started, '\n')); err != nil {
		panic(err)
	}
	if err := starts.Close(); err != nil {
		panic(err)
	}
	data, err := directory.ReadFile(standInBehaviourFile)
	if err != nil {
		panic(err)
	}
	var b standInBehaviour
	if err := json.Unmarshal(data, &b); err != nil {
		panic(err)
	}
	if slices.Equal(arguments, []string{"-V"}) {
		if _, err := fmt.Fprint(os.Stderr, b.Version); err != nil {
			panic(err)
		}
		syscall.Exit(0)
	}
	destination := arguments[len(arguments)-1]
	host, known := b.Hosts[destination]
	if host.Hang {
		time.Sleep(time.Minute)
	}
	text := fmt.Sprintf("ssh: connect to host %s port %d: Connection refused\r\n", destination, max(host.Port, 22))
	if known {
		text = host.Log
		if text == "" {
			text = offeredKeyLog(destination, host, arguments)
		}
	}
	log := ""
	if i := slices.Index(arguments, "-E"); i >= 0 {
		log = arguments[i+1]
	}
	// The transport names the log relative to the runtime directory, in
	// which it starts the client.
	file, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0) //nolint:gosec // The name is an argument that the transport built, in the runtime directory of the test.
	if err != nil {
		panic(err)
	}
	if _, err := file.WriteString(text); err != nil {
		panic(err)
	}
	if err := file.Close(); err != nil {
		panic(err)
	}
	// The stand-in is a process of its own. It ends here, without the
	// pause that the race detector adds to the orderly end of a process.
	syscall.Exit(255)
}

// offeredKeyLog returns what a client writes that fetches a host key of
// the key types that its arguments name: the key of the server of one of
// these types, or the statement that the server has none.
func offeredKeyLog(destination string, host standInHost, arguments []string) string {
	port := max(host.Port, 22)
	name := destination
	if port != 22 {
		name = fmt.Sprintf("[%s]:%d", destination, port)
	}
	algorithms, program := "", ""
	for _, argument := range arguments {
		if value, ok := strings.CutPrefix(argument, "HostKeyAlgorithms="); ok {
			algorithms = value
		}
		if value, ok := strings.CutPrefix(argument, "KnownHostsCommand="); ok {
			program = strings.TrimSuffix(value, " %H %t %K")
		}
	}
	start := fmt.Sprintf("debug1: Connecting to %s [%s] port %d.\r\n", destination, destination, port) +
		"debug1: Connection established.\r\n" +
		"debug1: Remote protocol version 2.0, remote software version OpenSSH_10.2\r\n" +
		fmt.Sprintf("debug1: Authenticating to %s:%d as 'deploy'\r\n", destination, port)
	for _, text := range host.Keys {
		keyType, encoded, _ := strings.Cut(text, " ")
		group := keyType
		if keyType == "ssh-rsa" {
			group = "rsa-sha2-512"
		}
		if !slices.Contains(strings.Split(algorithms, ","), group) {
			continue
		}
		key, err := transport.ParseHostKey(keyType, encoded)
		if err != nil {
			panic(err)
		}
		return start +
			"debug1: kex: host key algorithm: " + keyType + "\r\n" +
			"debug1: Server host key: " + keyType + " " + key.Fingerprint() + "\r\n" +
			"debug3: subprocess: KnownHostsCommand-HOSTNAME command \"" + program + " " + name + " " + keyType + " " + encoded + "\" running as operator (flags 0x1a)\r\n" +
			"Could not stat KnownHostsCommand-HOSTNAME " + program + ": No such file or directory\r\n" +
			"debug1: checking without port identifier\r\n" +
			"Host key verification failed.\r\n"
	}
	return start + fmt.Sprintf("Unable to negotiate with %s port %d: no matching host key type found. Their offer: none-of-this-group\r\n", destination, port)
}

// hostKey returns a host key of the type ED25519 for a test. The same
// number gives the same key, and it is the key of no server.
func hostKey(t *testing.T, number byte) transport.HostKey {
	t.Helper()
	return keyOf(t, "ssh-ed25519", bytes.Repeat([]byte{number}, 32))
}

// rsaHostKey returns a host key of the type RSA for a test.
func rsaHostKey(t *testing.T, number byte) transport.HostKey {
	t.Helper()
	return keyOf(t, "ssh-rsa", []byte{1, 0, 1}, append([]byte{0}, bytes.Repeat([]byte{number | 0x80}, 256)...))
}

// keyOf returns the host key of a type with the given fields after the
// name of the type.
func keyOf(t *testing.T, keyType string, fields ...[]byte) transport.HostKey {
	t.Helper()
	var blob []byte
	for _, field := range append([][]byte{[]byte(keyType)}, fields...) {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(field))) //nolint:gosec // The fields of the keys of the tests are short.
		blob = append(blob, field...)
	}
	key, err := transport.ParseHostKey(keyType, base64.StdEncoding.EncodeToString(blob))
	if err != nil {
		t.Fatalf("ParseHostKey: got error %v, want none", err)
	}
	return key
}

// offered returns host keys as a stand-in offers them.
func offered(keys ...transport.HostKey) []string {
	texts := make([]string, 0, len(keys))
	for _, key := range keys {
		texts = append(texts, key.Type()+" "+key.Encoded())
	}
	return texts
}

// knownHostsLine returns the line of a known hosts file that records a
// key under a lookup name, with a comment when one is given.
func knownHostsLine(name string, key transport.HostKey, comment string) string {
	line := name + " " + key.Type() + " " + key.Encoded()
	if comment != "" {
		line += " " + comment
	}
	return line + "\n"
}

// inventoryConfiguration is a valid configuration with the example
// inventory: web1 and web2 in the group web, db1 in the group data, and
// tools. The server web2 has a port of its own. The one environment is
// used without a selection.
const inventoryConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web1:
    host: 192.0.2.11
    user: deploy
    groups: [web]
  web2:
    host: 192.0.2.12
    user: deploy
    port: 2222
    groups: [web]
  db1:
    host: db1.example.com
    user: deploy
    groups: [data]
  tools:
    host: 192.0.2.14
    user: deploy
services:
  web:
    port: 8080
    servers: [web]
`

// oneServerConfiguration is a valid configuration with the one server
// web1.
const oneServerConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web1:
    host: 192.0.2.11
    user: deploy
services:
  web:
    port: 8080
`

// site is the surroundings of the invocations of one test of a command
// that contacts servers: the project, the stand-in for the client, the
// home directory of the account and the folders of the invocation, all
// below the temporary directory of the test.
type site struct {
	t *testing.T
	// project is the project root, which is the current working
	// directory.
	project string
	// client is the directory of the stand-in. Without a stand-in it
	// holds no program.
	client string
	// home is the home directory of the account.
	home string
	// runtime is the value of XDG_RUNTIME_DIR, and temporary that of
	// TMPDIR.
	runtime   string
	temporary string
	// env holds the environment of every invocation.
	env map[string]string
}

// newSite creates a site whose project holds the files and whose stand-in
// knows the servers. It makes the project the current working directory.
// When the test ends, the site must hold no runtime directory.
func newSite(t *testing.T, files map[string]string, hosts map[string]standInHost) *site {
	t.Helper()
	s := &site{t: t, project: enter(t, files), client: t.TempDir(), home: t.TempDir(), temporary: t.TempDir()}
	s.runtime = filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(s.runtime, 0o700); err != nil {
		t.Fatalf("create the runtime folder of the test: got error %v, want none", err)
	}
	s.env = map[string]string{
		"PATH":            s.client,
		"HOME":            s.home,
		"USER":            "operator",
		"LOGNAME":         "operator",
		"XDG_RUNTIME_DIR": s.runtime,
		"TMPDIR":          s.temporary,
	}
	s.behave(standInBehaviour{Version: clientVersion, Hosts: hosts})
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	if err := os.Symlink(binary, filepath.Join(s.client, clientProgram)); err != nil {
		t.Fatalf("place the stand-in: got error %v, want none", err)
	}
	t.Cleanup(func() {
		for _, left := range s.leftovers() {
			t.Errorf("after the test: got %s, want no runtime directory left behind", left)
		}
	})
	return s
}

// behave states what the stand-in does from now on.
func (s *site) behave(b standInBehaviour) {
	s.t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		s.t.Fatalf("encode the behaviour of the stand-in: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(s.client, standInBehaviourFile), data, 0o600); err != nil {
		s.t.Fatalf("write the behaviour of the stand-in: got error %v, want none", err)
	}
}

// withoutClient removes the stand-in, so that the search path holds no
// client.
func (s *site) withoutClient() {
	s.t.Helper()
	if err := os.Remove(filepath.Join(s.client, clientProgram)); err != nil {
		s.t.Fatalf("remove the stand-in: got error %v, want none", err)
	}
}

// leftovers returns the runtime directories that the site holds: the
// entries of the folder of starshift below XDG_RUNTIME_DIR, and the
// entries of the temporary directory.
func (s *site) leftovers() []string {
	s.t.Helper()
	var left []string
	for _, folder := range []string{filepath.Join(s.runtime, "starshift"), s.temporary} {
		entries, err := os.ReadDir(folder)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.t.Fatalf("read %s: got error %v, want none", folder, err)
		}
		for _, entry := range entries {
			left = append(left, filepath.Join(folder, entry.Name()))
		}
	}
	return left
}

// starts returns how the stand-in was started, in the order of its
// starts, without the starts that only read the version.
func (s *site) starts() []standInStart {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.client, standInStartsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.t.Fatalf("read the starts of the stand-in: got error %v, want none", err)
	}
	var starts []standInStart
	for line := range strings.Lines(string(data)) {
		var start standInStart
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			s.t.Fatalf("decode a start of the stand-in: got error %v, want none", err)
		}
		if !slices.Equal(start.Args, []string{"-V"}) {
			starts = append(starts, start)
		}
	}
	return starts
}

// contacted returns the addresses of the servers for which the stand-in
// was started to open a connection, each once, in ascending order.
func (s *site) contacted() []string {
	s.t.Helper()
	var addresses []string
	for _, start := range s.starts() {
		if address := start.Args[len(start.Args)-1]; !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	slices.Sort(addresses)
	return addresses
}

// write writes a file below a folder of the site, with the folders that
// lead to it.
func (s *site) write(folder, name, content string) string {
	s.t.Helper()
	file := filepath.Join(folder, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		s.t.Fatalf("create the folder of %s: got error %v, want none", name, err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		s.t.Fatalf("write %s: got error %v, want none", name, err)
	}
	return file
}

// projectFile returns the content of the file .starshift/known_hosts of
// the project, and false when the file does not exist.
func (s *site) projectFile() (string, bool) {
	s.t.Helper()
	content, err := os.ReadFile(filepath.Join(s.project, ".starshift", "known_hosts"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		s.t.Fatalf("read the project file: got error %v, want none", err)
	}
	return string(content), true
}

// invocation is one run of the command line on a site.
type invocation struct {
	args []string
	// env holds variables besides those of the site.
	env map[string]string
	// terminal states that every standard stream is a terminal, and
	// answers holds what is typed on it.
	terminal bool
	answers  string
	// clock makes the waits of the invocation pass on the clock. Without
	// it a wait returns at once.
	clock bool
}

// run runs one invocation on the site, with a fixed clock and build. The
// home directory of the account is the one of the site.
func (s *site) run(in invocation) result {
	s.t.Helper()
	return s.runTo(in, &bytes.Buffer{})
}

// runTo runs one invocation as run does, with the given standard output.
func (s *site) runTo(in invocation, stdout standardOutput) result {
	s.t.Helper()
	env := maps.Clone(s.env)
	maps.Copy(env, in.env)
	var stderr bytes.Buffer
	start := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	ticks := 0
	inv := Invocation{
		Args:      in.args,
		Getenv:    func(name string) string { return env[name] },
		LookupEnv: lookupIn(env),
		Stdout:    stdout,
		Stderr:    &stderr,
		Now: func() time.Time {
			ticks++
			return start.Add(time.Duration(ticks-1) * 1500 * time.Millisecond)
		},
		AccountHome: s.home,
		Build: version.Build{
			Version:  "1.4.2",
			Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a",
			Time:     time.Date(2026, 12, 28, 17, 2, 33, 0, time.UTC),
			Platform: "linux/arm64",
		},
	}
	if in.terminal {
		inv.Terminals = output.Terminals{Stdin: true, Stdout: true, Stderr: true}
		inv.Stdin = strings.NewReader(in.answers)
	} else {
		// Without a terminal nothing is read: an input that is read fails
		// the test.
		inv.Stdin = unreadInput{t: s.t}
	}
	if !in.clock {
		inv.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	}
	err := Run(context.Background(), inv)
	return result{stdout: stdout.String(), stderr: stderr.String(), class: exit.ClassOf(err), err: err}
}

// unreadInput is a standard input that must not be read.
type unreadInput struct {
	t *testing.T
}

func (u unreadInput) Read([]byte) (int, error) {
	u.t.Errorf("standard input: got a read, want none without a terminal")
	return 0, errors.New("standard input is not read without a terminal")
}

// transcript returns one run on the site as the text of a golden file:
// the command line, the exit class, the two standard streams and the
// project file after the run. The folders of the test are written as
// names, so that the text is the same in every run.
func (s *site) transcript(in invocation, got result) string {
	s.t.Helper()
	text := transcript(s.project, in.args, got)
	if content, exists := s.projectFile(); exists {
		text += "--- .starshift/known_hosts ---\n" + content
	} else {
		text += "--- no .starshift/known_hosts ---\n"
	}
	return strings.NewReplacer(s.home, "<home>", s.client, "<client>", s.runtime, "<runtime>", s.temporary, "<temporary>").Replace(text)
}
