package cli

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// What the stand-in answers for a server of Tier 1 on which no Docker
// Engine is installed, as a published image of Debian 13 with an SSH
// server is: the facts, the survey and the probe of a session.
const (
	freshFacts  = "starshift facts\nbash 5 2\nsocket missing\nipv6 yes\nstate missing\nhost web1\nkernel 6.12.57-amd64\nend\n"
	freshSurvey = "starshift survey\neuid 1000\naccount deploy\nostype Linux\narch x86_64 kernel\nos debian 13\nosname Debian GNU/Linux 13 (trixie)\ncpus 4\nmemory 8141204\nsh yes\n" +
		"dpkg yes\npackage ca-certificates 20250419\nclient no\ndaemon no\nsocketaccess no\nmember no\nkey no\nsource no\nsystemd yes\nboot no\nflock yes\nsync yes\nstat yes\ndf yes\nend\n"
)

// freshServer returns a server of Tier 1 without a Docker Engine. Each
// change replaces a text of the survey by another, and more states
// further answers by the names of their scripts.
func freshServer(changes []string, more map[string]standInScript) standInHost {
	survey := strings.NewReplacer(changes...).Replace(freshSurvey)
	scripts := map[string]standInScript{
		script.SessionProbe().Name(): {Stdout: "starshift probe 1000\n"},
		script.ServerFacts().Name():  {Stdout: freshFacts},
		script.ServerSurvey().Name(): {Stdout: survey},
		// sudo asks for a password, which -n forbids.
		"root " + script.SessionProbe().Name(): {Stderr: "sudo: a password is required\n", Status: 1},
	}
	for name, answer := range more {
		scripts[name] = answer
	}
	return standInHost{Scripts: scripts}
}

// asRoot states that sudo starts the shell as root without a password.
func asRoot() standInScript {
	return standInScript{Stdout: "starshift probe 0\n"}
}

const rootProbe, rootSetup = "root session-probe", "root server-setup"

// setupFailures returns invocations of server check and of server setup
// that reach every error of the two commands on a server which answers
// each fixed script with its own lines. Each acts on the one server web1
// and writes no notice.
func setupFailures() []failure {
	setup := func(options ...string) []string {
		return append([]string{"server", "setup", "--quiet"}, options...)
	}
	on := func(host standInHost) *remoteFailure { return &remoteFailure{host: host} }
	hanging := on(freshServer(nil, map[string]standInScript{rootProbe: asRoot(), rootSetup: {Hang: true}}))
	hanging.setupLimit = 300 * time.Millisecond
	return []failure{
		{
			name: "server_check_of_a_server_without_an_engine", args: []string{"server", "check", "--quiet"}, ownDocument: true, wantCode: "findings.blocking",
			remote: on(freshServer(nil, nil)),
		},
		{
			name: "server_setup_with_pending_steps", args: setup(), ownDocument: true, wantCode: "setup.steps_pending",
			remote: on(freshServer(nil, nil)),
		},
		{
			name: "server_setup_of_another_operating_system", args: setup(), ownDocument: true, wantCode: "setup.platform_unsupported",
			remote: on(freshServer([]string{"ostype Linux", "ostype FreeBSD"}, nil)),
		},
		{
			name: "server_setup_of_a_server_that_states_nothing", args: setup(), ownDocument: true, wantCode: "platform.tools",
			remote: on(standInHost{Script: standInScript{Stdout: "Welcome to web1\n"}}),
		},
		{
			name: "server_setup_apply_without_root", args: setup("--apply", "--yes"), ownDocument: true, wantCode: "setup.root_unavailable",
			remote: on(freshServer(nil, nil)),
		},
		{
			name: "server_setup_apply_without_a_confirmation", args: setup("--apply"), ownDocument: true, impact: true, wantCode: "confirmation.required",
			remote: on(freshServer(nil, map[string]standInScript{rootProbe: asRoot()})),
		},
		{
			name: "server_setup_apply_with_a_refused_step", args: setup("--apply", "--yes"), ownDocument: true, impact: true, wantCode: "setup.step_refused",
			remote: on(freshServer(nil, map[string]standInScript{rootProbe: asRoot(), rootSetup: {
				Stdout: "step 1: refreshing the package lists\n", Stderr: "refused: step 1: the installation would upgrade these packages: libc6\n", Status: 82,
			}})),
		},
		{
			name: "server_setup_apply_with_a_failed_step", args: setup("--apply", "--yes"), ownDocument: true, impact: true, wantCode: "setup.step_failed",
			remote: on(freshServer(nil, map[string]standInScript{rootProbe: asRoot(), rootSetup: {
				Stderr: "failed: step 1: the package lists could not be refreshed\n", Status: 84,
			}})),
		},
		{
			name: "server_setup_apply_whose_script_does_not_end", args: setup("--apply", "--yes"), ownDocument: true, impact: true, wantCode: "setup.outcome_unknown",
			remote: hanging,
		},
	}
}

