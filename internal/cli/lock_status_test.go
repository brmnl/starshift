package cli

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// The tests of this file run the command lock status with the stand-in
// for the client. A stand-in opens no connection and starts no shell: a
// session answers what the fixed script that reads the status of locks
// writes for the state of the case, in the form that the script states.
// The script itself, with the real shell and a real lock session, is
// tested in the packages script and lock.

// The operation that holds the locks of the cases, and another one.
const (
	holdingOperation = "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"
	otherOperation   = "9b8c7d6e5d6e7f8091a2b3c4d5e6f708"
)

// foundFile is what the fixed script found of one file of a lock. The
// zero value is a file that does not exist.
type foundFile struct {
	exists     bool
	unreadable bool
	content    string
}

// fileWith returns a file that the script read.
func fileWith(content string) foundFile {
	return foundFile{exists: true, content: content}
}

// unreadableFile returns a file that exists and that the script could
// not read as a regular file.
func unreadableFile() foundFile {
	return foundFile{exists: true, unreadable: true}
}

// foundLock is what the fixed script found of one lock.
type foundLock struct {
	held                  bool
	holder, evict, freeze foundFile
}

// locksFound returns the answer of the fixed script that reads the status
// of locks for the lock of the project and environment and the
// server-wide lock of a server.
func locksFound(project, serverWide foundLock) standInScript {
	line, contents := "starshift status", ""
	for _, lock := range []foundLock{project, serverWide} {
		if lock.held {
			line += " held"
		} else {
			line += " free"
		}
		for _, file := range []foundFile{lock.holder, lock.evict, lock.freeze} {
			switch {
			case !file.exists:
				line += " -"
			case file.unreadable:
				line += " x"
			default:
				line += " " + strconv.Itoa(len(file.content))
				contents += file.content
			}
		}
	}
	return standInScript{Stdout: line + "\n" + contents}
}

// freeLocks is the answer for a server that was set up and on which no
// operation ever ran.
func freeLocks() standInScript {
	return locksFound(foundLock{}, foundLock{})
}

// holderFile returns the holder file of a deployment of the operation
// that holds the locks of the cases.
func holderFile() foundFile {
	return fileWith(holdingOperation + "\nkind=deploy\nrelease=20261229-143015-3f9a1c2b\noperator=ana@laptop\naccount=deploy\n" +
		"started=2026-12-29T14:30:20Z\ntool_version=1.4.2\n")
}

// freezeFile returns a freeze file with the reason.
func freezeFile(reason string) foundFile {
	return fileWith(`{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "` + reason + `"}` + "\n")
}

// lockCase is one invocation of lock status, on a site of its own.
type lockCase struct {
	name string
	// configuration is the configuration file, inventoryConfiguration
	// when it is empty.
	configuration string
	hosts         map[string]standInHost
	// prepare changes the site before the invocation runs.
	prepare func(t *testing.T, s *site)
	in      invocation
	// wantClass is the exit class, and wantCode the code of the first
	// error of the run, empty for a run without an error.
	wantClass exit.Class
	wantCode  exit.Code
	// wantContacted holds the addresses of the servers that were
	// contacted.
	wantContacted []string
	// wantOutcomes holds the outcome of every server in the document of a
	// run with JSON output, in the order of the inventory.
	wantOutcomes []string
	wantStdout   []string
	wantStderr   []string
}

