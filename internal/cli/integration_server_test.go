//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
		"\n    user: " + account + "\n    port: " + strconv.Itoa(server.Port) + "\n    identity:\n      file: " + server.IdentityFile +
		"\nservices:\n  web:\n    command: [/usr/bin/sleep, \"600\"]\n    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n"
}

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

// server check and server setup against a test server whose account is
// not root: Docker Engine 29.10.2 on Debian 13, the account in the group
// of the Docker socket, no state directory, and no program that raises
// rights.
//
// server check reports every item of the requirement once, and records
// the engine identity: the server is not ready, because its state
// directory is missing, and it is outside Tier 1 by its control group
// driver and by AppArmor. server setup prints the script of steps 6 and 7
// and changes nothing. With --apply it changes nothing either, because
// the account is not root and has no sudo: the server is not started. The
// printed script, run as root by an administrator, prepares the server,
// after which server check finds it ready and server setup finds no step
// pending. A server that permits nine sessions is reported with a
// warning.
//
// Spec: HST-043, HST-044, HST-045, HST-046, HST-047, HST-048, HST-049, HST-034, HST-037, HST-039, STA-002, STA-003, CLI-023
func TestIntegrationServerCheckAndSetup(t *testing.T) {
	ctx := context.Background()
	var names []string
	nothingLeftOf(t, func() []string { return names })
	server := testserver.Start(ctx, t, testserver.EngineNewest)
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
	lateScript := script.SetupScript(script.NewSetupSteps(script.SetupDirectory, script.SetupVersion)).Text()

	t.Run("check_of_a_server_that_is_not_set_up", func(t *testing.T) {
		got := run(t, exit.ProblemsFound, exit.FindingsBlocking, "server", "check")
		t.Logf("$ starshift server check\nexit class: %d\n--- standard output ---\n%s--- standard error ---\n%s", got.class, got.stdout, got.stderr)
		for _, want := range []string{
			"web1 (" + server.Account + "@" + server.Address + ", port " + strconv.Itoa(server.Port) + ", SSH profile isolated)\n",
			"    pass     ssh.sessions\n        observed:     the server permitted 10 of 10 sessions on one connection\n",
			"    pass     platform.os\n        observed:     Linux, Debian GNU/Linux 13 (trixie) (distribution \"debian\", version \"13\"), a distribution of Tier 1\n",
			"    pass     docker.engine\n        observed:     Docker Engine " + testserver.EngineNewest + " answers for the account; access to the engine as the account deploy is equivalent to root on the server\n",
			"    pass     docker.mode\n        observed:     Docker Engine, not in rootless mode\n",
			"    pass     docker.package\n        observed:     docker-ce 5:" + testserver.EngineNewest + "-1~debian.13~trixie, the package of the repository of Docker; a package source names the repository of Docker (download.docker.com)\n",
			"    fail     state.directory\n        observed:     the state directory /var/lib/starshift does not exist on web1\n",
			"  not ready: 1 blocking finding, 3 warnings\n",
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
			"platform.os": "pass", "platform.architecture": "pass", "platform.kernel": "pass", "platform.tools": "pass", "platform.resources": "pass",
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

	t.Run("apply_without_root_changes_nothing", func(t *testing.T) {
		got := run(t, exit.Refused, exit.SetupRootUnavailable, "server", "setup", "--apply", "--yes")
		t.Logf("$ starshift server setup --apply --yes\nexit class: %d\n--- standard output ---\n%s--- standard error ---\n%s", got.class, firstLines(got.stdout, 3), got.stderr)
		for _, want := range []string{"the setup script cannot run as root on the server web1", "the account is not root", "starshift never asks for, accepts, stores or sends a password"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("standard error: got %q, want it to contain %q", got.stderr, want)
			}
		}
		absent(t, state.Dir)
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
		if !strings.Contains(got.stdout, "    pass     state.directory\n") || !strings.Contains(got.stdout, "  ready: 0 blocking findings, 3 warnings\nReady: 1 of 1 selected server.\n") {
			t.Errorf("server check after the script: got %q, want the state directory passed and a ready server", got.stdout)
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

	t.Run("a_server_that_permits_nine_sessions", func(t *testing.T) {
		// The SSH service reads its configuration again at SIGHUP. The
		// connections of the next invocation are subject to it.
		server.Exec(ctx, t, "sed", "-i", "s/^MaxSessions 10$/MaxSessions 9/", "/etc/ssh/sshd_config")
		server.Exec(ctx, t, "bash", "-c", `for p in /proc/[0-9]*; do read -r n <"$p/comm" 2>/dev/null || continue; if [[ $n == sshd ]]; then kill -HUP "${p#/proc/}"; break; fi; done`)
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
// The account of the server is root, so the setup script runs directly
// as root, without a program that raises rights (HST-048, step 3). The
// first setup leaves an end entry in the audit log and no start entry,
// because the state directory did not exist when it began; a later run
// that repairs the state directory leaves both (STA-025).
//
// Spec: HST-029, HST-030, HST-034, HST-035, HST-045, HST-047, HST-048, HST-043, HST-044, STA-002, STA-003, STA-025, REL-011, CLI-014
func TestIntegrationFreshServerToFirstDeployment(t *testing.T) {
	ctx := context.Background()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	var names []string
	nothingLeftOf(t, func() []string { return names })
	server := testserver.StartAdministered(ctx, t, testserver.EngineMinimum)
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
	if err := os.WriteFile(filepath.Join(work, "starshift.yaml"), []byte(serverProject(server, registry.Address, testserver.Administrator)), 0o600); err != nil {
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

	applied, shown := starshift(t, 0, "server", "setup", "--apply", "--yes")
	for _, want := range []string{"Setup script for web1 (root@" + server.Address + "), steps 6 and 7, to run as root directly, because the account is root:", "web1: step 6: ", "web1: step 7: ", "web1: done: every step of this script is complete"} {
		if !strings.Contains(shown, want) {
			t.Errorf("standard error of server setup --apply: want it to contain %q", want)
		}
	}
	for _, want := range []string{"): steps 6 and 7 ran\n", "    pass     state.directory\n", "    warn     ssh.root_account\n", "  ready: 0 blocking findings, 4 warnings\n"} {
		if !strings.Contains(applied, want) {
			t.Errorf("standard output of server setup --apply: want it to contain %q", want)
		}
	}
	if rights := strings.TrimSpace(server.Exec(ctx, t, "stat", "-c", "%U %G %a", "--", state.Dir, state.Dir+"/locks", state.Dir+"/"+state.VersionFile)); rights != "root docker 2770\nroot docker 2770\nroot docker 660" {
		t.Errorf("rights of the state directory, its lock files and the file VERSION: got %q, want root and docker with 2770, 2770 and 660", rights)
	}
	identity := strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.ID}}"))
	if version := server.Exec(ctx, t, "cat", "--", state.Dir+"/"+state.VersionFile); !strings.Contains(version, `"engine_id": "`+identity+`"`) {
		t.Errorf("file VERSION: got %q, want the identity %s of the engine", version, identity)
	}
	engines, err := os.ReadFile(filepath.Join(work, ".starshift", "engines")) //nolint:gosec // a file below the folder of the test
	if err != nil || !strings.Contains(string(engines), "default web1 "+identity+"\n") {
		t.Errorf("record of the engine identities: got %q and error %v, want the identity of web1", engines, err)
	}
	first := audit(t)
	if len(first) != 1 || first[0]["event"] != "end" || first[0]["kind"] != "server setup" || first[0]["outcome"] != "succeeded" || first[0]["account"] != "root" || first[0]["exit_class"] != float64(0) {
		t.Errorf("audit log after the first setup: got %v, want one end entry of the kind server setup, succeeded, by root", first)
	}

	ready, _ := starshift(t, 0, "server", "check")
	if !strings.Contains(ready, "Ready: 1 of 1 selected server.\n") {
		t.Errorf("server check after the setup: got %q, want a ready server", ready)
	}
	nothing, _ := starshift(t, 0, "server", "setup", "--apply", "--yes")
	if !strings.Contains(nothing, "nothing needs to change") || len(audit(t)) != 1 {
		t.Errorf("a second server setup --apply: got %q and %d audit entries, want nothing to change and no further entry", nothing, len(audit(t)))
	}

	deployed, _ := starshift(t, 0, "deploy", "--version", "v1", "--yes")
	if !strings.Contains(deployed, "succeeded") {
		t.Errorf("deploy: got %q, want the outcome succeeded", deployed)
	}
	listed := server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.service=web", "--format", "{{.State}}")
	if strings.TrimSpace(listed) != "running" {
		t.Errorf("containers of web after the deployment: got %q, want one running container", listed)
	}

	// A state directory whose file VERSION is gone is completed again: the
	// state directory exists, so the run leaves a start and an end entry.
	server.Exec(ctx, t, "rm", "--", state.Dir+"/"+state.VersionFile)
	starshift(t, 7, "server", "check")

	// Two entries of the inventory that reach the one server report one
	// engine identity: nothing is changed on any server (HST-035).
	single := serverProject(server, registry.Address, testserver.Administrator)
	entry := "  web1:\n    host: " + server.Address + "\n    user: root\n    port: " + strconv.Itoa(server.Port) + "\n    identity:\n      file: " + server.IdentityFile + "\n"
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
	repaired, _ := starshift(t, 0, "server", "setup", "--apply", "--yes")
	if !strings.Contains(repaired, "): step 7 ran\n") {
		t.Errorf("server setup --apply that repairs: got %q, want step 7 run", repaired)
	}
	var setups []map[string]any
	for _, entry := range audit(t) {
		if entry["kind"] == "server setup" {
			setups = append(setups, entry)
		}
	}
	if len(setups) != 3 || setups[1]["event"] != "start" || setups[2]["event"] != "end" || setups[1]["operation"] != setups[2]["operation"] || setups[2]["operation"] == setups[0]["operation"] {
		t.Errorf("entries of server setup in the audit log: got %v, want the end entry of the first setup, then a start and an end entry of one further operation", setups)
	}
	starshift(t, 0, "server", "check")
}