// serverCase is one invocation of server check or of server setup on a
// site of its own, with text output and with JSON output.
type serverCase struct {
	name  string
	hosts map[string]standInHost
	in    invocation
	// wantClass is the exit class, and wantCode the code of the first
	// error of the run, empty for a run without an error.
	wantClass exit.Class
	wantCode  exit.Code
	// wantStdout and wantStderr hold texts of the run with text output.
	wantStdout []string
	wantStderr []string
	// check looks at the document of the run with JSON output.
	check func(t *testing.T, doc map[string]any)
}

func (c serverCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, c.hosts)
			in := c.in
			in.env = isolated()
			if form == outputJSON {
				in.args = slices.Concat(in.args, []string{"--output", "json"})
			}
			got := s.run(in)
			// An operation identifier is random.
			transcript := regexp.MustCompile(`"operation": "[0-9a-f]{32}"`).ReplaceAllString(s.transcript(in, got), `"operation": "<operation>"`)
			golden.check(t, c.name+"_"+form+".golden", transcript)
			if got.class != c.wantClass || codeOf(got.err) != string(c.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), c.wantClass, c.wantCode, got.stderr)
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
			// No server of these cases has an engine, so no identity is
			// recorded: the project holds its configuration file alone.
			if entries, err := os.ReadDir(s.project); err != nil || len(entries) != 1 {
				t.Errorf("project after the run: got %d entries and error %v, want the configuration file alone", len(entries), err)
			}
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
			var doc map[string]any
			if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil {
				t.Fatalf("standard output with JSON output: got %v, want one document\n%s", err, got.stdout)
			}
			if c.check != nil {
				c.check(t, doc)
			}
		})
	}
}

// serverOf returns the one server of a document.
func serverOf(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	servers, _ := doc["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers of the document: got %v, want one", doc["servers"])
	}
	server, _ := servers[0].(map[string]any)
	return server
}

// findingsOf returns the result of every finding of a server of a
// document by its identifier, and fails for an identifier that appears
// twice.
func findingsOf(t *testing.T, server map[string]any) map[string]string {
	t.Helper()
	results := map[string]string{}
	findings, _ := server["findings"].([]any)
	for _, entry := range findings {
		finding, _ := entry.(map[string]any)
		id, _ := finding["id"].(string)
		if _, twice := results[id]; twice {
			t.Errorf("finding %s: got it twice, want every item once", id)
		}
		results[id], _ = finding["result"].(string)
	}
	return results
}

