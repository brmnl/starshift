//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// The tests of this file run the commands server check and server setup
// against test servers on which Docker Engine is installed and nothing
// was set up: no state directory exists. Every invocation uses the
// isolated profile, the key that was generated for its test server and
// folders of its test.

// serverProject returns the configuration of a project with the one
// server web1, reached as the account.
func serverProject(server *testserver.Server, registry, account string) string {
	return "version: 1\nproject: shop\nregistry:\n  server: " + registry + "\nimage: shop/app\nservers:\n  web1:\n    host: " + server.Address +
		"\n    user: " + account + "\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile +
		"\nservices:\n  web:\n    command: [/usr/bin/sleep, \"600\"]\n    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n"
}

// findListener is the start of a shell text that runs in a test server. It
// sets processes to the processes of the SSH server and listener to the one
// that listens, which started first and so has the lowest identifier. A
// listing of /proc is in the order of the text, where 1000 comes before 999,
// and before OpenSSH 9.8 the processes of a connection have the name of the
// listener.
const findListener = `listener=; processes=(); for p in /proc/[0-9]*; do read -r n <"$p/comm" 2>/dev/null || continue; p=${p#/proc/}; ` +
	`case $n in sshd|sshd-session|sshd-auth) processes+=("$p"); if [[ $n == sshd && ( -z $listener || $p -lt $listener ) ]]; then listener=$p; fi ;; esac; done; `

// hostKeyOf returns the host key of a test server.
func hostKeyOf(t *testing.T, server *testserver.Server) transport.HostKey {
	t.Helper()
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	return key
}

// nothingLeftOf checks, when the test has ended, that no object of the
// named test servers and registries is left on the machine.
func nothingLeftOf(t *testing.T, names func() []string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, name := range names() {
			filter := "name=^" + name + "$"
			for kind, arguments := range map[string][]string{
				"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
				"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
			} {
				found, err := dockerList(ctx, arguments...)
				if err != nil || found != "" {
					t.Errorf("%s of %s after the test: got %q and error %v, want none left", kind, name, found, err)
				}
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %s is left", strings.Join(names(), ", "))
		}
	})
}

// itemsOf returns the result of every finding of the one server of a
// document of server check or server setup, by its identifier.
func itemsOf(t *testing.T, stdout string) (server map[string]any, results map[string]string) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("document: got error %v, want one JSON document\n%s", err, stdout)
	}
	server = serverOf(t, doc)
	return server, findingsOf(t, server)
}

// serverFiles returns the files of a test server outside the data of its
// engine, each with its time of change, its size, its mode and its owner,
// so that a test finds what a command wrote on the server.
func serverFiles(ctx context.Context, t *testing.T, server *testserver.Server) map[string]string {
	t.Helper()
	found := map[string]string{}
	listed := server.Exec(ctx, t, "bash", "-c",
		`find /etc /home /root /opt /srv /usr/local /var/lib/starshift /var/lib/sudo /var/log /run/sudo /tmp -xdev -printf '%p\t%T@ %s %m %u %g\n' 2>/dev/null || :`)
	for line := range strings.SplitSeq(listed, "\n") {
		if path, rest, ok := strings.Cut(line, "\t"); ok {
			found[path] = rest
		}
	}
	if len(found) == 0 {
		t.Fatalf("files of the test server: got none, want the files of its system")
	}
	return found
}