// run runs the case, with text output and with JSON output, and compares
// the transcript of each run with its golden file. It returns the site of
// the run with text output.
func (c lockCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			configuration := c.configuration
			if configuration == "" {
				configuration = inventoryConfiguration
			}
			s := newSite(t, map[string]string{"starshift.yaml": configuration}, c.hosts)
			if c.prepare != nil {
				c.prepare(t, s)
			}
			in := c.in
			in.env = isolated()
			if form == outputJSON {
				in.args = slices.Concat(in.args, []string{"--output", "json"})
			}
			got := s.run(in)
			golden.check(t, c.name+"_"+form+".golden", s.transcript(in, got))

			if got.class != c.wantClass || codeOf(got.err) != string(c.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), c.wantClass, c.wantCode, got.stderr)
			}
			if contacted := s.contacted(); !slices.Equal(contacted, c.wantContacted) {
				t.Errorf("servers contacted: got %q, want %q", contacted, c.wantContacted)
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
			// The command changes nothing on the operator machine either:
			// the project holds its configuration file and nothing else.
			if entries, err := os.ReadDir(s.project); err != nil || len(entries) != 1 {
				t.Errorf("project after the run: got %d entries and error %v, want the configuration file alone", len(entries), err)
			}
			s.checkSessions(t)
			for _, want := range c.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if form == outputText {
				for _, want := range c.wantStdout {
					if !strings.Contains(got.stdout, want) {
						t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
					}
				}
				return
			}
			if c.wantOutcomes == nil {
				// The command ended before it could construct its document.
				return
			}
			doc := decode(t, got.stdout)
			if doc["schema"] != string(schemaLockStatus) || doc["command"] != commandLockStatus || doc["project"] != "myapp" || doc["environment"] != "default" {
				t.Errorf("document: got the schema %v, the command %v, the project %v and the environment %v, want those of the run", doc["schema"], doc["command"], doc["project"], doc["environment"])
			}
			var outcomes []string
			servers, _ := doc["servers"].([]any)
			for _, server := range servers {
				entry, _ := server.(map[string]any)
				outcome, _ := entry["outcome"].(string)
				outcomes = append(outcomes, outcome)
				// A server has its two locks exactly when it was read.
				if read := outcome == "succeeded"; (entry["lock"] != nil) != read || (entry["server_wide_lock"] != nil) != read {
					t.Errorf("server %v with the outcome %s: got the locks %v and %v, want both exactly for a server that was read", entry["name"], outcome, entry["lock"], entry["server_wide_lock"])
				}
			}
			if !slices.Equal(outcomes, c.wantOutcomes) {
				t.Errorf("outcomes of the servers in the document: got %q, want %q", outcomes, c.wantOutcomes)
			}
			if doc["exit_class"] != float64(c.wantClass) {
				t.Errorf("exit class of the document: got %v, want %d", doc["exit_class"], c.wantClass)
			}
			wantOutcome := map[exit.Class]string{exit.Success: "succeeded", exit.Failed: "failed", exit.Interrupted: "interrupted", exit.Terminated: "interrupted"}[c.wantClass]
			if doc["outcome"] != wantOutcome {
				t.Errorf("outcome of the document: got %v, want %s", doc["outcome"], wantOutcome)
			}
		})
	}
}

// checkSessions fails the test unless every session of the site ran the
// one constant remote command and received the fixed script that reads
// the status of locks, followed by its values and by nothing else: the
// state directory, the wait for a step lock, and the files of the lock of
// the project myapp and the environment default and of the server-wide
// lock. No value is part of a command line.
func (s *site) checkSessions(t *testing.T) {
	t.Helper()
	values := strings.Join([]string{
		"/var/lib/starshift", "5", "2",
		"locks/myapp/default/lock", "locks/myapp/default/step.lock",
		"projects/myapp/default/holder", "projects/myapp/default/evict", "projects/myapp/default/freeze",
		"locks/server.lock", "locks/server.step.lock", "server.holder", "server.evict", "freeze",
	}, "\x00") + "\x00"
	for _, session := range s.sessions() {
		if session.Command != script.RemoteCommand {
			t.Errorf("remote command of a session of %s: got %q, want the constant %q", session.Destination, session.Command, script.RemoteCommand)
		}
		if want := script.LockStatus().Text() + values; session.Input != want {
			t.Errorf("standard input of a session of %s: got %d bytes that end with %q, want the text of the fixed script lock-status and its values, %q", session.Destination, len(session.Input), strings.TrimPrefix(session.Input, script.LockStatus().Text()), values)
		}
	}
	for _, start := range s.starts() {
		separator := slices.Index(start.Args, "--")
		if separator < 0 || !strings.HasPrefix(start.Dir, s.runtime) {
			t.Errorf("start of the client: got %q in %s, want -- before the address and the runtime directory as the working directory", start.Args, start.Dir)
			continue
		}
		// What follows the address is the remote command of a session.
		if rest := start.Args[separator+2:]; len(rest) > 1 || (len(rest) == 1 && rest[0] != script.RemoteCommand) {
			t.Errorf("start of the client: got %q after the address, want nothing or the constant remote command", rest)
		}
	}
}