// server check reports every item once, under its heading, with its
// result. A server without a Docker Engine is not ready: the item
// docker.engine fails and says that none is installed, the items of the
// engine are skipped, and the items of the connection and of the platform
// are evaluated. The command ends with exit class 7 and the code
// findings.blocking. A server that cannot be reached is a finding, and a
// session that prints text of its own fails the item ssh.output.
//
// Spec: HST-043
// Spec: HST-044
// Spec: OPR-023
func TestServerCheck(t *testing.T) {
	golden := goldenFolder(t, "server-check")
	tests := []serverCase{
		{
			name: "a_server_without_an_engine", hosts: map[string]standInHost{addressWeb1: freshServer(nil, nil)},
			in:        invocation{args: []string{"server", "check"}},
			wantClass: exit.ProblemsFound, wantCode: exit.FindingsBlocking,
			wantStdout: []string{
				"web1 (deploy@192.0.2.11, port 22, SSH profile isolated)\n  Connection:\n    pass     ssh.connection\n",
				"    fail     docker.engine\n        observed:     no Docker Engine is installed on web1",
				"    skipped  docker.version\n", "  State:\n    skipped  state.directory\n",
				"  not ready: 1 blocking finding, 0 warnings\nReady: 0 of 1 selected server.\n",
			},
			wantStderr: []string{"Error: the checks found 1 blocking finding (findings.blocking)", "web1: docker.engine"},
			check: func(t *testing.T, doc map[string]any) {
				t.Helper()
				server := serverOf(t, doc)
				got := findingsOf(t, server)
				want := map[string]string{
					"ssh.connection": "pass", "ssh.root_account": "pass", "ssh.host_key": "pass", "ssh.authentication": "pass", "ssh.sessions": "pass", "ssh.output": "pass",
					"platform.os": "pass", "platform.architecture": "pass", "platform.kernel": "pass", "platform.tools": "pass", "platform.resources": "pass",
					"docker.engine": "fail", "docker.local": "skipped", "docker.insecure_registry": "skipped", "docker.version": "skipped", "docker.mode": "skipped",
					"docker.userns": "skipped", "docker.cgroup": "skipped", "docker.security": "skipped", "docker.swarm": "skipped", "docker.identity": "skipped",
					"docker.package": "pass", "docker.storage_driver": "skipped", "docker.logging_driver": "skipped", "docker.live_restore": "skipped",
					"docker.firewall_backend": "skipped", "docker.start_at_boot": "skipped", "docker.warnings": "skipped", "state.directory": "skipped",
				}
				for id, result := range want {
					if got[id] != result {
						t.Errorf("finding %s: got %q, want %q", id, got[id], result)
					}
				}
				if len(got) != len(want) {
					t.Errorf("findings: got %d, want the %d items of the requirement", len(got), len(want))
				}
				if server["ready"] != false || server["blocking"] != float64(1) || server["warnings"] != float64(0) || server["account"] != "deploy" || server["ssh_profile"] != "isolated" {
					t.Errorf("server of the document: got %v, want a server that is not ready, with 1 blocking finding and no warning", server)
				}
			},
		},
		{
			// An engine that is installed and does not run, and whose service
			// is not enabled: the warning counts as blocking with --strict.
			name: "strict", hosts: map[string]standInHost{addressWeb1: freshServer([]string{"client no", "client yes", "daemon no", "daemon yes"}, nil)},
			in:        invocation{args: []string{"server", "check", "--strict"}},
			wantClass: exit.ProblemsFound, wantCode: exit.FindingsBlocking,
			wantStderr: []string{"the checks found 2 blocking findings", "web1: docker.engine, docker.start_at_boot", "--strict was given"},
		},
		{
			name: "a_session_that_prints_text_of_its_own", hosts: map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{
				script.SessionProbe().Name(): {Stdout: "Welcome to web1\nstarshift probe 1000\n"},
			})},
			in:        invocation{args: []string{"server", "check"}},
			wantClass: exit.ProblemsFound, wantCode: exit.FindingsBlocking,
			wantStdout: []string{
				"    fail     ssh.sessions\n        observed:     the server permitted 0 of 10 sessions on one connection, and 8 are needed\n",
				"    fail     ssh.output\n        observed:     a session of web1 without a terminal does not start clean",
				`standard output began with "Welcome to web1?starshift probe 1000?"`,
			},
		},
		{
			name: "a_server_that_is_not_reached", hosts: map[string]standInHost{addressWeb1: {Connection: standInConnection{Log: "ssh: connect to host 192.0.2.11 port 22: Connection refused\r\n"}}},
			in:        invocation{args: []string{"server", "check"}},
			wantClass: exit.ProblemsFound, wantCode: exit.FindingsBlocking,
			wantStdout: []string{"    fail     ssh.connection\n", "    skipped  ssh.host_key\n", "    skipped  docker.engine\n", "  not ready: 1 blocking finding, 0 warnings\n"},
			check: func(t *testing.T, doc map[string]any) {
				t.Helper()
				if server := serverOf(t, doc); server["outcome"] != "failed" || server["ready"] != false {
					t.Errorf("server of the document: got %v, want a server that failed and is not ready", server)
				}
			},
		},
		{
			name: "signal_while_a_server_is_examined", hosts: map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{
				script.ServerFacts().Name(): {Hang: true},
			})},
			in:        invocation{args: []string{"server", "check"}, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantStdout: []string{"  not examined (interrupted.signal)\n"},
			wantStderr: []string{"the signal SIGINT was received while the server web1 was being examined"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// server setup without --apply connects, evaluates the items and writes
// the pending steps as one script to standard output, and nothing else;
// every other message goes to standard error. It changes nothing: no
// session starts the shell as root. For a Tier 1 server without an
// engine every step is pending but the one that grants access, which
// --grant-docker-access adds. The exit class is 7 while steps are
// pending.
//
// Spec: HST-045
// Spec: HST-046
// Spec: HST-047
func TestServerSetup_Script(t *testing.T) {
	golden := goldenFolder(t, "server-setup")
	all := script.SetupScript(script.NewSetupSteps(script.SetupTools, script.SetupKey, script.SetupSource, script.SetupEngine, script.SetupDirectory, script.SetupVersion)).Text()
	granting := script.SetupScript(script.AllSetupSteps()).Text()
	later := script.SetupScript(script.NewSetupSteps(script.SetupAccess, script.SetupDirectory, script.SetupVersion)).Text()
	steps := func(want ...float64) func(t *testing.T, doc map[string]any) {
		return func(t *testing.T, doc map[string]any) {
			t.Helper()
			server := serverOf(t, doc)
			got, _ := server["steps"].([]any)
			numbers := make([]float64, 0, len(got))
			for _, step := range got {
				number, _ := step.(float64)
				numbers = append(numbers, number)
			}
			if !slices.Equal(numbers, want) || server["applied"] != false {
				t.Errorf("server of the document: got the steps %v and applied %v, want %v and a script that did not run", got, server["applied"], want)
			}
		}
	}
	tests := []struct {
		serverCase
		wantScript string
	}{
		{serverCase{
			name: "a_fresh_tier_1_server", hosts: map[string]standInHost{addressWeb1: freshServer(nil, nil)},
			in:        invocation{args: []string{"server", "setup"}},
			wantClass: exit.ProblemsFound, wantCode: exit.SetupStepsPending,
			wantStderr: []string{"web1 (deploy@192.0.2.11, port 22, SSH profile isolated): steps 1, 2, 3, 4, 6 and 7 pending.", "web1: steps 1, 2, 3, 4, 6 and 7 pending"},
			check:      steps(1, 2, 3, 4, 6, 7),
		}, all},
		{serverCase{
			name: "with_the_step_that_grants_access", hosts: map[string]standInHost{addressWeb1: freshServer(nil, nil)},
			in:        invocation{args: []string{"server", "setup", "--grant-docker-access"}},
			wantClass: exit.ProblemsFound, wantCode: exit.SetupStepsPending,
			check: steps(1, 2, 3, 4, 5, 6, 7),
		}, granting},
		{serverCase{
			// A platform outside Tier 1: steps 5 to 7 only, and Docker is
			// installed by the means of the platform.
			name: "outside_tier_1", hosts: map[string]standInHost{addressWeb1: freshServer([]string{"os debian 13", "os fedora 43"}, nil)},
			in:        invocation{args: []string{"server", "setup", "--grant-docker-access"}},
			wantClass: exit.ProblemsFound, wantCode: exit.SetupStepsPending,
			wantStderr: []string{`web1 is outside Tier 1 (distribution "fedora", version "43"): steps 5 to 7 only; Docker Engine is to be installed by the means of the platform.`},
			check:      steps(5, 6, 7),
		}, later},
		{serverCase{
			// A conflicting package: no installation step, and the command
			// reports what it found.
			name: "a_conflicting_package", hosts: map[string]standInHost{addressWeb1: freshServer([]string{"client no", "package runc 1.1.15\nclient no"}, nil)},
			in:        invocation{args: []string{"server", "setup"}},
			wantClass: exit.ProblemsFound, wantCode: exit.SetupStepsPending,
			wantStderr: []string{"web1 holds packages that conflict with the packages of Docker (runc): no installation step; upgrading or replacing these packages is left to the administrator of the server."},
			check:      steps(6, 7),
		}, script.SetupScript(script.NewSetupSteps(script.SetupDirectory, script.SetupVersion)).Text()},
		{serverCase{
			// The prerequisites of the command: Linux on x86_64 or aarch64.
			name: "another_architecture", hosts: map[string]standInHost{addressWeb1: freshServer([]string{"arch x86_64 kernel", "arch riscv64 kernel"}, nil)},
			in:        invocation{args: []string{"server", "setup"}},
			wantClass: exit.Refused, wantCode: exit.SetupPlatformUnsupported,
			wantStderr: []string{`the architecture is "riscv64", neither x86_64 nor aarch64`},
			check: func(t *testing.T, doc map[string]any) {
				t.Helper()
				if server := serverOf(t, doc); server["outcome"] != "not_started" || server["script"] != nil {
					t.Errorf("server of the document: got %v, want a server that was not started and has no script", server)
				}
			},
		}, ""},
		{serverCase{
			name: "a_server_that_is_not_reached", hosts: map[string]standInHost{addressWeb1: {Connection: standInConnection{Log: "ssh: connect to host 192.0.2.11 port 22: Connection refused\r\n"}}},
			in:        invocation{args: []string{"server", "setup"}},
			wantClass: exit.Refused, wantCode: exit.SSHRefused,
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, golden)
			// Standard output holds the script and nothing else, and no
			// session started the shell as root.
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, tt.hosts)
			got := s.run(invocation{args: tt.in.args, env: isolated()})
			if got.stdout != tt.wantScript {
				t.Errorf("standard output: got %d bytes that begin with %q, want the script of the pending steps, %d bytes", len(got.stdout), firstLines(got.stdout, 3), len(tt.wantScript))
			}
			for _, session := range s.sessions() {
				if session.Command != script.RemoteCommand {
					t.Errorf("remote command of a session: got %q, want the shell of the fixed scripts alone without --apply", session.Command)
				}
			}
		})
	}
}

