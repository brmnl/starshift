package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/dial"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lookup"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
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
	// standInStatesFolder holds the state directory of each server that
	// has one.
	standInStatesFolder = "states"
	// standInHangingFile is the named pipe through which a stand-in that
	// hangs tells the test that it runs, and standInAlivePrefix begins the
	// name of the file that such a stand-in keeps locked while it lives.
	standInHangingFile = "hanging"
	standInAlivePrefix = "alive."
	// clientVersion is the version that a stand-in reports unless a test
	// states another.
	clientVersion = "OpenSSH_9.9p1, OpenSSL 3.0.13 30 Jan 2024\n"
)

// standInBehaviour is what a stand-in for the client does when it is
// started.
type standInBehaviour struct {
	// Version is what the stand-in writes for -V. With VersionHangs it
	// stays until it is killed instead, as Hang of a server does.
	Version      string `json:"version"`
	VersionHangs bool   `json:"version_hangs"`
	// Hosts states, by its address, what each server does. A server
	// without an entry refuses the connection.
	Hosts map[string]standInHost `json:"hosts"`
	// KnownHosts holds the lines of the effective configuration that
	// state where the client looks known host keys up, for every server.
	// Without it the client states the files that it reads by default:
	// those of the home directory and those of the system.
	KnownHosts string `json:"known_hosts"`
	// SystemKnownHosts names the system-wide known hosts files of the
	// site, which the client states as the files of the system. The site
	// fills it in.
	SystemKnownHosts []string `json:"system_known_hosts"`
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
	// RelayDenied makes the host, as a jump server, refuse to relay a
	// connection.
	RelayDenied bool `json:"relay_denied"`
	// Hang makes the client stay until it is killed. While it stays, it
	// holds the lock of a file of its own, and it tells a test that
	// listens that it has been started.
	Hang bool `json:"hang"`
	// Connection is what a client does that opens the shared connection
	// to the server, Script what a fixed script answers in a session of
	// that connection, and Effective what another configuration file adds
	// to the effective configuration of the client for the server.
	Connection standInConnection `json:"connection"`
	Script     standInScript     `json:"script"`
	Effective  string            `json:"effective"`
	// Scripts holds the answer of a fixed script by its stable name, which
	// takes the place of Script for that script: "server-facts" for the
	// facts of a server, and "root server-setup" for the setup script in a
	// session that starts the shell as root.
	Scripts map[string]standInScript `json:"scripts"`
	// State holds the files of the state directory of the server, by
	// their paths relative to it. With it, a session answers the scripts
	// that read the state directory from these files, in the form in
	// which the scripts answer. NoStateDirectory makes the server one
	// without a state directory, and StateLink one whose state directory
	// is a symbolic link.
	State            map[string]string `json:"-"`
	NoStateDirectory bool              `json:"no_state_directory"`
	StateLink        bool              `json:"state_link"`
	// StateFolder is the folder, below the directory of the stand-in, that
	// holds the files of State, each under its path. The site writes it
	// and fills the field in. The files stay out of the behaviour file,
	// which every start of the stand-in reads: a file at the size limit of
	// the state directory would otherwise make every start decode it,
	// which takes seconds on a loaded machine, beyond the limits that the
	// transport sets for the client.
	StateFolder string `json:"state_folder"`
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
	// A client for a server behind jump servers is started under its plain
	// name, which the shell of the client finds through PATH.
	if !strings.ContainsRune(os.Args[0], filepath.Separator) {
		path, err := exec.LookPath(os.Args[0])
		if err != nil {
			panic(err)
		}
		os.Args[0] = path
	}
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	if len(os.Args) > 1 && os.Args[1] == standInMasterArgument {
		standInMaster(directory, os.Args[2])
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
	starts, err := openShared(func() (*os.File, error) {
		return directory.OpenFile(standInStartsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	})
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
		if b.VersionHangs {
			hang(directory, "version")
		}
		if _, err := fmt.Fprint(os.Stderr, b.Version); err != nil {
			panic(err)
		}
		syscall.Exit(0)
	}
	if status, shared := standInShared(directory, b, arguments); shared {
		syscall.Exit(status)
	}
	destination := arguments[len(arguments)-1]
	host, known := b.Hosts[destination]
	if arguments[0] == "-G" {
		if _, err := fmt.Fprint(os.Stdout, effectiveConfiguration(destination, host, b)+standInIdentities(host, destination, arguments)); err != nil {
			panic(err)
		}
		syscall.Exit(0)
	}
	if host.Hang {
		hang(directory, destination)
	}
	passed, jumpLog := standInJumps(b, arguments)
	if _, err := fmt.Fprint(os.Stderr, jumpLog); err != nil {
		panic(err)
	}
	text := fmt.Sprintf("ssh: connect to host %s port %d: Connection refused\r\n", destination, max(host.Port, 22))
	switch {
	case !passed:
		text = standInClosedEcho
	case known:
		text = host.Log
		if text == "" {
			text = offeredKeyLog(destination, host, arguments)
		}
	case jumpLog != "":
		// The last jump server states that it does not reach the server.
		if _, err := fmt.Fprint(os.Stderr, "channel 0: open failed: connect failed: Connection refused\r\nstdio forwarding failed\r\n"); err != nil {
			panic(err)
		}
		text = "Connection closed by UNKNOWN port 65535\r\n"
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

// hang keeps a stand-in until it is killed. The stand-in holds the lock
// of a file of its own for as long as it lives, so that a test finds out
// without a signal whether the process has ended. Where the test listens
// on the named pipe, the stand-in tells it that it has been started.
func hang(directory *os.Root, destination string) {
	alive, err := directory.OpenFile(standInAlivePrefix+strconv.Itoa(os.Getpid()), os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if err := syscall.Flock(int(alive.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	// Without a pipe no test listens. The open waits for the test.
	if pipe, err := directory.OpenFile(standInHangingFile, os.O_WRONLY, 0); err == nil {
		if _, err := pipe.WriteString(destination + "\n"); err != nil {
			panic(err)
		}
		if err := pipe.Close(); err != nil {
			panic(err)
		}
	}
	time.Sleep(time.Minute)
}

// effectiveConfiguration returns what a client prints that states its
// effective configuration for a server and opens no connection: the
// address, the port and where it looks known host keys up. The home
// directory is the one of the environment of the stand-in, which is the
// home directory of the account of the test, and the files of the system
// are those of the site: the stand-in names no file of the machine.
func effectiveConfiguration(destination string, host standInHost, b standInBehaviour) string {
	knownHosts := b.KnownHosts
	if knownHosts == "" {
		folder := filepath.Join(os.Getenv("HOME"), ".ssh")
		global := noSystemKnownHosts
		if len(b.SystemKnownHosts) > 0 {
			global = strings.Join(b.SystemKnownHosts, " ")
		}
		knownHosts = "globalknownhostsfile " + global + "\n" +
			"userknownhostsfile " + filepath.Join(folder, "known_hosts") + " " + filepath.Join(folder, "known_hosts2") + "\n"
	}
	return fmt.Sprintf("host %s\nhostname %s\nport %d\n", destination, destination, max(host.Port, 22)) + knownHosts
}

// configuredSection returns the lines of the section that the generated
// file of a client holds for a host.
func configuredSection(host string, arguments []string) map[string]string {
	content, err := os.ReadFile(standInArgumentAfter(arguments, "-F")) //nolint:gosec // The path is an argument that the transport built: the generated file in the runtime directory of the test.
	if err != nil {
		panic(err)
	}
	_, section, _ := strings.Cut(string(content), "\nHost "+host+"\n")
	lines := map[string]string{}
	for line := range strings.Lines(section) {
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		key, value, _ := strings.Cut(line, " ")
		lines[key] = value
	}
	return lines
}

// standInClosedEcho is what a client writes whose jump server did not
// relay the connection.
const standInClosedEcho = "kex_exchange_identification: Connection closed by remote host\r\nConnection closed by UNKNOWN port 65535\r\n"

// standInJumps acts as the processes that a client starts for the jump
// servers of its destination. Each jump server is passed only when a
// known hosts file that the generated file names for it holds the key
// that the jump server offers, under the name for its lookup. It returns
// whether every jump server was passed and what the processes write, which
// is nothing for a destination that is reached directly.
func standInJumps(b standInBehaviour, arguments []string) (bool, string) {
	route := configuredSection(arguments[len(arguments)-1], arguments)["ProxyJump"]
	if route == "" {
		return true, ""
	}
	log := ""
	for _, jump := range strings.Split(route, ",") {
		jump = strings.Trim(jump, "[]")
		section := configuredSection(jump, arguments)
		host, known := b.Hosts[jump]
		if !known {
			return false, log + "ssh: connect to host " + jump + " port 22: Connection refused\r\n"
		}
		log += "debug1: Remote protocol version 2.0, remote software version OpenSSH_10.2\r\n" +
			"debug1: Authenticating to " + jump + ":" + strconv.Itoa(max(configuredPort(jump, arguments), 22)) + " as '" + section["User"] + "'\r\n"
		name := section["HostKeyAlias"]
		if name == "" {
			name = jump
			if port := section["Port"]; port != "" && port != "22" {
				name = "[" + jump + "]:" + port
			}
		}
		trusted := false
		for _, file := range strings.Split(section["GlobalKnownHostsFile"], "\" \"") {
			content, err := os.ReadFile(strings.Trim(file, "\""))
			trusted = trusted || err == nil && slices.ContainsFunc(host.Keys, func(key string) bool { return strings.Contains("\n"+string(content), "\n"+name+" "+key) })
		}
		if !trusted {
			return false, log + "No ED25519 host key is known for " + name + " and you have requested strict checking.\r\nHost key verification failed.\r\n"
		}
		log += "Authenticated to " + jump + " (via proxy) using \"publickey\".\r\n"
		if host.RelayDenied {
			return false, log + "channel 0: open failed: administratively prohibited: open failed\r\nstdio forwarding failed\r\n"
		}
	}
	return true, log
}

// configuredPort returns the port that the generated file of a client
// states for its destination, and 0 when it states none. Each server has
// a generated file of its own, so two servers at one address have their
// own ports.
func configuredPort(destination string, arguments []string) int {
	port, err := strconv.Atoi(configuredSection(destination, arguments)["Port"])
	if err != nil {
		return 0
	}
	return port
}

// offeredKeyLog returns what a client writes that fetches a host key of
// the key types that its arguments name: the key of the server of one of
// these types, or the statement that the server has none.
func offeredKeyLog(destination string, host standInHost, arguments []string) string {
	port := max(host.Port, configuredPort(destination, arguments), 22)
	name := destination
	if port != 22 {
		name = fmt.Sprintf("[%s]:%d", destination, port)
	}
	if alias := configuredSection(destination, arguments)["HostKeyAlias"]; alias != "" {
		name = alias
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
	// system is the folder of the system-wide known hosts files of the
	// site, which every invocation is given in place of those of the
	// machine. The folder is empty unless a test writes a file.
	system string
	// env holds the environment of every invocation.
	env map[string]string
}

// newSite creates a site whose project holds the files and whose stand-in
// knows the servers. It makes the project the current working directory.
// When the test ends, the site must hold no runtime directory.
func newSite(t *testing.T, files map[string]string, hosts map[string]standInHost) *site {
	t.Helper()
	// The folder of the client lies directly in the temporary directory of
	// the system, because a message shortens a path of more than 120
	// bytes, which the folders of t.TempDir pass on macOS (F-817). The
	// runtime folders are named with every link resolved, as the stand-in
	// records its working directory (F-1269).
	s := &site{t: t, project: enter(t, files), client: shortTempDir(t), home: t.TempDir(), temporary: resolvedTempDir(t), system: t.TempDir()}
	s.runtime = filepath.Join(resolvedTempDir(t), "run")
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

// shortTempDir returns a new folder directly in the temporary directory
// of the system, which is removed when the test ends.
func shortTempDir(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "starshift-test-")
	if err != nil {
		t.Fatalf("create a temporary folder: got error %v, want none", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Errorf("remove %s: got error %v, want none", directory, err)
		}
	})
	return directory
}

// resolvedTempDir returns a folder of t.TempDir, named with every link
// resolved.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve a temporary folder: got error %v, want none", err)
	}
	return directory
}

// below reports whether a working directory that a stand-in recorded lies
// below the folder. The stand-in records the directory with every link
// resolved, and on macOS the temporary folders of a test lie below a link
// (/var names /private/var; docs/design/assumptions.md, F-1269), so the
// folder is compared in both forms.
func below(t *testing.T, dir, folder string) bool {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatalf("resolve the folder %s: got error %v, want none", folder, err)
	}
	for _, form := range []string{folder, resolved} {
		if strings.HasPrefix(dir, form+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// systemKnownHosts returns the system-wide known hosts files of the site:
// two files of its own folder, named as OpenSSH names those of a machine.
func (s *site) systemKnownHosts() []string {
	return []string{filepath.Join(s.system, "ssh_known_hosts"), filepath.Join(s.system, "ssh_known_hosts2")}
}

// noSystemKnownHosts is what a client states for a list without a known
// hosts file.
const noSystemKnownHosts = "none"

// ownSystemKnownHosts checks the system-wide known hosts files that an
// invocation of a test is given: there are files, and each lies below the
// folder of the site, which is a temporary directory of the test. An
// invocation without them, or with a file elsewhere, could read a file of
// the machine.
func ownSystemKnownHosts(files []string, folder string) error {
	if len(files) == 0 {
		return errors.New("the invocation names no system-wide known hosts file of its own")
	}
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("the folder %q of the system-wide known hosts files is no absolute path", folder)
	}
	for _, file := range files {
		if inside, err := filepath.Rel(folder, file); err != nil || inside == "." || !filepath.IsLocal(inside) {
			return fmt.Errorf("the system-wide known hosts file %q does not lie below the folder %q of the site", file, folder)
		}
	}
	return nil
}

// behave states what the stand-in does from now on. The stand-in names
// the system-wide known hosts files of the site.
func (s *site) behave(b standInBehaviour) {
	s.t.Helper()
	b.SystemKnownHosts = s.systemKnownHosts()
	b.Hosts = s.writeStates(b.Hosts)
	data, err := json.Marshal(b)
	if err != nil {
		s.t.Fatalf("encode the behaviour of the stand-in: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(s.client, standInBehaviourFile), data, 0o600); err != nil {
		s.t.Fatalf("write the behaviour of the stand-in: got error %v, want none", err)
	}
}

// writeStates writes the files of the state directory of each server to
// a folder of its own below the directory of the stand-in, in place of
// earlier ones, and returns the servers with the folders filled in.
func (s *site) writeStates(hosts map[string]standInHost) map[string]standInHost {
	s.t.Helper()
	states := filepath.Join(s.client, standInStatesFolder)
	if err := os.RemoveAll(states); err != nil {
		s.t.Fatalf("remove the state directories of the stand-in: got error %v, want none", err)
	}
	written := make(map[string]standInHost, len(hosts))
	for i, address := range slices.Sorted(maps.Keys(hosts)) {
		host := hosts[address]
		if host.State != nil {
			host.StateFolder = filepath.Join(standInStatesFolder, strconv.Itoa(i))
			if err := os.MkdirAll(filepath.Join(s.client, host.StateFolder), 0o750); err != nil {
				s.t.Fatalf("create the state directory of %s for the stand-in: got error %v, want none", address, err)
			}
			for path, content := range host.State {
				if !filepath.IsLocal(path) {
					s.t.Fatalf("state directory of %s: got the path %q, want a local path", address, path)
				}
				s.write(filepath.Join(s.client, host.StateFolder), path, content)
			}
		}
		written[address] = host
	}
	return written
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

// starts returns how the stand-in was started to open a connection, in
// the order of its starts: without the starts that only read the version
// or print the effective configuration.
func (s *site) starts() []standInStart {
	s.t.Helper()
	var starts []standInStart
	for _, start := range s.allStarts() {
		if start.Args[0] != "-G" {
			starts = append(starts, start)
		}
	}
	return starts
}

// resolutions returns the starts of the stand-in that printed the
// effective configuration of a server, in their order.
func (s *site) resolutions() []standInStart {
	s.t.Helper()
	var starts []standInStart
	for _, start := range s.allStarts() {
		if start.Args[0] == "-G" {
			starts = append(starts, start)
		}
	}
	return starts
}

// allStarts returns how the stand-in was started, in the order of its
// starts, without the starts that only read the version.
func (s *site) allStarts() []standInStart {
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
		// The address follows the end of the options. The remote command of
		// a session follows the address.
		address := start.Args[slices.Index(start.Args, "--")+1]
		if !slices.Contains(addresses, address) {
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

// moment is a moment of an invocation at which a test sends signals.
type moment int

// The moments at which a test sends signals. Each is a point that the
// invocation reaches by itself, so that no test depends on the time that
// a step takes.
const (
	// whenVariableRead: the invocation reads the variable
	// STARSHIFT_KNOWN_HOSTS, after its configuration and before it looks
	// for the client. No server was contacted.
	whenVariableRead moment = iota + 1
	// whenClientHangs: a stand-in that hangs has been started.
	whenClientHangs
	// whenAsked: a question waits for its answer.
	whenAsked
	// whenLockAwaited: the invocation waits for the lock of the project
	// file.
	whenLockAwaited
	// whenResultWritten: the invocation writes to standard output for the
	// first time.
	whenResultWritten
	// whenReady: the channel of the plan is closed.
	whenReady
)

// signalPlan states the signals that a test sends to an invocation and
// the moment at which it sends them, all in a row.
type signalPlan struct {
	at   moment
	send []os.Signal
	// ready is the channel of the moment whenReady.
	ready <-chan struct{}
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
	// input is a standard input that is no terminal and is read, as that
	// of a pipe. Without it nothing may read it.
	input io.Reader
	// clock makes the waits of the invocation pass on the clock. Without
	// it a wait returns at once.
	clock bool
	// signals states the signals that the invocation receives.
	signals *signalPlan
	// stdoutBlocks makes standard output take nothing: the first write to
	// it stays until the run has returned, and nothing is kept.
	stdoutBlocks bool
	// limitReached makes the limit of the orderly stop pass at the moment
	// at which the first write to standard output stays.
	limitReached bool
	// limitHeld makes the limit of --timeout pass at the moment at which a
	// stand-in that hangs has been started, and not on the clock. The
	// limit then ends the step that the test means, however long the
	// steps before it take.
	limitHeld bool
	// queryLimit is the time that a query of the docker program has for
	// its answer. Without it a query has the default.
	queryLimit time.Duration
	// setupLimit is the time that the setup script has on one server, the
	// deadline of the requirement when it is zero.
	setupLimit time.Duration
	// shell is the path of the shell that doctor looks at. Without it the
	// path is the one that the requirements name.
	shell string
	// ingressRepository is the repository from which an ingress is
	// created where the configuration fixes no image: a registry of the
	// test. Without it the repository is that of the image of the
	// project.
	ingressRepository string
	// build takes the place of the build with Buildx, as the frame hook of
	// the same name states. Nil means the build with Buildx.
	build func(ctx context.Context, request buildRequest) (string, error)
	// acme names the ACME test server of the test, from which
	// certificates of the mode auto come. Nil means Let's Encrypt.
	acme *ingress.ACME
	// lookup answers the questions for the addresses of host names of
	// routes. Without it no name has a record: no test asks a name
	// server.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// run runs one invocation on the site, with a fixed clock and build. The
// home directory of the account is the one of the site.
func (s *site) run(in invocation) result {
	s.t.Helper()
	return s.runTo(in, &bytes.Buffer{})
}

// runTo runs one invocation as run does, with the given standard output.
// It returns when the command of the invocation has ended, also where the
// invocation ended at once and did not wait for it.
func (s *site) runTo(in invocation, stdout standardOutput) result {
	s.t.Helper()
	env := maps.Clone(s.env)
	maps.Copy(env, in.env)
	// No invocation of a test is given the files of the machine.
	system := s.systemKnownHosts()
	if err := ownSystemKnownHosts(system, s.system); err != nil {
		s.t.Fatalf("invocation of the test: %v", err)
	}
	stderr := &lockedBuffer{}
	start := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	var clock sync.Mutex
	ticks := 0

	// The signals reach the invocation through its channel, as the main
	// function passes them on. sendSignals sends the signals of the plan,
	// once; inside the invocation it then waits until the frame has taken
	// each of them.
	signals, noted := make(chan os.Signal, 4), make(chan struct{}, 4)
	ended, release := make(chan struct{}), make(chan struct{})
	limit := make(chan time.Time, 1)
	var once sync.Once
	sendSignals := func(wait bool) {
		once.Do(func() {
			for _, signal := range in.signals.send {
				signals <- signal
			}
			for range in.signals.send {
				if wait {
					<-noted
				}
			}
		})
	}
	at := func(m moment) bool { return in.signals != nil && in.signals.at == m }

	out := &watchedOutput{standardOutput: stdout, blocks: in.stdoutBlocks, release: release}
	out.first = func() {
		if at(whenResultWritten) {
			sendSignals(!in.stdoutBlocks)
		}
		if in.limitReached {
			limit <- time.Time{}
		}
	}
	inv := Invocation{
		Args: in.args,
		Getenv: func(name string) string {
			if name == "STARSHIFT_KNOWN_HOSTS" && at(whenVariableRead) {
				sendSignals(true)
			}
			return env[name]
		},
		LookupEnv: lookupIn(env),
		Environ: func() []string {
			var entries []string
			for _, name := range slices.Sorted(maps.Keys(env)) {
				entries = append(entries, name+"="+env[name])
			}
			return entries
		},
		Stdout: out,
		Stderr: stderr,
		Now: func() time.Time {
			clock.Lock()
			defer clock.Unlock()
			ticks++
			return start.Add(time.Duration(ticks-1) * 1500 * time.Millisecond)
		},
		Signals:          signals,
		AccountHome:      s.home,
		SystemKnownHosts: system,
		Build: version.Build{
			Version:  "1.4.2",
			Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a",
			Time:     time.Date(2026, 12, 28, 17, 2, 33, 0, time.UTC),
			Platform: "linux/arm64",
		},
		hooks: frameHooks{
			noted:             func() { noted <- struct{}{} },
			ended:             func() { close(ended) },
			ingressRepository: in.ingressRepository,
			build:             in.build,
			acme:              in.acme,
			lookup:            in.lookup,
		},
		queryLimit: in.queryLimit,
		setupLimit: in.setupLimit,
		shell:      in.shell,
	}
	if in.limitReached {
		inv.hooks.after = func(time.Duration) <-chan time.Time { return limit }
	}
	if inv.hooks.lookup == nil {
		inv.hooks.lookup = func(context.Context, string) ([]netip.Addr, error) { return nil, lookup.ErrNoRecord }
	}
	inv.hooks.connect = func(context.Context, netip.AddrPort) error { return dial.ErrRefused }
	held := make(chan *heldLimit, 1)
	if in.limitHeld {
		if at(whenClientHangs) {
			s.t.Fatalf("invocation of the test: got the limit of --timeout and signals at the start of a stand-in that hangs, want one of them")
		}
		inv.hooks.timeLimit = func(ctx context.Context, duration time.Duration, text string) (context.Context, context.CancelFunc) {
			h, cancel := newHeldLimit(ctx, duration, text)
			select {
			case held <- h:
			default:
				s.t.Errorf("limit of --timeout: got a second context of the work, want one")
			}
			return h, cancel
		}
	}
	switch {
	case at(whenAsked):
		inv.Terminals = output.Terminals{Stdin: true, Stdout: true, Stderr: true}
		inv.Stdin = &heldInput{asked: func() { sendSignals(true) }, release: release}
	case in.terminal:
		inv.Terminals = output.Terminals{Stdin: true, Stdout: true, Stderr: true}
		inv.Stdin = strings.NewReader(in.answers)
	case in.input != nil:
		inv.Stdin = in.input
	default:
		// Without a terminal nothing is read: an input that is read fails
		// the test.
		inv.Stdin = unreadInput{t: s.t}
	}
	if !in.clock {
		inv.Sleep = func(ctx context.Context, _ time.Duration) error {
			if at(whenLockAwaited) {
				sendSignals(true)
			}
			return ctx.Err()
		}
	}
	var listening sync.WaitGroup
	stopListening := func() {}
	switch {
	case at(whenClientHangs):
		pipe := s.listen()
		stopListening = func() { _ = pipe.Close() }
		listening.Go(func() {
			// A stand-in that hangs writes one line. A pipe that the test
			// closed gives none.
			if n, _ := pipe.Read(make([]byte, 1)); n == 1 {
				sendSignals(false)
			}
		})
	case at(whenReady):
		listening.Go(func() {
			select {
			case <-in.signals.ready:
				sendSignals(false)
			case <-ended:
			}
		})
	case in.limitHeld:
		pipe := s.listen()
		stopListening = func() { _ = pipe.Close() }
		listening.Go(func() {
			if n, _ := pipe.Read(make([]byte, 1)); n != 1 {
				return
			}
			// The context of the limit exists before a stand-in starts.
			select {
			case h := <-held:
				h.reach()
			case <-ended:
			}
		})
	}

	err := Run(context.Background(), inv)
	got := result{stdout: stdout.String(), stderr: stderr.String(), class: exit.ClassOf(err), err: err}
	// What the invocation left waiting is let go, and the command of an
	// invocation that ended at once is waited for, so that nothing of the
	// run works on the files of the test after it.
	close(release)
	<-ended
	stopListening()
	listening.Wait()
	s.noStandInLeft()
	return got
}

// listen creates the named pipe on which a stand-in that hangs reports
// its start, and opens it. The pipe is opened for reading and writing, so
// that the open does not wait for a stand-in.
func (s *site) listen() *os.File {
	s.t.Helper()
	name := filepath.Join(s.client, standInHangingFile)
	if err := syscall.Mkfifo(name, 0o600); err != nil && !errors.Is(err, fs.ErrExist) {
		s.t.Fatalf("create the named pipe of the stand-in: got error %v, want none", err)
	}
	pipe, err := os.OpenFile(name, os.O_RDWR, 0) //nolint:gosec // The pipe lies in a temporary directory of the test.
	if err != nil {
		s.t.Fatalf("open the named pipe of the stand-in: got error %v, want none", err)
	}
	return pipe
}

// noStandInLeft fails the test when a stand-in that hung still runs. Such
// a stand-in holds the lock of its file while it lives, so the lock is
// free when the process has ended: no signal is sent to find out.
func (s *site) noStandInLeft() {
	s.t.Helper()
	names, err := filepath.Glob(filepath.Join(s.client, standInAlivePrefix+"*"))
	if err != nil {
		s.t.Fatalf("list the files of the stand-ins: got error %v, want none", err)
	}
	for _, name := range names {
		file, err := os.Open(name) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil {
			s.t.Fatalf("open the file of a stand-in: got error %v, want none", err)
		}
		// The lock is waited for: a process that was killed gives it up
		// when the system has ended it. Only a process that was left
		// running holds it for long. The lock is tried without a wait in
		// this goroutine, so that no other goroutine uses the file while
		// it is closed.
		if err := lockedWithin(file, 30*time.Second); errors.Is(err, syscall.EWOULDBLOCK) {
			s.t.Errorf("after the run: got the stand-in of %s still running, want no process left behind", filepath.Base(name))
		} else if err != nil {
			s.t.Errorf("lock of the file of a stand-in: got error %v, want the lock", err)
		}
		if err := file.Close(); err != nil {
			s.t.Errorf("close the file of a stand-in: got error %v, want none", err)
		}
		if err := os.Remove(name); err != nil {
			s.t.Errorf("remove the file of a stand-in: got error %v, want none", err)
		}
	}
}

// lockedWithin takes the exclusive lock of a file, and tries again until
// it is free or the time has passed. It returns syscall.EWOULDBLOCK when
// another process still holds the lock at the end.
func lockedWithin(file *os.File, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// heldLimit is the context of the work of an invocation whose limit of
// --timeout passes when the test says so, and not on the clock. It ends
// as the context of stop.WithTimeout ends at the limit: Err returns
// context.DeadlineExceeded, the cause is the reason of the stop, and the
// contexts below it end with both. Deadline returns the moment at which
// the limit passes on the clock, as for the context of the limit.
type heldLimit struct {
	// value, err and cause are those of a context that the reason of the
	// stop cancels. The values of heldLimit are its values, so that
	// context.Cause finds the reason through them.
	value  func(key any) any
	err    func() error
	cause  func() error
	cancel context.CancelCauseFunc
	reason *stop.EndError
	// deadline is the moment at which the limit passes on the clock.
	deadline time.Time
	// done is closed when that context has ended. It is a channel of its
	// own, so that a context below heldLimit takes its error from
	// heldLimit and not from that context.
	done chan struct{}

	mu      sync.Mutex
	reached bool
}

// newHeldLimit returns a heldLimit for the limit of --timeout and the
// text of its value, and the function that releases it.
func newHeldLimit(parent context.Context, limit time.Duration, text string) (*heldLimit, context.CancelFunc) {
	inner, cancel := context.WithCancelCause(parent)
	h := &heldLimit{
		value:    inner.Value,
		err:      inner.Err,
		cause:    func() error { return context.Cause(inner) },
		cancel:   cancel,
		reason:   &stop.EndError{Limit: limit, LimitText: text},
		deadline: time.Now().Add(limit),
		done:     make(chan struct{}),
	}
	go func() {
		<-inner.Done()
		close(h.done)
	}()
	return h, func() {
		cancel(nil)
		<-h.done
	}
}

// reach makes the limit pass, unless the context has ended already.
func (h *heldLimit) reach() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err() != nil {
		return
	}
	h.cancel(h.reason)
	h.reached = errors.Is(h.cause(), h.reason)
}

func (h *heldLimit) Deadline() (time.Time, bool) {
	return h.deadline, true
}

func (h *heldLimit) Done() <-chan struct{} {
	return h.done
}

func (h *heldLimit) Err() error {
	select {
	case <-h.done:
	default:
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reached {
		return context.DeadlineExceeded
	}
	return h.err()
}

func (h *heldLimit) Value(key any) any {
	return h.value(key)
}

// lockedBuffer is a standard stream that keeps what was written to it.
// The frame of an invocation and its command write to standard error
// from two goroutines.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// watchedOutput is a standard output that tells a test about its first
// write. With blocks it takes nothing: the first write stays until the
// test lets it go, and nothing is kept, as with a pipe that nobody reads.
type watchedOutput struct {
	standardOutput
	first   func()
	blocks  bool
	release <-chan struct{}
	once    sync.Once
}

func (w *watchedOutput) Write(p []byte) (int, error) {
	w.once.Do(w.first)
	if w.blocks {
		<-w.release
		return len(p), nil
	}
	return w.standardOutput.Write(p)
}

// heldInput is the standard input of a terminal on which nothing is
// typed: a read tells the test that a question waits for its answer, and
// stays until the test lets it go. It then gives the end of the input.
type heldInput struct {
	asked   func()
	release <-chan struct{}
	once    sync.Once
}

func (h *heldInput) Read([]byte) (int, error) {
	h.once.Do(h.asked)
	<-h.release
	return 0, io.EOF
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
	return strings.NewReplacer(s.home, "<home>", s.client, "<client>", s.runtime, "<runtime>", s.temporary, "<temporary>", s.system, "<system>").Replace(text)
}