// Case STA-016-1: without an operation and without a freeze every lock is
// free. The further cases show a held lock with its holder, a stale
// holder, a freeze, the server-wide lock, a requested eviction and a
// record of a holder that cannot be read.
//
// Spec: STA-016
// Spec: CLI-023
func TestLockStatus_States(t *testing.T) {
	golden := goldenFolder(t, "lock-status")
	one := func(found standInScript) map[string]standInHost {
		return map[string]standInHost{addressWeb1: {Script: found}}
	}
	web1 := []string{"lock", "status", "--servers", "web1"}
	tests := []lockCase{
		{
			name: "free", hosts: one(freeLocks()),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"web1:\n  lock of myapp, environment default: free\n  server-wide lock: free\n", "Locks read on 1 of 1 selected server.\n"},
		},
		{
			// A lock that was held before and released: its holder file is
			// empty.
			name: "free_after_a_release", hosts: one(locksFound(foundLock{holder: fileWith("")}, foundLock{holder: fileWith("")})),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"web1:\n  lock of myapp, environment default: free\n  server-wide lock: free\nLocks read"},
		},
		{
			// Case STA-016-2: the holder with its operation identifier, its
			// operator and its start time.
			name: "held", hosts: one(locksFound(foundLock{held: true, holder: holderFile()}, foundLock{holder: fileWith("")})),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout: []string{
				"  lock of myapp, environment default: held\n" +
					"    holder: operation " + holdingOperation + ", command deploy, release 20261229-143015-3f9a1c2b, operator ana@laptop, account deploy, since 2026-12-29T14:30:20Z\n",
				"  server-wide lock: free\n",
			},
		},
		{
			// Case STA-016-3: the lock is free, and the recorded holder is
			// shown as stale.
			name: "stale_holder", hosts: one(locksFound(foundLock{holder: holderFile()}, foundLock{})),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout: []string{
				"  lock of myapp, environment default: free\n" +
					"    stale holder: operation " + holdingOperation + ", command deploy, release 20261229-143015-3f9a1c2b, operator ana@laptop, account deploy, since 2026-12-29T14:30:20Z\n" +
					"      the lock is free: the operation was killed, or the server was restarted\n",
			},
		},
		{
			name: "frozen", hosts: one(locksFound(
				foundLock{freeze: freezeFile("database migration window")},
				foundLock{freeze: fileWith("not a freeze file")},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout: []string{
				"  lock of myapp, environment default: free\n    freeze: set by ana@laptop, account deploy, at 2026-12-29T09:00:00Z: database migration window\n",
				"  server-wide lock: free\n    freeze: set; its record cannot be read, and it counts as set\n",
			},
		},
		{
			// A freeze stops nothing that runs: a lock can be held and
			// frozen.
			name: "held_and_frozen", hosts: one(locksFound(
				foundLock{held: true, holder: holderFile(), freeze: freezeFile("no deployments before the release")},
				foundLock{},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"  lock of myapp, environment default: held\n    holder: operation ", "    freeze: set by ana@laptop, account deploy, at 2026-12-29T09:00:00Z: no deployments before the release\n"},
		},
		{
			// Case STA-016-4: during a change of the ingress the operation
			// holds the server-wide lock as well.
			name: "server_wide_lock", hosts: one(locksFound(
				foundLock{held: true, holder: holderFile()},
				foundLock{held: true, holder: holderFile()},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"  server-wide lock: held\n    holder: operation " + holdingOperation + ", command deploy, "},
		},
		{
			// The server-wide lock of an operation of another project.
			name: "server_wide_lock_of_another_project", hosts: one(locksFound(
				foundLock{},
				foundLock{held: true, holder: fileWith(otherOperation + "\nkind=ingress upgrade\noperator=ben@laptop\naccount=ops\nstarted=2026-12-29T16:00:00Z\n")},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout: []string{
				"  lock of myapp, environment default: free\n",
				"  server-wide lock: held\n    holder: operation " + otherOperation + ", command ingress upgrade, operator ben@laptop, account ops, since 2026-12-29T16:00:00Z\n",
			},
		},
		{
			// Case STA-016-6: the eviction is shown while the holder has not
			// ended. An eviction file that names another operation is not.
			name: "eviction_requested", hosts: one(locksFound(
				foundLock{
					held: true, holder: holderFile(),
					evict: fileWith(`{"format": 1, "operation": "` + holdingOperation + `", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`),
				},
				foundLock{
					held: true, holder: holderFile(),
					evict: fileWith(`{"format": 1, "operation": "` + otherOperation + `", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`),
				},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"    eviction: requested by ben@laptop, account ops, at 2026-12-29T15:00:00Z\n  server-wide lock: held\n"},
		},
		{
			// A record that cannot be parsed says nothing about the lock:
			// the state comes from the lock itself.
			name: "holder_file_that_cannot_be_parsed", hosts: one(locksFound(
				foundLock{held: true, holder: fileWith("deploy of ana\n")},
				foundLock{holder: unreadableFile()},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout: []string{
				"  lock of myapp, environment default: held\n    holder: unknown; the record of the holder cannot be read\n",
				"  server-wide lock: free\n    record of the holder: cannot be read; the next operation that takes the lock writes it new\n",
			},
		},
		{
			// What a file of a server holds reaches the terminal without
			// its control characters.
			name: "control_characters_in_the_files_of_a_server", hosts: one(locksFound(
				foundLock{held: true, holder: fileWith(holdingOperation + "\nkind=dep\x1b[31mloy\noperator=ana\ronline\n"), freeze: freezeFile(`first\u001b[2Jsecond\nthird`)},
				foundLock{},
			)),
			in:            invocation{args: web1},
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded"},
			wantStdout:    []string{"command dep?[31mloy, operator ana?online, account unknown, since unknown\n", ": first?[2Jsecond?third\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Case STA-016-5: a server that cannot be read is reported with its
// error, the others are shown, and the exit class is 1. A server is
// reported as not read for every reason: it cannot be reached, it accepts
// no identity, it has no state directory, its locks cannot be read, or
// this version cannot authenticate to it.
//
// Spec: STA-016
// Spec: HST-042
// Spec: CLI-029
func TestLockStatus_ServersThatAreNotRead(t *testing.T) {
	golden := goldenFolder(t, "lock-status")
	held := locksFound(foundLock{held: true, holder: holderFile()}, foundLock{})
	withJump := strings.Replace(inventoryConfiguration, "    host: 192.0.2.14\n    user: deploy\n", "    host: 192.0.2.14\n    user: deploy\n    jump: ops@bastion.example.com\n", 1)
	withSecret := strings.Replace(inventoryConfiguration, "    host: 192.0.2.14\n    user: deploy\n", "    host: 192.0.2.14\n    user: deploy\n    identity:\n      secret: deploy_key\n", 1)
	withSecret = strings.Replace(withSecret, "services:", "secrets:\n  deploy_key:\n    environment: DEPLOY_KEY\nservices:", 1)
	tests := []lockCase{
		{
			// web2 accepts no identity, and no route leads to db1. Neither
			// failure is tried again, and neither stops the other servers.
			name: "one_server_refuses_the_identity_and_one_cannot_be_reached",
			hosts: map[string]standInHost{
				addressWeb1: {Script: held},
				addressWeb2: {Port: 2222, Connection: standInConnection{Log: "deploy@192.0.2.12: Permission denied (publickey).\r\n"}},
				addressDB1: {Connection: standInConnection{
					Log: "debug1: Connecting to db1.example.com [198.51.100.20] port 22.\r\nssh: connect to host db1.example.com port 22: Network is unreachable\r\n",
				}},
				addressTools: {Script: freeLocks()},
			},
			in:            invocation{args: []string{"lock", "status"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHAuthentication,
			wantContacted: []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantOutcomes:  []string{"succeeded", "failed", "failed", "succeeded"},
			wantStdout: []string{
				"web1:\n  lock of myapp, environment default: held\n",
				"web2: not read (ssh.authentication)\ndb1: not read (ssh.unreachable)\ntools:\n  lock of myapp, environment default: free\n",
				"Locks read on 2 of 4 selected servers.\n",
			},
			wantStderr: []string{
				"Error: the authentication on the server web2 failed (ssh.authentication)\n  Scope:     server web2\n",
				"Error: the server db1 cannot be reached (ssh.unreachable)\n  Scope:     server db1\n",
			},
		},
		{
			// A server that refuses the connection is tried again three
			// times, and then reported.
			name: "server_that_refuses_the_connection",
			hosts: map[string]standInHost{
				addressWeb1: {Script: held},
				addressWeb2: {Port: 2222, Connection: standInConnection{Log: "ssh: connect to host 192.0.2.12 port 2222: Connection refused\r\n"}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHRefused,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes:  []string{"succeeded", "failed"},
			wantStdout:    []string{"web2: not read (ssh.refused)\nLocks read on 1 of 2 selected servers.\n"},
			wantStderr: []string{
				"Server web2, hop web2: attempt 3 failed (ssh.refused: connection refused); it is made again.\n",
				"4 attempts were made; no connection was opened and no server was changed",
			},
		},
		{
			// A server that was never set up holds no lock and is told
			// apart from a server whose locks are free.
			name: "state_directory_that_does_not_exist",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "starshift missing\n", Status: 91}},
				addressWeb2: {Port: 2222, Script: freeLocks()},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateDirectoryMissing,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes:  []string{"failed", "succeeded"},
			wantStdout:    []string{"web1: not read (state.directory_missing)\nweb2:\n  lock of myapp, environment default: free\n"},
			wantStderr: []string{
				"Error: the server web1 has no state directory (state.directory_missing)\n",
				"the directory /var/lib/starshift does not exist on the server",
				"starshift server setup --servers web1\n",
			},
		},
		{
			name: "state_directory_that_is_a_link",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "starshift refused root\n", Status: 82}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateDirectoryUnusable,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"the state directory /var/lib/starshift is a symbolic link or no directory"},
		},
		{
			name: "lock_file_that_is_a_link",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "starshift refused file 2\n", Status: 82}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateDirectoryUnusable,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"the lock file locks/server.lock of the state directory"},
		},
		{
			// An operation takes or gives up the lock for longer than the
			// read waits: the lock is not tried.
			name: "lock_that_is_being_taken",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "starshift step-lock-busy 1\n", Status: 81}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.LockStatusBusy,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"the step lock locks/myapp/default/step.lock was not obtained within 5s"},
		},
		{
			// An answer that is not the answer of the script is never read
			// as the state of a lock.
			name: "answer_that_is_not_understood",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "bash: flock: command not found\nstarshift status free - - - free - - -\n", Status: 127}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateReadFailed,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStdout:    []string{"web1: not read (state.read_failed)\nLocks read on 0 of 1 selected server.\n"},
			wantStderr:    []string{"fixed script lock-status failed (shell, exit status 127)"},
		},
		{
			// The connection ends while the script runs. The script only
			// reads, so nothing was changed.
			name: "connection_that_ends_during_the_read",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Lost: true}},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHConnectionLost,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"Error: the connection to the server web1 ended (ssh.connection_lost)\n", "nothing was changed on the server by this invocation"},
		},
		{
			// No trust source holds the key of the jump server, so the
			// server is not reached. The others are read.
			name: "server_behind_a_jump_server_without_trust", configuration: withJump,
			hosts: map[string]standInHost{
				addressWeb1:    {Script: freeLocks()},
				addressTools:   {Script: freeLocks()},
				addressBastion: {Keys: offered(hostKey(t, 3))},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1,tools"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHHostKeyUnknown,
			wantContacted: []string{addressWeb1, addressTools},
			wantOutcomes:  []string{"succeeded", "failed"},
			wantStderr:    []string{"the jump server bastion.example.com of the server tools, hop 1 of 2"},
		},
		{
			// An identity from a secret is not supported yet: such a server
			// is not contacted, and the others are read.
			name: "server_with_an_identity_from_a_secret", configuration: withSecret,
			hosts: map[string]standInHost{
				addressWeb1: {Script: freeLocks()},
			},
			in:            invocation{args: []string{"lock", "status", "--servers", "web1,tools"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHIdentitySecretUnsupported,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"succeeded", "not_started"},
			wantStdout:    []string{"tools: not started (ssh.identity_secret_unsupported)\n"},
			wantStderr:    []string{"the key servers.tools.identity.secret names the secret \"deploy_key\""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// The identity of a server comes from its entry in the inventory. A
// server without the key identity may use the SSH agent of the operator:
// the client that opens its connection receives the variable of the
// agent, and no other client does. A server with an identity file is
// offered that file alone: its client does not receive the agent. An
// identity file that does not exist ends the command before any server is
// contacted, with exit class 3.
//
// Spec: HST-013
// Spec: HST-019
// Spec: HST-020
func TestLockStatus_Identity(t *testing.T) {
	withIdentity := func(file string) string {
		return strings.Replace(inventoryConfiguration, "    host: 192.0.2.12\n    user: deploy\n", "    host: 192.0.2.12\n    user: deploy\n    identity:\n      file: "+file+"\n", 1)
	}
	hosts := map[string]standInHost{
		addressWeb1: {Script: freeLocks()},
		addressWeb2: {Port: 2222, Script: freeLocks()},
	}
	// agentOf returns, for each start of the client that opens a shared
	// connection, the value of the variable of the agent by the address.
	agentOf := func(t *testing.T, s *site) map[string]string {
		t.Helper()
		agents := map[string]string{}
		for _, start := range s.starts() {
			address := start.Args[slices.Index(start.Args, "--")+1]
			value := ""
			for _, variable := range start.Env {
				if agent, found := strings.CutPrefix(variable, "SSH_AUTH_SOCK="); found {
					value = agent
				}
			}
			if slices.Contains(start.Args, "ControlMaster=yes") {
				agents[address] = value
				continue
			}
			if value != "" {
				t.Errorf("environment of a client that opens no connection: got the agent %q for %q, want none", value, start.Args)
			}
		}
		return agents
	}

	t.Run("agent_only_without_the_key_identity", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": withIdentity("~/keys/web2")}, hosts)
		s.write(s.home, "keys/web2", "the key file is read by the client only\n")
		// The socket names no agent: no test uses the agent of the account,
		// and the stand-in opens no socket.
		socket := s.home + "/agent.socket"
		env := isolated()
		env["SSH_AUTH_SOCK"] = socket
		got := s.run(invocation{args: []string{"lock", "status", "--servers", "web"}, env: env})
		if got.class != exit.Success {
			t.Fatalf("run: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		agents := agentOf(t, s)
		if len(agents) != 2 || agents[addressWeb1] != socket || agents[addressWeb2] != "" {
			t.Errorf("agent of the clients that open a connection: got %q, want the agent for web1, which has no identity, and none for web2, which has an identity file", agents)
		}
		s.checkSessions(t)
	})

	t.Run("identity_file_that_does_not_exist", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": withIdentity("~/keys/missing")}, hosts)
		for _, form := range []string{outputText, outputJSON} {
			got := s.run(invocation{args: []string{"lock", "status", "--output", form}, env: isolated()})
			if got.class != exit.InvalidConfiguration || codeOf(got.err) != string(exit.ConfigInvalid) {
				t.Errorf("run with %s output: got the exit class %d and the code %q, want 3 and config.invalid", form, got.class, codeOf(got.err))
			}
			for _, want := range []string{"the identity file of the server web2 does not exist", "servers.web2.identity.file"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error with %s output: got %q, want it to contain %q", form, got.stderr, want)
				}
			}
		}
		if contacted := s.contacted(); len(contacted) != 0 {
			t.Errorf("servers contacted: got %q, want none before the identity of every server was checked", contacted)
		}
	})

	t.Run("identity_file_that_is_a_directory", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": withIdentity("~/keys")}, hosts)
		s.write(s.home, "keys/web2", "")
		got := s.run(invocation{args: []string{"lock", "status", "--servers", "web"}, env: isolated()})
		if got.class != exit.Failed || codeOf(got.err) != string(exit.SSHIdentityUnusable) {
			t.Errorf("run: got the exit class %d and the code %q, want 1 and ssh.identity_unusable", got.class, codeOf(got.err))
		}
		if want := "web1:\n  lock of myapp, environment default: free\n  server-wide lock: free\nweb2: not started (ssh.identity_unusable)\n"; !strings.Contains(got.stdout, want) {
			t.Errorf("standard output: got %q, want it to contain %q", got.stdout, want)
		}
		if contacted := s.contacted(); !slices.Equal(contacted, []string{addressWeb1}) {
			t.Errorf("servers contacted: got %q, want web1 alone", contacted)
		}
	})
}

// The debug log names the fixed script by its stable name and the SHA-256
// digest of its text.
//
// Spec: HST-036
func TestLockStatus_DebugLogNamesTheScript(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Script: freeLocks()}})
	want := "Fixed script lock-status, SHA-256 " + script.LockStatus().Digest() + ".\n"
	for _, tt := range []struct {
		option string
		named  bool
	}{{"-vv", true}, {"-v", false}, {"--quiet", false}} {
		got := s.run(invocation{args: []string{"lock", "status", tt.option}, env: isolated()})
		if got.class != exit.Success {
			t.Fatalf("run with %s: got the exit class %d, want 0\nstandard error: %s", tt.option, got.class, got.stderr)
		}
		if named := strings.Contains(got.stderr, want); named != tt.named {
			t.Errorf("standard error with %s: got %q, want the line %q in it: %t", tt.option, got.stderr, want, tt.named)
		}
	}
}

// The connections are opened within the limit of --connect-parallel, and
// every server is read and reported once, in the order of the inventory,
// whatever the order in which the connections were opened.
//
// Spec: HST-039
// Spec: HST-042
func TestLockStatus_ManyServers(t *testing.T) {
	const count = 12
	var configuration strings.Builder
	configuration.WriteString("version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\nservers:\n")
	hosts := map[string]standInHost{}
	var want strings.Builder
	for i := range count {
		name, address := "node"+strconv.Itoa(i+1), "192.0.2."+strconv.Itoa(i+101)
		configuration.WriteString("  " + name + ":\n    host: " + address + "\n    user: deploy\n")
		hosts[address] = standInHost{Script: freeLocks()}
		want.WriteString(name + ":\n  lock of myapp, environment default: free\n  server-wide lock: free\n")
	}
	configuration.WriteString("services:\n  web:\n    port: 8080\n    servers: [node1]\n")
	want.WriteString("Locks read on 12 of 12 selected servers.\n")
	for _, parallel := range []string{"1", "3", "64"} {
		t.Run("connect_parallel_"+parallel, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": configuration.String()}, hosts)
			got := s.run(invocation{args: []string{"lock", "status", "--connect-parallel", parallel}, env: isolated()})
			if got.class != exit.Success || got.stdout != want.String() {
				t.Errorf("run: got the exit class %d and the standard output %q, want 0 and %q\nstandard error: %s", got.class, got.stdout, want.String(), got.stderr)
			}
			if sessions := s.sessions(); len(sessions) != count {
				t.Errorf("sessions: got %d, want one for each of the %d servers", len(sessions), count)
			}
			s.checkSessions(t)
		})
	}
}

// The first signal begins the orderly end of lock status: no further
// server is started, a server that was not started has the result
// not_started, the work in progress is ended, the connections are closed,
// the runtime directory is removed, and the result so far is reported.
// The exit class is that of the signal. The limit of --timeout ends the
// command in the same way, with exit class 1.
//
// Case HST-042-3, for lock status.
//
// Spec: CLI-032
// Spec: CLI-009
// Spec: HST-042
func TestSignal_OrderlyEndOfLockStatus(t *testing.T) {
	golden := goldenFolder(t, "lock-status")
	// web2 does not answer while its connection is opened.
	connecting := map[string]standInHost{
		addressWeb1:  {Script: freeLocks()},
		addressWeb2:  {Port: 2222, Connection: standInConnection{Hang: true}},
		addressDB1:   {Script: freeLocks()},
		addressTools: {Script: freeLocks()},
	}
	// web1 does not answer while its locks are read.
	reading := map[string]standInHost{
		addressWeb1: {Script: standInScript{Hang: true}},
	}
	tests := []lockCase{
		{
			// With one connection at a time, the servers after web2 are not
			// started. The connection to web1 is open, and its locks are
			// not read any more.
			name: "signal_while_a_connection_is_opened", hosts: connecting,
			in: invocation{
				args:    []string{"lock", "status", "--connect-parallel", "1"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass:     exit.Interrupted,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes:  []string{"failed", "failed", "not_started", "not_started"},
			wantStdout:    []string{"web1: not read (interrupted.signal)\nweb2: not read (interrupted.signal)\ndb1: not started (interrupted.signal)\ntools: not started (interrupted.signal)\nLocks read on 0 of 4 selected servers.\n"},
			wantStderr: []string{
				signalLine("SIGINT"),
				"the signal SIGINT was received while the connection to the server web2 was being established",
				"the work on the servers web1 and web2 was ended, and no work was started on the servers db1 and tools",
			},
		},
		{
			name: "sigterm_while_a_connection_is_opened", hosts: connecting,
			in: invocation{
				args:    []string{"lock", "status", "--servers", "web2"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGTERM}},
			},
			wantClass:     exit.Terminated,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb2},
			wantOutcomes:  []string{"failed"},
			wantStdout:    []string{"web2: not read (interrupted.signal)\nLocks read on 0 of 1 selected server.\n"},
			wantStderr:    []string{signalLine("SIGTERM")},
		},
		{
			// The connections are open, and the script of web1 runs: the
			// session is ended, and the connections are closed.
			name: "signal_while_the_locks_are_read", hosts: reading,
			in: invocation{
				args:    []string{"lock", "status", "--servers", "web1"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass:     exit.Interrupted,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"the signal SIGINT was received while the locks of the server web1 were being read"},
		},
		{
			name: "signal_before_a_server_is_contacted", hosts: connecting,
			in: invocation{
				args:    []string{"lock", "status"},
				signals: &signalPlan{at: whenVariableRead, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass: exit.Interrupted,
			wantCode:  exit.InterruptedSignal,
		},
		{
			name: "limit_of_the_invocation", hosts: connecting,
			in:            invocation{args: []string{"lock", "status", "--servers", "web2", "--timeout", "1s"}, clock: true, limitHeld: true},
			wantClass:     exit.Failed,
			wantCode:      exit.TimeoutInvocation,
			wantContacted: []string{addressWeb2},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{"the time limit of the invocation was reached: --timeout 1s"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// A second signal ends lock status at once, with the exit class of the
// first: the clients are ended, and nothing is left on the operator
// machine.
//
// Spec: CLI-033
func TestSignal_SecondSignalEndsLockStatusAtOnce(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
		addressWeb1: {Connection: standInConnection{Hang: true}},
	})
	got := s.run(invocation{
		args:    []string{"lock", "status"},
		env:     isolated(),
		signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT, syscall.SIGTERM}},
		// The orderly stop cannot end before the second signal: it stays
		// at its result until the run has returned.
		stdoutBlocks: true,
	})
	if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
		t.Errorf("run: got the exit class %d and the code %q, want 130 and interrupted.signal", got.class, codeOf(got.err))
	}
	// The line of the second signal shows which of the two ended the run.
	if want := "Reading the locks of the project myapp, environment default, on 1 server: web1.\n" + signalLine("SIGINT") + "SIGTERM received again: ending at once; the command changes no server; next: run the command again\n"; got.stderr != want {
		t.Errorf("standard error:\n got %q\nwant %q", got.stderr, want)
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}
}