// firstLines returns the first lines of a text.
func firstLines(text string, count int) string {
	lines := strings.SplitN(text, "\n", count+1)
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "\n")
}

// server setup --apply runs the script of a server as root: through
// "sudo -n" for an account that is not root, and only after a
// confirmation. Where sudo needs a password, nothing is changed and the
// server is not started. Without a terminal and without --yes nothing is
// changed. A declined confirmation changes nothing. With --yes the
// script runs: its lines are shown with the name of the server, a
// refusal and a failure of the script end with exit class 1, and a
// script that does not end within its deadline leaves an outcome that is
// not known, with exit class 5. After the script a new connection is
// opened and the items are evaluated again.
//
// Spec: HST-048
// Spec: HST-046
// Spec: HST-036
// Spec: CLI-014
func TestServerSetup_Apply(t *testing.T) {
	golden := goldenFolder(t, "server-setup")
	rooted := func(setup standInScript) map[string]standInHost {
		return map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{rootProbe: asRoot(), rootSetup: setup})}
	}
	ran := standInScript{Stdout: "step 1: refreshing the package lists\ndone: every step of this script is complete\n"}
	tests := []struct {
		serverCase
		// wantSetup states that the setup script was started as root, and
		// wantSessions the number of connections that were opened.
		wantSetup       bool
		wantConnections int
	}{
		{serverCase{
			name: "sudo_needs_a_password", hosts: map[string]standInHost{addressWeb1: freshServer(nil, nil)},
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Refused, wantCode: exit.SetupRootUnavailable,
			wantStderr: []string{"the account is not root, and a password is needed: sudo -n runs nothing where it would have to ask for one", "sudo: a password is required", "starshift never asks for, accepts, stores or sends a password for sudo"},
			wantStdout: []string{"web1 (deploy@192.0.2.11, port 22, SSH profile isolated): not started (setup.root_unavailable)\n"},
		}, false, 1},
		{serverCase{
			// The login shell of the account finds no sudo (F-968).
			name: "sudo_is_not_installed", hosts: map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{
				rootProbe: {Stderr: "bash: line 1: sudo: command not found\n", Status: 127},
			})},
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Refused, wantCode: exit.SetupRootUnavailable,
			wantStderr: []string{"the account is not root, and sudo is not installed on the server, or the search path of the account does not hold it", "command not found", "the status 127"},
			wantStdout: []string{"): not started (setup.root_unavailable)\n"},
		}, false, 1},
		{serverCase{
			// The implementation of sudo in Rust names an account that no
			// rule permits (F-969).
			name: "no_rule_of_sudo_permits_the_account", hosts: map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{
				rootProbe: {Stderr: "sudo: I'm sorry deploy. I'm afraid I can't do that\n", Status: 1},
			})},
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Refused, wantCode: exit.SetupRootUnavailable,
			wantStderr: []string{"the account is not root, and no rule of sudo permits the account to run the shell as root", "I'm afraid I can't do that"},
		}, false, 1},
		{serverCase{
			// A line that starshift does not know is shown as it is.
			name: "sudo_answers_something_else", hosts: map[string]standInHost{addressWeb1: freshServer(nil, map[string]standInScript{
				rootProbe: {Stderr: "sudo: unable to resolve host web1\nsudo: a terminal is required\n", Status: 1},
			})},
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Refused, wantCode: exit.SetupRootUnavailable,
			wantStderr: []string{"the account is not root, and sudo -n did not start the shell", "unable to resolve host web1"},
		}, false, 1},
		{serverCase{
			name: "no_terminal_and_no_yes", hosts: rooted(ran),
			in:        invocation{args: []string{"server", "setup", "--apply"}},
			wantClass: exit.Refused, wantCode: exit.ConfirmationRequired,
			wantStderr: []string{"Setup script for web1 (deploy@192.0.2.11), steps 1, 2, 3, 4, 6 and 7, to run as root through sudo -n:", "--yes"},
		}, false, 1},
		{serverCase{
			name: "declined", hosts: rooted(ran),
			in:        invocation{args: []string{"server", "setup", "--apply"}, terminal: true, answers: "no\n"},
			wantClass: exit.Refused, wantCode: exit.ConfirmationDeclined,
			wantStderr: []string{"Run the setup script as root on the server web1?"},
		}, false, 1},
		{serverCase{
			name: "confirmed_on_a_terminal", hosts: rooted(ran),
			in: invocation{args: []string{"server", "setup", "--apply"}, terminal: true, answers: "yes\n"},
			// The stand-in answers the second examination as the first: the
			// engine is still missing, so a finding is blocking afterwards.
			wantClass: exit.ProblemsFound, wantCode: exit.FindingsBlocking,
			wantStderr: []string{"web1: step 1: refreshing the package lists", "web1: done: every step of this script is complete", "a finding is still blocking after the steps of the setup"},
			wantStdout: []string{"web1 (deploy@192.0.2.11, port 22, SSH profile isolated): steps 1, 2, 3, 4, 6 and 7 ran\n", "  not ready: 1 blocking finding, 0 warnings\n"},
			check: func(t *testing.T, doc map[string]any) {
				t.Helper()
				if server := serverOf(t, doc); server["applied"] != true || server["outcome"] != "succeeded" || doc["operation"] == nil {
					t.Errorf("document: got the server %v and the operation %v, want a script that ran and an operation identifier", server, doc["operation"])
				}
			},
		}, true, 2},
		{serverCase{
			name: "a_refused_step", hosts: rooted(standInScript{Stdout: "step 1: refreshing the package lists\n", Stderr: "refused: step 1: the installation would upgrade these packages: libc6\n", Status: 82}),
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Failed, wantCode: exit.SetupStepRefused,
			wantStderr: []string{"Cause:     refused: step 1: the installation would upgrade these packages: libc6"},
			wantStdout: []string{"): failed (setup.step_refused)\n"},
		}, true, 2},
		{serverCase{
			name: "a_failed_step", hosts: rooted(standInScript{Stderr: "failed: step 4: Docker Engine does not answer\n", Status: 84}),
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Failed, wantCode: exit.SetupStepFailed,
			wantStderr: []string{"Cause:     failed: step 4: Docker Engine does not answer", "it continues with the pending steps"},
		}, true, 2},
		{serverCase{
			name: "a_script_that_does_not_end", hosts: rooted(standInScript{Hang: true}),
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}, setupLimit: 300 * time.Millisecond},
			wantClass: exit.Partial, wantCode: exit.SetupOutcomeUnknown,
			wantStderr: []string{"the setup script did not end within its deadline of 300ms", "the script may still run on the server"},
			wantStdout: []string{"): unknown (setup.outcome_unknown)\n"},
		}, true, 1},
		{serverCase{
			name: "a_connection_that_ends_while_the_script_runs", hosts: rooted(standInScript{Lost: true}),
			in:        invocation{args: []string{"server", "setup", "--apply", "--yes"}},
			wantClass: exit.Partial, wantCode: exit.SSHConnectionLost,
			wantStderr: []string{"the setup script may still run on the server", "starshift server check --servers web1"},
		}, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.run(t, golden)
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, tt.hosts)
			in := tt.in
			in.env = isolated()
			s.run(in)
			// The shell runs as root for the probe and for the setup script
			// alone, through the one constant command line, and the script
			// that it receives is the one of the pending steps.
			started := false
			for _, session := range s.sessions() {
				switch {
				case session.Command == script.RemoteCommand:
				case session.Command != script.RootCommand:
					t.Errorf("remote command of a session: got %q, want one of the two constant command lines", session.Command)
				case session.Input == script.SessionProbe().Text():
				case strings.HasPrefix(session.Input, "#") && strings.Contains(session.Input, "step_7"):
					started = true
				default:
					t.Errorf("input of a session as root: got a text that begins with %q, want the probe or the setup script", firstLines(session.Input, 2))
				}
			}
			if started != tt.wantSetup {
				t.Errorf("setup script as root: got started %t, want %t", started, tt.wantSetup)
			}
			opened := 0
			for _, start := range s.starts() {
				if slices.Contains(start.Args, "ControlMaster=yes") {
					opened++
				}
			}
			if opened != tt.wantConnections {
				t.Errorf("connections opened: got %d, want %d: one for the examination, and a new one after the script", opened, tt.wantConnections)
			}
		})
	}
}