// changedFiles returns the paths that were added, removed or changed
// between two results of serverFiles, in ascending order.
func changedFiles(before, after map[string]string) []string {
	var changed []string
	for path, state := range after {
		if was, existed := before[path]; !existed || was != state {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	return changed
}

// prettyName returns the name that the system of a test server states. An
// update of the base image changes the one of Ubuntu.
func prettyName(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	return strings.TrimSpace(server.Exec(ctx, t, "bash", "-c", `. /etc/os-release && printf '%s\n' "$PRETTY_NAME"`))
}

// server check and server setup against a test server whose account is
// not root: Docker Engine 29.10.2 on Debian 13, the account in the group
// of the Docker socket, no state directory, a rule of sudo that asks the
// account for a password which it does not have, and the data directory
// of the engine on a file system of 512 MiB.
//
// server check reports every item of the requirement once, and records
// the engine identity: the server is not ready, because its state
// directory is missing, it is outside Tier 1 by its control group driver
// and by AppArmor, and less than 2 GiB is free for the data of Docker.
// server setup prints the script of steps 6 and 7 and changes nothing.
// With --apply it changes nothing either, because the account is not root
// and sudo needs a password, permits it nothing or is not installed: the
// server is not started, and the message tells the causes apart. The
// printed script, run as root by an administrator, prepares the server,
// after which server check finds it ready and server setup finds no step
// pending. A state directory that others may write, and one with another
// group, are refused by server check with what was found and what is
// needed, and server setup provides step 6 for them. A server that
// permits nine sessions is reported with a warning.
//
// Spec: HST-015, HST-024, HST-029, HST-030, HST-043, HST-044, HST-045, HST-046, HST-047, HST-048, HST-049, HST-034, HST-037, HST-039, STA-002, STA-003, CLI-023
func TestIntegrationServerCheckAndSetup(t *testing.T) {
	ctx := context.Background()
	var names []string
	nothingLeftOf(t, func() []string { return names })
	server := testserver.Start(ctx, t, testserver.EngineNewest, testserver.RootWithPassword(), testserver.DataDirectory(512))
	names = append(names, server.Name())
	validators := schemaValidators(t)

	files := map[string]string{
		"starshift.yaml":         serverProject(server, "registry.example.com", server.Account),
		".starshift/known_hosts": knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), hostKeyOf(t, server), "web1"),
	}
	s := newSite(t, files, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	run := func(t *testing.T, wantClass exit.Class, wantCode exit.Code, args ...string) result {
		t.Helper()
		got := s.run(invocation{args: args, clock: true})
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("starshift %s: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s",
				strings.Join(args, " "), got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		return got
	}
	absent := func(t *testing.T, path string) {
		t.Helper()
		if found := strings.TrimSpace(server.Exec(ctx, t, "bash", "-c", `[[ -e $1 || -L $1 ]] && echo present || echo absent`, "bash", path)); found != "absent" {
			t.Errorf("%s on the server: got %s, want it absent", path, found)
		}
	}
	// The system and the end of the package version of each distribution.
	system, packaged := "Debian GNU/Linux 13 (trixie) (distribution \"debian\", version \"13\")", "debian.13~trixie"
	switch server.Distribution {
	case testserver.Ubuntu2404:
		system, packaged = prettyName(ctx, t, server)+" (distribution \"ubuntu\", version \"24.04\")", "ubuntu.24.04~noble"
	case testserver.Ubuntu2604:
		system, packaged = prettyName(ctx, t, server)+" (distribution \"ubuntu\", version \"26.04\")", "ubuntu.26.04~resolute"
	case testserver.Debian13:
	}
	lateScript := script.SetupScript(script.NewSetupSteps(script.SetupDirectory, script.SetupVersion)).Text()

	t.Run("check_of_a_server_that_is_not_set_up", func(t *testing.T) {
		got := run(t, exit.ProblemsFound, exit.FindingsBlocking, "server", "check")
		t.Logf("$ starshift server check\nexit class: %d\n--- standard output ---\n%s--- standard error ---\n%s", got.class, got.stdout, got.stderr)
		for _, want := range []string{
			"web1 (" + server.Account + "@" + server.Address + ", port " + strconv.Itoa(server.Port) + ", SSH profile isolated)\n",
			"    pass     ssh.sessions\n        observed:     the server permitted 10 of 10 sessions on one connection\n",
			"    pass     platform.os\n        observed:     Linux, " + system + ", a distribution of Tier 1\n",
			"    pass     docker.engine\n        observed:     Docker Engine " + server.EngineVersion + " answers for the account; access to the engine as the account deploy is equivalent to root on the server\n",
			"    pass     docker.mode\n        observed:     Docker Engine, not in rootless mode\n",
			"    pass     docker.package\n        observed:     docker-ce 5:" + server.EngineVersion + "-1~" + packaged + ", the package of the repository of Docker; a package source names the repository of Docker (download.docker.com)\n",
			"    fail     state.directory\n        observed:     the state directory /var/lib/starshift does not exist on web1\n",
			// The data directory of the engine lies on a file system of
			// 512 MiB (case HST-044-17).
			" free on the file system of /var/lib/docker, the data directory of Docker: less than 2.0 GiB is free on web1\n",
			"flock accepts -E, sync takes an operand, stat and df answer in the form of the fixed scripts",
			"  not ready: 1 blocking finding, 4 warnings\n",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: want it to contain %q", want)
			}
		}
		if !strings.Contains(got.stderr, "Recorded the engine identity") {
			t.Errorf("standard error: got %q, want the notice of the recorded engine identity", got.stderr)
		}
		engines, err := os.ReadFile(filepath.Join(s.project, ".starshift", "engines"))
		identity := strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.ID}}"))
		if err != nil || !strings.Contains(string(engines), "default web1 "+identity+"\n") {
			t.Errorf("record of the engine identities: got %q and error %v, want the identity %s of web1", engines, err, identity)
		}
		absent(t, state.Dir)

		asJSON := run(t, exit.ProblemsFound, exit.FindingsBlocking, "server", "check", "--output", "json")
		checkDocument(t, validators, asJSON)
		entry, results := itemsOf(t, asJSON.stdout)
		want := map[string]string{
			"ssh.connection": "pass", "ssh.root_account": "pass", "ssh.host_key": "pass", "ssh.authentication": "pass", "ssh.sessions": "pass", "ssh.output": "pass",
			"platform.os": "pass", "platform.architecture": "pass", "platform.kernel": "pass", "platform.tools": "pass", "platform.resources": "warn",
			"docker.engine": "pass", "docker.local": "pass", "docker.insecure_registry": "pass", "docker.version": "pass", "docker.mode": "pass", "docker.userns": "pass",
			// The test server is outside Tier 1: its engine uses the cgroupfs
			// driver, AppArmor is not active, and it runs no systemd.
			"docker.cgroup": "warn", "docker.security": "warn", "docker.swarm": "pass", "docker.identity": "pass", "docker.package": "pass",
			"docker.storage_driver": "pass", "docker.logging_driver": "pass", "docker.live_restore": "pass", "docker.firewall_backend": "pass",
			"docker.start_at_boot": "warn", "docker.warnings": "pass", "state.directory": "fail",
		}
		for id, result := range want {
			if results[id] != result {
				t.Errorf("finding %s: got %q, want %q", id, results[id], result)
			}
		}
		if len(results) != len(want) || entry["ready"] != false {
			t.Errorf("document: got %d findings and ready %v, want the %d items of the requirement and a server that is not ready", len(results), entry["ready"], len(want))
		}
	})

	t.Run("setup_prints_the_script_and_changes_nothing", func(t *testing.T) {
		got := run(t, exit.ProblemsFound, exit.SetupStepsPending, "server", "setup")
		if got.stdout != lateScript {
			t.Errorf("standard output: got %d bytes, want the script of steps 6 and 7, %d bytes\n%s", len(got.stdout), len(lateScript), firstLines(got.stdout, 12))
		}
		if !strings.Contains(got.stderr, "steps 6 and 7 pending") {
			t.Errorf("standard error: got %q, want the pending steps", got.stderr)
		}
		absent(t, state.Dir)
		asJSON := run(t, exit.ProblemsFound, exit.SetupStepsPending, "server", "setup", "--output", "json")
		checkDocument(t, validators, asJSON)
		if entry, _ := itemsOf(t, asJSON.stdout); entry["script"] != lateScript || entry["applied"] != false {
			t.Errorf("document: got a server with applied %v, want the script of steps 6 and 7 and a script that did not run", entry["applied"])
		}
	})

	// Cases HST-048-5 and HST-048-18: an account that is not root and that
	// sudo does not let become root without a password. The rule of the
	// account asks for a password, then no rule names the account, then
	// sudo is not installed. Nothing of the server changes but the record
	// that sudo keeps of a refusal (F-967).
	t.Run("apply_without_root_changes_nothing", func(t *testing.T) {
		refused := func(t *testing.T, wants ...string) {
			t.Helper()
			before := serverFiles(ctx, t, server)
			got := run(t, exit.Refused, exit.SetupRootUnavailable, "server", "setup", "--apply", "--yes")
			t.Logf("$ starshift server setup --apply --yes\nexit class: %d\n--- standard output ---\n%s--- standard error ---\n%s", got.class, firstLines(got.stdout, 3), got.stderr)
			for _, want := range append(wants, "the setup script cannot run as root on the server web1", "the account is not root", "starshift never asks for, accepts, stores or sends a password") {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got %q, want it to contain %q", got.stderr, want)
				}
			}
			if !strings.Contains(got.stdout, "): not started (setup.root_unavailable)\n") {
				t.Errorf("standard output: got %q, want the server not started", firstLines(got.stdout, 3))
			}
			absent(t, state.Dir)
			for _, path := range changedFiles(before, serverFiles(ctx, t, server)) {
				if !strings.HasPrefix(path, "/run/sudo") {
					t.Errorf("file %s of the server: got a change, want none outside the record that sudo keeps of a refusal", path)
				}
			}
		}
		t.Run("sudo_needs_a_password", func(t *testing.T) {
			refused(t, "a password is needed: sudo -n runs nothing where it would have to ask for one", `standard error began with "sudo: a password is required?"`)
		})
		t.Run("no_rule_of_sudo_names_the_account", func(t *testing.T) {
			server.Exec(ctx, t, "rm", "--", "/etc/sudoers.d/"+server.Account)
			refused(t, "a password is needed", "it gives the same answer to an account that none of its rules permits", `standard error began with "sudo: a password is required?"`)
		})
		t.Run("sudo_is_not_installed", func(t *testing.T) {
			server.Exec(ctx, t, "mv", "--", "/usr/bin/sudo", "/usr/bin/sudo.absent")
			refused(t, "sudo is not installed on the server, or the search path of the account does not hold it", "the status 127", "sudo: command not found")
			server.Exec(ctx, t, "mv", "--", "/usr/bin/sudo.absent", "/usr/bin/sudo")
		})
	})

	t.Run("the_printed_script_run_by_an_administrator", func(t *testing.T) {
		// The saved script on the standard input of sh, as root.
		stdout, stderr := server.ExecInput(ctx, t, lateScript, "sh", "-s")
		t.Logf("# sh -s < setup.sh\n%s%s", stdout, stderr)
		if !strings.Contains(stdout, "done: every step of this script is complete") {
			t.Errorf("output of the script: got %q, want its last line", stdout)
		}
		if rights := strings.TrimSpace(server.Exec(ctx, t, "stat", "-c", "%U %G %a", "--", state.Dir, state.Dir+"/locks")); rights != "root docker 2770\nroot docker 2770" {
			t.Errorf("rights of the state directory and of its lock files: got %q, want root, docker and 2770 for both", rights)
		}
		got := run(t, exit.Success, "", "server", "check")
		if !strings.Contains(got.stdout, "    pass     state.directory\n") || !strings.Contains(got.stdout, "  ready: 0 blocking findings, 4 warnings\nReady: 1 of 1 selected server.\n") {
			t.Errorf("server check after the script: got %q, want the state directory passed and a ready server", got.stdout)
		}
		if want := "; it and its directory of the lock files have the owner root, the group of the Docker socket, docker ("; !strings.Contains(got.stdout, want) || !strings.Contains(got.stdout, "), and the mode 2770; the account may use both\n") {
			t.Errorf("server check after the script: got %q, want the item of the state directory to state the rights that it found", got.stdout)
		}
		run(t, exit.ProblemsFound, exit.FindingsBlocking, "server", "check", "--strict")
		pending := run(t, exit.Success, "", "server", "setup")
		if pending.stdout != "" || !strings.Contains(pending.stderr, "no step is pending") {
			t.Errorf("server setup after the script: got the output %q and %q, want no script and no pending step", pending.stdout, pending.stderr)
		}
		// With nothing pending, --apply changes nothing and needs no root.
		again := run(t, exit.Success, "", "server", "setup", "--apply", "--yes")
		if !strings.Contains(again.stdout, "nothing needs to change") {
			t.Errorf("server setup --apply with nothing pending: got %q, want the statement that nothing needs to change", again.stdout)
		}
		if log := server.Exec(ctx, t, "bash", "-c", `cat -- "$1" 2>/dev/null || :`, "bash", state.Dir+"/"+state.AuditFile); log != "" {
			t.Errorf("audit log: got %q, want no entry of a command that changed nothing", log)
		}
	})

	// Cases HST-029-4, HST-030-3 and HST-044-19: the same server is reached
	// through its own SSH service as the jump server and through a further
	// one inside it, which listens on a loopback address alone. The keys of
	// both hops are recorded, and server check works through the route.
	t.Run("the_server_behind_a_jump_server", func(t *testing.T) {
		inner := server.StartSSHService(ctx, t, "127.0.0.2", 2401)
		innerType, innerKey, _ := strings.Cut(inner.HostKey, " ")
		key, err := transport.ParseHostKey(innerType, innerKey)
		if err != nil {
			t.Fatalf("host key of the inner SSH service: got error %v, want a key", err)
		}
		jump := server.Account + "@" + net.JoinHostPort(server.Address, strconv.Itoa(server.Port))
		configuration := strings.Replace(serverProject(server, "registry.example.com", server.Account),
			"    host: "+server.Address+"\n    user: "+server.Account+"\n    port: "+strconv.Itoa(server.Port)+"\n",
			"    host: "+inner.Address+"\n    user: "+server.Account+"\n    port: "+strconv.Itoa(inner.Port)+"\n    jump: "+jump+"\n", 1)
		behind := newSite(t, map[string]string{"starshift.yaml": configuration}, nil)
		behind.env["PATH"] = os.Getenv("PATH")
		behind.env["STARSHIFT_SSH_PROFILE"] = "isolated"

		got := behind.run(invocation{args: []string{"server", "trust", "--fingerprint", hostKeyOf(t, server).Fingerprint() + "," + key.Fingerprint()}, clock: true}) //nolint:contextcheck // An invocation begins with a context of its own.
		recorded, _ := behind.projectFile()
		lookup := "[" + server.Address + "]:" + strconv.Itoa(server.Port)
		identifier := routeName(server.Address) + "_" + strconv.Itoa(server.Port) + "__127.0.0.2_2401"
		if want := knownHostsLine(lookup, hostKeyOf(t, server), "web1") + knownHostsLine(identifier, key, "web1"); got.class != exit.Success || recorded != want {
			t.Fatalf("server trust: got the exit class %d and the project file %q, want 0 and %q\nstandard error: %s", got.class, recorded, want, got.stderr)
		}
		got = behind.run(invocation{args: []string{"server", "check"}, clock: true}) //nolint:contextcheck // An invocation begins with a context of its own.
		if want := "connected through the jump server " + server.Address + ", port " + strconv.Itoa(server.Port) + " as the account " + server.Account; got.class != exit.Success || !strings.Contains(got.stdout, want) {
			t.Errorf("server check: got the exit class %d and %q, want 0 and %q\nstandard error: %s", got.class, got.stdout, want, got.stderr)
		}
	})

	// Cases HST-044-2, HST-044-15, HST-045-8 and STA-002-3: a state
	// directory whose owner, group or mode differs from STA-003 is refused,
	// also where the account can use it, and the item shows what was found
	// and what is needed. server setup provides step 6 alone and states
	// what it found; the printed script, run by an administrator, corrects
	// the rights and touches nothing below the two directories.
	t.Run("a_state_directory_with_other_rights", func(t *testing.T) {
		stepSix := script.SetupScript(script.NewSetupSteps(script.SetupDirectory)).Text()
		rights := func() string {
			return strings.TrimSpace(server.Exec(ctx, t, "stat", "-c", "%U %G %a", "--", state.Dir, state.Dir+"/locks", state.Dir+"/"+state.VersionFile))
		}
		tests := []struct {
			name string
			// change is a program with its arguments that changes the rights.
			change []string
			// found is what the item and the command state of the rights,
			// access what the item states beside it, and was what step 6
			// prints of the rights that it found.
			found  []string
			access string
			was    string
		}{
			{
				name: "others_may_write_it", change: []string{"chmod", "2777", state.Dir},
				found: []string{"its mode is 2777, not 2770"}, was: "They were: root docker 2777",
			},
			{
				// Five digits take the bit that passes the group on as well.
				name: "the_mode_0755", change: []string{"chmod", "00755", state.Dir},
				found: []string{"its mode is 755, not 2770"}, access: "the account may not read, write and search it; ", was: "They were: root docker 755",
			},
			{
				name: "another_group", change: []string{"chgrp", server.Account, state.Dir, state.Dir + "/locks"},
				found: []string{"its group is deploy (", "), not the group of the Docker socket, docker (", "the directory of its lock files: its group is deploy ("}, was: "They were: root deploy 2770",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				server.Exec(ctx, t, tt.change...)
				changed := rights()
				got := run(t, exit.ProblemsFound, exit.FindingsBlocking, "server", "check")
				for _, want := range append(tt.found, tt.access, "    fail     state.directory\n", "needed are the owner root, the group of the Docker socket and the mode 2770, for the state directory and for its directory of the lock files\n", "  not ready: 1 blocking finding, 4 warnings\n") {
					if !strings.Contains(got.stdout, want) {
						t.Errorf("server check: got %q, want it to contain %q", got.stdout, want)
					}
				}
				pending := run(t, exit.ProblemsFound, exit.SetupStepsPending, "server", "setup")
				if pending.stdout != stepSix || !strings.Contains(pending.stderr, "step 6 pending") {
					t.Errorf("server setup: got a script of %d bytes and %q, want the script of step 6 alone", len(pending.stdout), pending.stderr)
				}
				for _, want := range append(tt.found, "web1 holds a state directory /var/lib/starshift with other access rights than a state directory has: ", "and touches nothing below them") {
					if !strings.Contains(pending.stderr, want) {
						t.Errorf("standard error of server setup: got %q, want it to contain %q", pending.stderr, want)
					}
				}
				if now := rights(); now != changed {
					t.Errorf("rights after server check and server setup: got %q, want them as they were, %q", now, changed)
				}
				stdout, stderr := server.ExecInput(ctx, t, pending.stdout, "sh", "-s")
				t.Logf("# sh -s < setup.sh\n%s%s", stdout, stderr)
				if !strings.Contains(stdout, tt.was) || !strings.Contains(stdout, "step 6: set the access rights of /var/lib/starshift to root, docker and 2770.") {
					t.Errorf("output of step 6: got %q, want the rights that it found and those that it set", stdout)
				}
				if got := rights(); got != "root docker 2770\nroot docker 2770\nroot docker 660" {
					t.Errorf("rights after step 6: got %q, want root, docker and 2770 for the two directories and the file VERSION as it was", got)
				}
				run(t, exit.Success, "", "server", "check")
			})
		}
	})

	t.Run("a_server_that_permits_nine_sessions", func(t *testing.T) {
		// The SSH service reads its configuration again at SIGHUP. The
		// connections of the next invocation are subject to it.
		server.Exec(ctx, t, "sed", "-i", "s/^MaxSessions 10$/MaxSessions 9/", "/etc/ssh/sshd_config")
		server.Exec(ctx, t, "bash", "-c", findListener+`kill -HUP "$listener"`)
		deadline := time.Now().Add(time.Minute)
		var got result
		for {
			got = s.run(invocation{args: []string{"server", "check"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own.
			if strings.Contains(got.stdout, "ssh.sessions") && !strings.Contains(got.stdout, "    pass     ssh.sessions\n") || time.Now().After(deadline) {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		want := "    warn     ssh.sessions\n        observed:     the server permitted 9 of 10 sessions on one connection"
		if got.class != exit.Success || !strings.Contains(got.stdout, want) || !strings.Contains(got.stdout, "MaxSessions") {
			t.Errorf("server check of a server with MaxSessions 9: got the exit class %d and %q, want 0 and the warning %q", got.class, got.stdout, want)
		}
	})
}

// The way of a fresh server to its first deployment, with the built
// binary as a process and with starshift alone: server trust records the
// host key, server setup --apply prepares the server, server check finds
// it ready, and deploy deploys to it.
//
// The account of the server is not root and may become root through sudo
// without a password, as the account of most servers may: the setup
// script runs through "sudo -n", after a probe that changes nothing
// (HST-048, steps 1 and 3; cases HST-048-17 and HST-048-19). A step that
// fails as root ends the run with exit class 1 and keeps what the steps
// before it did; the next run continues with the pending step. The first
// run leaves an end entry in the audit log and no start entry, because
// the state directory did not exist when it began; every later run that
// changes the server leaves both (STA-025).
//
// A state directory that others may write, with a directory of the lock
// files of another group, refuses deploy in its preflight phase, and
// server setup --apply corrects both through step 6 (cases HST-044-15,
// HST-045-8 and STA-002-6).
//
// The last runs reach the server as root: the setup script then runs
// directly, without sudo (case HST-048-15).
//
// Spec: HST-029, HST-030, HST-034, HST-035, HST-036, HST-037, HST-045, HST-046, HST-047, HST-048, HST-043, HST-044, STA-002, STA-003, STA-025, REL-011, CLI-014
func TestIntegrationFreshServerToFirstDeployment(t *testing.T) {
	ctx := context.Background()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	var names []string
	nothingLeftOf(t, func() []string { return names })
	server := testserver.StartAdministered(ctx, t, testserver.EngineMinimum, testserver.RootWithoutPassword())
	names = append(names, server.Name())
	registry := testserver.StartRegistry(ctx, t, server)
	names = append(names, registry.Name())
	registry.Publish(ctx, t, "shop/app", "v1", "LABEL build=1")

	binary := filepath.Join(t.TempDir(), "starshift")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/brmnl/starshift/cmd/starshift") //nolint:gosec // The program and its arguments are constants and a path of the test.
	build.Dir = packageDir
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the binary: got error %v, want none\n%s", err, out)
	}
	folders := t.TempDir()
	for _, name := range []string{"home", "run", "state", "project"} {
		if err := os.MkdirAll(filepath.Join(folders, name), 0o700); err != nil {
			t.Fatalf("create the folders of the process: got error %v, want none", err)
		}
	}
	work := filepath.Join(folders, "project")
	if err := os.WriteFile(filepath.Join(work, "starshift.yaml"), []byte(serverProject(server, registry.Address, server.Account)), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	// starshift runs the binary as a process and returns its streams and
	// its exit status.
	starshift := func(t *testing.T, wantStatus int, args ...string) (stdout, stderr string) {
		t.Helper()
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var out, diagnostics strings.Builder
		process := exec.CommandContext(within, binary, append(args, "--ssh-profile", "isolated")...) //nolint:gosec // The program is the binary that the test built.
		process.Dir = work
		process.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + filepath.Join(folders, "home"),
			"XDG_RUNTIME_DIR=" + filepath.Join(folders, "run"),
			"XDG_STATE_HOME=" + filepath.Join(folders, "state"),
		}
		process.Stdout, process.Stderr = &out, &diagnostics
		runErr := process.Run()
		status := process.ProcessState.ExitCode()
		t.Logf("$ starshift %s\nexit status: %d\n--- standard output ---\n%s--- standard error ---\n%s", strings.Join(args, " "), status, out.String(), diagnostics.String())
		if status != wantStatus {
			t.Fatalf("starshift %s: got the exit status %d and error %v, want %d", strings.Join(args, " "), status, runErr, wantStatus)
		}
		if left, err := os.ReadDir(filepath.Join(folders, "run", "starshift")); err == nil && len(left) != 0 {
			t.Errorf("runtime directories of the process: got %d entries, want none left", len(left))
		}
		return out.String(), diagnostics.String()
	}
	audit := func(t *testing.T) []map[string]any {
		t.Helper()
		var entries []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(server.Exec(ctx, t, "bash", "-c", `cat -- "$1" 2>/dev/null || :`, "bash", state.Dir+"/"+state.AuditFile)), "\n") {
			if line == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("line of the audit log: got error %v for %q, want one JSON object", err, line)
			}
			entries = append(entries, entry)
		}
		return entries
	}

	// A server that nothing trusts yet is refused by every command.
	_, refused := starshift(t, 7, "server", "check")
	if !strings.Contains(refused, "ssh.host_key") {
		t.Errorf("server check before server trust: got %q, want the finding ssh.host_key", refused)
	}
	starshift(t, 0, "server", "trust", "--fingerprint", hostKeyOf(t, server).Fingerprint())

	printed, pending := starshift(t, 7, "server", "setup")
	if !strings.Contains(printed, "step_6") || !strings.Contains(printed, "step_7") || strings.Contains(printed, "step_4") || !strings.Contains(pending, "steps 6 and 7 pending") {
		t.Errorf("server setup: got a script of %d bytes and %q, want the script of steps 6 and 7", len(printed), pending)
	}

	rights := func() string {
		return strings.TrimSpace(server.Exec(ctx, t, "bash", "-c", `stat -c '%U %G %a' -- "$@" 2>/dev/null || :`, "bash", state.Dir, state.Dir+"/locks", state.Dir+"/"+state.VersionFile))
	}
	const prepared = "root docker 2770\nroot docker 2770\nroot docker 660"
	// setups returns the entries of server setup in the audit log, each as
	// "event outcome account", and checks that a start entry and the end
	// entry after it carry one operation identifier.
	setups := func(t *testing.T) []string {
		t.Helper()
		var found []string
		var started any
		for _, entry := range audit(t) {
			if entry["kind"] != "server setup" {
				continue
			}
			event, _ := entry["event"].(string)
			outcome, _ := entry["outcome"].(string)
			account, _ := entry["account"].(string)
			found = append(found, strings.Join(strings.Fields(event+" "+outcome+" "+account), " "))
			switch entry["event"] {
			case "start":
				started = entry["operation"]
			case "end":
				if started != nil && started != entry["operation"] {
					t.Errorf("end entry of server setup: got the operation %v, want the operation %v of the start entry before it", entry["operation"], started)
				}
				started = nil
			}
		}
		return found
	}

	// Without --yes and without a terminal nothing runs. The probe under
	// sudo -n has run by then, as root, and has changed no file of the
	// server: the script of the confirmation names sudo.
	before := serverFiles(ctx, t, server)
	_, unasked := starshift(t, 4, "server", "setup", "--apply")
	for _, want := range []string{"Setup script for web1 (deploy@" + server.Address + "), steps 6 and 7, to run as root through sudo -n:", "    step_6() {", "    step_7() {", "(confirmation.required)"} {
		if !strings.Contains(unasked, want) {
			t.Errorf("standard error of server setup --apply without --yes: want it to contain %q", want)
		}
	}
	if changed := changedFiles(before, serverFiles(ctx, t, server)); len(changed) != 0 {
		t.Errorf("files of the server after the probe as root: got the changes %v, want none", changed)
	}

	// A step that fails as root: the docker program that root finds first
	// answers nothing, so step 7 cannot ask the engine. Step 6 has run and
	// stays. The account itself still reaches the engine, because the
	// stand-in is a program of root alone.
	server.ExecInput(ctx, t, "#!/bin/sh\nexit 1\n", "install", "--mode", "0700", "--owner", "root", "--", "/dev/stdin", "/usr/local/sbin/docker")
	failed, shownFailed := starshift(t, 1, "server", "setup", "--apply", "--yes")
	for _, want := range []string{
		"web1: step 6: created /var/lib/starshift\n", "web1: failed: step 7: Docker Engine does not answer on /var/run/docker.sock",
		"(setup.step_failed)", "Cause:     failed: step 7: Docker Engine does not answer", "it continues with the pending steps",
	} {
		if !strings.Contains(shownFailed, want) {
			t.Errorf("standard error of server setup --apply with a step that fails: want it to contain %q", want)
		}
	}
	if !strings.Contains(failed, "): failed (setup.step_failed)\n") || strings.Contains(shownFailed, "web1: done:") {
		t.Errorf("server setup --apply with a step that fails: got %q, want the server failed and no script that ran to its end", failed)
	}
	if got := rights(); got != "root docker 2770\nroot docker 2770" {
		t.Errorf("rights after the step that failed: got %q, want the two directories of step 6 and no file VERSION", got)
	}
	if got := setups(t); !slices.Equal(got, []string{"end failed deploy"}) {
		t.Errorf("audit log after the step that failed: got %v, want one end entry of a failed run by deploy and no start entry", got)
	}
	if first := audit(t); len(first) != 1 || first[0]["error"] != "setup.step_failed" || first[0]["exit_class"] != float64(1) {
		t.Errorf("audit log after the step that failed: got %v, want the code setup.step_failed and the exit class 1", first)
	}
	server.Exec(ctx, t, "rm", "--", "/usr/local/sbin/docker")

	// The next run continues with the pending step.
	applied, shown := starshift(t, 0, "server", "setup", "--apply", "--yes")
	for _, want := range []string{"Setup script for web1 (deploy@" + server.Address + "), step 7, to run as root through sudo -n:", "web1: step 7: wrote /var/lib/starshift/VERSION for the engine ", "web1: done: every step of this script is complete"} {
		if !strings.Contains(shown, want) {
			t.Errorf("standard error of server setup --apply: want it to contain %q", want)
		}
	}
	for _, want := range []string{"): step 7 ran\n", "    pass     ssh.root_account\n", "    pass     state.directory\n", "  ready: 0 blocking findings, 3 warnings\n"} {
		if !strings.Contains(applied, want) {
			t.Errorf("standard output of server setup --apply: want it to contain %q", want)
		}
	}
	if strings.Contains(applied, "step_7()") {
		t.Errorf("standard output of server setup --apply: got a line of the script, want the result alone")
	}
	if got := rights(); got != prepared {
		t.Errorf("rights of the state directory, its lock files and the file VERSION: got %q, want root and docker with 2770, 2770 and 660", got)
	}
	identity := strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.ID}}"))
	if version := server.Exec(ctx, t, "cat", "--", state.Dir+"/"+state.VersionFile); !strings.Contains(version, `"engine_id": "`+identity+`"`) {
		t.Errorf("file VERSION: got %q, want the identity %s of the engine", version, identity)
	}
	engines, err := os.ReadFile(filepath.Join(work, ".starshift", "engines")) //nolint:gosec // a file below the folder of the test
	if err != nil || !strings.Contains(string(engines), "default web1 "+identity+"\n") {
		t.Errorf("record of the engine identities: got %q and error %v, want the identity of web1", engines, err)
	}
	if got := setups(t); !slices.Equal(got, []string{"end failed deploy", "start deploy", "end succeeded deploy"}) {
		t.Errorf("audit log after the setup: got %v, want the end entry of the failed run, then a start and an end entry of the run that succeeded, all by deploy", got)
	}

	ready, _ := starshift(t, 0, "server", "check")
	if !strings.Contains(ready, "Ready: 1 of 1 selected server.\n") {
		t.Errorf("server check after the setup: got %q, want a ready server", ready)
	}
	nothing, _ := starshift(t, 0, "server", "setup", "--apply", "--yes")
	if !strings.Contains(nothing, "nothing needs to change") || len(setups(t)) != 3 {
		t.Errorf("a second server setup --apply: got %q and the audit entries %v, want nothing to change and no further entry", nothing, setups(t))
	}

	deployed, _ := starshift(t, 0, "deploy", "--version", "v1", "--yes")
	if !strings.Contains(deployed, "succeeded") {
		t.Errorf("deploy: got %q, want the outcome succeeded", deployed)
	}
	running := func() string {
		return strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.service=web", "--format", "{{.ID}} {{.State}}"))
	}
	serving := running()
	if !strings.HasSuffix(serving, " running") || strings.Contains(serving, "\n") {
		t.Errorf("containers of web after the deployment: got %q, want one running container", serving)
	}

	// A state directory that others may write, with a directory of the
	// lock files of another group: the account can use both, and deploy is
	// refused in its preflight phase before any change. server setup
	// provides step 6 alone and states what it found; with --apply the
	// step corrects the two directories and touches nothing below them.
	server.Exec(ctx, t, "chmod", "2777", state.Dir)
	server.Exec(ctx, t, "chgrp", server.Account, state.Dir+"/locks")
	below := serverFiles(ctx, t, server)
	_, unusable := starshift(t, 4, "deploy", "--version", "v1", "--yes")
	for _, want := range []string{
		"(state.directory_unusable)", "its mode is 2777, not 2770", "the directory of its lock files: its group is deploy (", "), not the group of the Docker socket, docker (",
		"needed are the owner root, the group of the Docker socket and the mode 2770", "Observed:  nothing was changed on any server", "web1: not_started",
	} {
		if !strings.Contains(unusable, want) {
			t.Errorf("standard error of deploy to a state directory with other rights: want it to contain %q", want)
		}
	}
	for _, started := range []string{"pull_image", "create_network", "rollout: started"} {
		if strings.Contains(unusable, started) {
			t.Errorf("standard error of deploy to a state directory with other rights: got %q in it, want a refusal before any change", started)
		}
	}
	if now := running(); now != serving {
		t.Errorf("containers of web after the refused deployment: got %q, want the container %q unchanged", now, serving)
	}
	stepSix, noted := starshift(t, 7, "server", "setup")
	if !strings.Contains(stepSix, "step_6") || strings.Contains(stepSix, "step_7") || !strings.Contains(noted, "step 6 pending") ||
		!strings.Contains(noted, "web1 holds a state directory /var/lib/starshift with other access rights than a state directory has: its mode is 2777, not 2770; the directory of its lock files: its group is deploy (") {
		t.Errorf("server setup for a state directory with other rights: got a script of %d bytes and %q, want step 6 alone and what was found", len(stepSix), noted)
	}
	if changed := changedFiles(below, serverFiles(ctx, t, server)); len(changed) != 0 {
		t.Errorf("files of the server after the refused deployment and server setup: got the changes %v, want none", changed)
	}
	corrected, shownCorrected := starshift(t, 0, "server", "setup", "--apply", "--yes")
	for _, want := range []string{
		"On web1 the state directory /var/lib/starshift and its directory of the lock files receive the owner root, the group of the Docker socket and the mode 2770. Found: its mode is 2777, not 2770; the directory of its lock files: its group is deploy (",
		"web1: step 6: set the access rights of /var/lib/starshift to root, docker and 2770. They were: root docker 2777\n",
		"web1: step 6: set the access rights of /var/lib/starshift/locks to root, docker and 2770. They were: root deploy 2770\n",
	} {
		if !strings.Contains(shownCorrected, want) {
			t.Errorf("standard error of server setup --apply for a state directory with other rights: want it to contain %q", want)
		}
	}
	if !strings.Contains(corrected, "): step 6 ran\n") || !strings.Contains(corrected, "  ready: 0 blocking findings, 3 warnings\n") || rights() != prepared {
		t.Errorf("server setup --apply for a state directory with other rights: got %q and the rights %q, want step 6 run and the rights of a state directory", corrected, rights())
	}
	// Nothing below the two directories was touched: beside them only the
	// audit log changed, to which the run appended its two entries.
	for _, path := range changedFiles(below, serverFiles(ctx, t, server)) {
		if path != state.Dir && path != state.Dir+"/locks" && path != state.Dir+"/"+state.AuditFile && !strings.HasPrefix(path, state.Dir+"/locks/audit") {
			t.Errorf("file %s after step 6: got a change, want none below the two directories but the audit log and its lock", path)
		}
	}
	if got := setups(t); len(got) != 5 || got[3] != "start deploy" || got[4] != "end succeeded deploy" {
		t.Errorf("audit log after step 6: got %v, want a start and an end entry of the run by deploy", got)
	}

	// The account root: the setup script runs directly, without sudo. A
	// state directory whose file VERSION is gone is completed again: the
	// state directory exists, so the run leaves a start and an end entry.
	server.Exec(ctx, t, "rm", "--", state.Dir+"/"+state.VersionFile)
	starshift(t, 7, "server", "check")

	// Two entries of the inventory that reach the one server report one
	// engine identity: nothing is changed on any server (HST-035).
	single := serverProject(server, registry.Address, testserver.Administrator)
	entry := "  web1:\n    host: " + server.Address + "\n    user: root\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile + "\n"
	// The second entry names the server by another name of its address,
	// so that the configuration holds two different entries.
	other := strings.NewReplacer("web1", "web2", "host: "+server.Address, "host: localhost").Replace(entry)
	twice := strings.Replace(strings.Replace(single, entry, entry+other, 1), "  web:\n", "  web:\n    servers: [web1]\n", 1)
	if !strings.Contains(twice, "web2") || !strings.Contains(twice, "servers: [web1]") {
		t.Fatalf("configuration with two entries: got %q, want the entry of web1 a second time as web2", twice)
	}
	if err := os.WriteFile(filepath.Join(work, "starshift.yaml"), []byte(twice), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	starshift(t, 0, "server", "trust", "--servers", "web2", "--fingerprint", hostKeyOf(t, server).Fingerprint())
	_, shared := starshift(t, 4, "server", "setup", "--apply", "--yes")
	if !strings.Contains(shared, "report the same engine identity") || !strings.Contains(shared, "(docker.identity)") {
		t.Errorf("server setup --apply with two entries for one server: got %q, want the refusal docker.identity", shared)
	}
	if found := strings.TrimSpace(server.Exec(ctx, t, "bash", "-c", `[[ -e $1 ]] && echo present || echo absent`, "bash", state.Dir+"/"+state.VersionFile)); found != "absent" {
		t.Errorf("file VERSION after the refusal: got %s, want it absent: nothing was changed", found)
	}
	if err := os.WriteFile(filepath.Join(work, "starshift.yaml"), []byte(single), 0o600); err != nil {
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	repaired, shownRepaired := starshift(t, 0, "server", "setup", "--apply", "--yes")
	if !strings.Contains(repaired, "): step 7 ran\n") || !strings.Contains(repaired, "    warn     ssh.root_account\n") {
		t.Errorf("server setup --apply that repairs: got %q, want step 7 run, by the account root", repaired)
	}
	if want := "Setup script for web1 (root@" + server.Address + "), step 7, to run as root directly, because the account is root:"; !strings.Contains(shownRepaired, want) || strings.Contains(shownRepaired, "sudo -n") {
		t.Errorf("standard error of server setup --apply as root: got %q, want it to contain %q and no word of sudo", shownRepaired, want)
	}
	if got := setups(t); len(got) != 7 || got[5] != "start root" || got[6] != "end succeeded root" {
		t.Errorf("entries of server setup in the audit log: got %v, want a start and an end entry of the run by root after those of deploy", got)
	}
	if got := rights(); got != prepared {
		t.Errorf("rights after the run as root: got %q, want those of a state directory", got)
	}
	starshift(t, 0, "server", "check")
}