// What a run of the steps needs and this version does not hold is
// refused before a server is contacted: hook entries at the hook points
// that the command runs, and the option that skips them.
//
// Spec: HST-045
// Spec: HKS-004
func TestServerSetup_NotBuilt(t *testing.T) {
	hooked := oneServerConfiguration + "hooks:\n  finally:\n    - run: ./notify.sh\n"
	tests := []struct {
		name          string
		configuration string
		args          []string
		wantCause     string
	}{
		{"skipped_hook", oneServerConfiguration, []string{"server", "setup", "--apply", "--skip-hook", "finally"}, "--skip-hook: hook entries"},
		{"hook_entries", hooked, []string{"server", "setup", "--apply", "--yes"}, "the key hooks.finally: hook entries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": tt.configuration}, map[string]standInHost{addressWeb1: freshServer(nil, nil)})
			got := s.run(invocation{args: tt.args, env: isolated()})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.SetupNotBuilt) || !strings.Contains(got.stderr, tt.wantCause) {
				t.Errorf("run: got the exit class %d, the code %q and %q, want 4, setup.not_built and the cause %q", got.class, codeOf(got.err), got.stderr, tt.wantCause)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers contacted: got %q, want none", contacted)
			}
		})
	}
	// Without --apply the command runs no hook, and the script is printed.
	s := newSite(t, map[string]string{"starshift.yaml": hooked}, map[string]standInHost{addressWeb1: freshServer(nil, nil)})
	if got := s.run(invocation{args: []string{"server", "setup"}, env: isolated()}); got.class != exit.ProblemsFound || !strings.Contains(got.stdout, "step_7") {
		t.Errorf("server setup without --apply and with hook entries: got the exit class %d, want 7 and the script", got.class)
	}
}
