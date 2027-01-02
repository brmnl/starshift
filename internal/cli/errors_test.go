package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// failure is one invocation that ends with an error.
type failure struct {
	name string
	args []string
	env  map[string]string
	// files holds the files of the directory in which the invocation
	// runs. It is nil for an invocation that reads no file and runs in
	// the directory of the test.
	files map[string]string
	// diagnostics states that the diagnostics of the configuration stand
	// before the error on standard error.
	diagnostics bool
	// ownDocument states that the command writes its own document for
	// the failure, and not one of the kind error.
	ownDocument bool
	// stdoutFailsOnce makes the first write to standard output fail.
	stdoutFailsOnce bool
	// namesRuntime states that the error names a file in the runtime
	// directory of the invocation, which every run creates under a name of
	// its own.
	namesRuntime bool
	// jsonByOption selects the JSON form with --output json. The default
	// is the variable STARSHIFT_OUTPUT, which leaves the command line as
	// it is.
	jsonByOption bool
	// remote states the site of an invocation of a command that contacts
	// servers. Such an invocation runs on the site, with a stand-in for
	// the OpenSSH client, and with the isolated profile unless its
	// variables name another.
	remote *remoteFailure
	// question states that a question stands before the error on
	// standard error.
	question bool
	// impact states that the impact of a confirmation stands before the
	// error on standard error: the scripts that server setup --apply
	// shows before it changes a server.
	impact bool
	// signalled states that the line of a signal stands before the error
	// on standard error.
	signalled bool
	// progress states that the lines of the phases stand before the error.
	progress bool
	// class is the exit class of the command where it is not the class
	// that the error leads to on its own: a command that only reads ends
	// with the class 1 when a server could not be read, whatever the
	// class of the error of that server.
	class    exit.Class
	wantCode exit.Code
}

// remoteFailure is the site of a failure of a command that contacts
// servers.
type remoteFailure struct {
	// configuration is the configuration file, oneServerConfiguration
	// when it is empty, and recorded the content of the project file.
	configuration string
	recorded      string
	// bastion, when it is not nil, is the jump server of web1.
	bastion *standInHost
	// host is what the server web1 does. clientVersion is what the client
	// reports, and noClient removes the client.
	host          standInHost
	clientVersion string
	noClient      bool
	// terminal states that the streams are terminals, and answers holds
	// what is typed.
	terminal bool
	answers  string
	// clock makes the waits of the invocation pass on the clock.
	clock bool
	// limitHeld makes the limit of --timeout pass when the stand-in hangs.
	limitHeld bool
	// signals states the signals that the invocation receives.
	signals *signalPlan
	// prepare changes the site before the invocation runs.
	prepare func(t *testing.T, s *site)
	// setupLimit is the time that the setup script has on the server, the
	// deadline of the requirement when it is zero.
	setupLimit time.Duration
}

// remoteFailures returns invocations of the command server trust that
// reach every place at which a command that contacts servers creates an
// error. Each acts on the one server web1 and writes no notice, so that
// standard error holds the error alone.
func remoteFailures(t *testing.T) []failure {
	t.Helper()
	offered1, offered2 := standInHost{Keys: offered(hostKey(t, 1))}, standInHost{Keys: offered(hostKey(t, 2))}
	said := func(text string) *remoteFailure { return &remoteFailure{host: standInHost{Log: text}} }
	trust := func(options ...string) []string {
		return append([]string{"server", "trust", "--quiet"}, options...)
	}
	withJump := strings.Replace(oneServerConfiguration, "    user: deploy\n", "    user: deploy\n    jump: ops@bastion.example.com\n", 1)
	locks := func(options ...string) []string {
		return append([]string{"lock", "status", "--quiet"}, options...)
	}
	// connection is a server whose shared connection is not opened: the
	// client writes the text. answered is a server whose fixed script
	// answers the line with the status.
	connection := func(text string) *remoteFailure {
		return &remoteFailure{host: standInHost{Connection: standInConnection{Log: text}}}
	}
	answered := func(line string, status int) *remoteFailure {
		return &remoteFailure{host: standInHost{Script: standInScript{Stdout: line, Status: status}}}
	}
	// listing is an invocation of releases, and holding a server whose
	// state directory holds one succeeded record of the release P.
	listing := func(options ...string) []string {
		return append([]string{"releases", "--quiet"}, options...)
	}
	holding := &remoteFailure{host: recording(t, releaseRecord(t, 1, releaseP, state.StatusSucceeded))}
	withIdentity := strings.Replace(oneServerConfiguration, "    user: deploy\n", "    user: deploy\n    identity:\n      file: ~/keys/web1\n", 1)
	withSecret := strings.Replace(oneServerConfiguration, "    user: deploy\n", "    user: deploy\n    identity:\n      secret: deploy_key\n", 1)
	withSecret = strings.Replace(withSecret, "services:", "secrets:\n  deploy_key:\n    environment: DEPLOY_KEY\nservices:", 1)
	return []failure{
		{name: "accept_new_with_replace", args: trust("--accept-new", "--replace"), remote: &remoteFailure{host: offered1}, wantCode: "usage.conflicting_options"},
		{name: "fingerprint_of_another_hash", args: trust("--fingerprint", "MD5:16:27:ac:a5:76:28:2d:36:63:1b:56:4d:eb:df:a6:48"), remote: &remoteFailure{host: offered1}, wantCode: "usage.invalid_value"},
		{name: "server_that_is_not_declared", args: trust("--servers", "wbe1"), remote: &remoteFailure{host: offered1}, wantCode: "usage.unknown_target"},
		{name: "selection_of_exclusions_only", args: trust("--servers=-web1"), remote: &remoteFailure{host: offered1}, wantCode: "usage.empty_selection"},
		{
			name: "known_hosts_of_the_variable_with_a_line_that_is_none", args: trust("--accept-new"), env: map[string]string{"STARSHIFT_KNOWN_HOSTS": "no line\n"},
			remote: &remoteFailure{host: offered1}, wantCode: "usage.invalid_environment_variable",
		},
		{
			name: "isolated_profile_without_an_account", args: trust("--accept-new"),
			remote: &remoteFailure{configuration: strings.Replace(oneServerConfiguration, "    user: deploy\n", "", 1), host: offered1}, wantCode: "config.invalid",
		},
		{name: "client_that_is_missing", args: trust("--accept-new"), remote: &remoteFailure{host: offered1, noClient: true}, wantCode: "ssh.client_missing"},
		{name: "client_that_is_too_old", args: trust("--accept-new"), remote: &remoteFailure{host: offered1, clientVersion: "OpenSSH_8.4p1\n"}, wantCode: "ssh.client_unsupported"},
		{
			name: "runtime_folder_that_is_not_private", args: trust("--accept-new"), wantCode: "runtime.directory",
			remote: &remoteFailure{host: offered1, prepare: func(t *testing.T, s *site) {
				t.Helper()
				folder := filepath.Join(s.runtime, "starshift")
				if err := os.Mkdir(folder, 0o755); err != nil { //nolint:gosec // The folder grants access to others on purpose.
					t.Fatalf("create the folder: got error %v, want none", err)
				}
				if err := os.Chmod(folder, 0o755); err != nil { //nolint:gosec // The folder grants access to others on purpose.
					t.Fatalf("set the mode of the folder: got error %v, want none", err)
				}
			}},
		},
		{
			name: "project_file_that_is_a_folder", args: trust("--accept-new"), wantCode: "trust.file",
			remote: &remoteFailure{host: offered1, prepare: func(_ *testing.T, s *site) { s.write(s.project, ".starshift/known_hosts/keep", "") }},
		},
		{
			name: "lock_of_the_project_file_that_is_held", args: trust("--accept-new"), ownDocument: true, wantCode: "trust.lock",
			remote: &remoteFailure{host: offered1, prepare: func(t *testing.T, s *site) {
				t.Helper()
				t.Cleanup(holdTrustLock(t, s))
			}},
		},
		{name: "jump_server_that_does_not_relay", args: locks(), ownDocument: true, class: exit.Failed, remote: &remoteFailure{configuration: withJump, recorded: knownHostsLine(addressBastion, hostKey(t, 3), ""), bastion: &standInHost{Keys: offered(hostKey(t, 3)), RelayDenied: true}}, wantCode: "ssh.forwarding_denied"},
		{
			name: "server_that_refuses_the_connection", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.refused",
			remote: said("ssh: connect to host 192.0.2.11 port 22: Connection refused\r\n"),
		},
		{
			name: "server_that_does_not_answer", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.timeout",
			remote: said("ssh: connect to host 192.0.2.11 port 22: Connection timed out\r\n"),
		},
		{
			name: "server_that_cannot_be_reached", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.unreachable",
			remote: said("debug1: Connecting to 192.0.2.11 [192.0.2.11] port 22.\r\nssh: connect to host 192.0.2.11 port 22: Network is unreachable\r\n"),
		},
		{
			name: "server_whose_name_does_not_exist", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.name_unresolved",
			remote: said("ssh: Could not resolve hostname 192.0.2.11: Name or service not known\r\n"),
		},
		{
			name: "server_whose_name_is_not_resolved_for_now", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.name_temporary",
			remote: said("ssh: Could not resolve hostname 192.0.2.11: Temporary failure in name resolution\r\n"),
		},
		{
			name: "server_that_closes_the_connection_early", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.closed_early",
			remote: said("kex_exchange_identification: Connection closed by remote host\r\nConnection closed by 192.0.2.11 port 22\r\n"),
		},
		{
			name: "client_that_fails_with_another_text", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.unclassified",
			remote: said("ssh: something that no version of the client is known to print\r\n"),
		},
		{
			name: "limit_of_the_invocation", args: trust("--accept-new", "--timeout", "1s"), ownDocument: true, wantCode: "timeout.invocation",
			remote: &remoteFailure{host: standInHost{Hang: true}, clock: true, limitHeld: true},
		},
		{
			name: "signal_while_the_server_is_contacted", args: trust("--accept-new"), ownDocument: true, signalled: true, wantCode: "interrupted.signal",
			remote: &remoteFailure{host: standInHost{Hang: true}, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}}},
		},
		{
			name: "signal_before_the_server_is_contacted", args: trust("--accept-new"), signalled: true, wantCode: "interrupted.signal",
			remote: &remoteFailure{host: standInHost{Hang: true}, signals: &signalPlan{at: whenVariableRead, send: []os.Signal{syscall.SIGINT}}},
		},
		{
			name: "changed_key_without_replace", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.host_key_changed",
			remote: &remoteFailure{host: offered2, recorded: knownHostsLine(addressWeb1, hostKey(t, 1), "web1")},
		},
		{name: "new_server_without_a_terminal", args: trust(), ownDocument: true, remote: &remoteFailure{host: offered1}, wantCode: "confirmation.required"},
		{
			name: "new_server_and_an_answer_that_is_not_yes", args: trust("--no-color"), ownDocument: true, question: true, wantCode: "confirmation.declined",
			remote: &remoteFailure{host: offered1, terminal: true, answers: "no\n"},
		},
		{
			name: "fingerprint_that_matches_no_key", args: trust("--fingerprint", hostKey(t, 2).Fingerprint()), ownDocument: true, wantCode: "trust.fingerprint_mismatch",
			remote: &remoteFailure{host: offered1},
		},
		{
			name: "offered_key_that_a_trust_source_revokes", args: trust("--accept-new"), ownDocument: true, wantCode: "ssh.host_key_revoked",
			remote: &remoteFailure{host: offered1, recorded: "@revoked " + knownHostsLine("*", hostKey(t, 1), "")},
		},
		{
			name: "certificate_authority_for_a_server_without_a_key", args: trust("--accept-new"), ownDocument: true, wantCode: "trust.certificate_authority",
			remote: &remoteFailure{host: offered1, recorded: "@cert-authority " + knownHostsLine("192.0.2.*", hostKey(t, 7), "")},
		},
		{
			name: "program_for_known_host_keys_in_the_configuration_of_the_operator", args: trust("--accept-new"), env: map[string]string{"STARSHIFT_SSH_PROFILE": "operator"},
			ownDocument: true, wantCode: "trust.known_hosts_command",
			remote: &remoteFailure{host: offered1, prepare: func(_ *testing.T, s *site) {
				s.behave(standInBehaviour{
					Version: clientVersion, Hosts: map[string]standInHost{addressWeb1: offered1},
					KnownHosts: "globalknownhostsfile none\nuserknownhostsfile none\nknownhostscommand /usr/local/bin/host-keys %H\n",
				})
			}},
		},
		{
			name: "known_hosts_file_of_the_operator_that_is_a_folder", args: trust("--accept-new"), env: map[string]string{"STARSHIFT_SSH_PROFILE": "operator"},
			ownDocument: true, wantCode: "trust.source_unreadable",
			remote: &remoteFailure{host: offered1, prepare: func(_ *testing.T, s *site) {
				s.write(s.home, "keys/known_hosts/keep", "")
				s.behave(standInBehaviour{
					Version: clientVersion, Hosts: map[string]standInHost{addressWeb1: offered1},
					KnownHosts: "globalknownhostsfile none\nuserknownhostsfile " + filepath.Join(s.home, "keys", "known_hosts") + "\n",
				})
			}},
		},
		// The failures of a command that authenticates to its server and
		// runs a fixed script there. The command only reads: it ends with
		// the class 1 when its one server could not be read.
		{
			name: "server_that_accepts_no_identity", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.authentication",
			remote: connection("deploy@192.0.2.11: Permission denied (publickey).\r\n"),
		},
		{
			name: "control_socket_that_cannot_be_created", args: locks(), ownDocument: true, namesRuntime: true, class: exit.Failed, wantCode: "ssh.control_socket",
			remote: connection("unix_listener: cannot bind to path c1.Vd3qmwmB4PvKyzYJ: No space left on device\r\n"),
		},
		{
			name: "host_key_that_no_trust_source_holds", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.host_key_unknown",
			remote: connection("debug1: Server host key: ssh-ed25519 " + hostKey(t, 1).Fingerprint() + "\r\n" +
				"No ED25519 host key is known for 192.0.2.11 and you have requested strict checking.\r\nHost key verification failed.\r\n"),
		},
		{
			name: "host_key_that_is_revoked", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.host_key_revoked",
			remote: connection("debug1: Server host key: ssh-ed25519 " + hostKey(t, 1).Fingerprint() + "\r\n" +
				"Host key ED25519 " + hostKey(t, 1).Fingerprint() + " revoked by file known_hosts\r\n" +
				"Error: host key 192.0.2.11 is marked as revoked\r\nHost key verification failed.\r\n"),
		},
		{
			name: "connection_that_ends_while_a_script_runs", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.connection_lost",
			remote: &remoteFailure{host: standInHost{Script: standInScript{Lost: true}}},
		},
		{
			name: "session_that_the_server_refuses", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.session_limit",
			remote: &remoteFailure{host: standInHost{Script: standInScript{Log: "mux_client_request_session: session request failed: Session open refused by peer\r\n"}}},
		},
		{
			name: "identity_that_another_configuration_file_adds", args: locks(), env: map[string]string{"STARSHIFT_SSH_PROFILE": "operator"},
			ownDocument: true, class: exit.Failed, wantCode: "ssh.identity_conflict",
			remote: &remoteFailure{
				configuration: withIdentity, host: standInHost{Effective: "identityfile ~/.ssh/id_ed25519\n"},
				prepare: func(_ *testing.T, s *site) { s.write(s.home, "keys/web1", "") },
			},
		},
		{
			name: "account_root_that_the_configuration_does_not_name", args: locks(), env: map[string]string{"STARSHIFT_SSH_PROFILE": "operator"},
			ownDocument: true, class: exit.Failed, wantCode: "ssh.implicit_root",
			remote: &remoteFailure{
				configuration: strings.Replace(oneServerConfiguration, "    user: deploy\n", "", 1),
				host:          standInHost{Effective: "user root\n"},
			},
		},
		{
			name: "identity_file_that_is_a_directory", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.identity_unusable",
			remote: &remoteFailure{configuration: withIdentity, prepare: func(_ *testing.T, s *site) { s.write(s.home, "keys/web1/keep", "") }},
		},
		{
			name: "identity_file_that_does_not_exist", args: locks(), wantCode: "config.invalid",
			remote: &remoteFailure{configuration: withIdentity},
		},
		{
			name: "identity_from_a_secret", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "ssh.identity_secret_unsupported",
			remote: &remoteFailure{configuration: withSecret},
		},
		{
			name: "server_without_a_state_directory", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "state.directory_missing",
			remote: answered("starshift missing\n", 91),
		},
		{
			name: "status_of_a_server_without_an_engine", args: []string{"status", "--quiet"}, ownDocument: true, wantCode: "status.unobserved",
			remote: &remoteFailure{host: recording(t)},
		},
		{
			name: "logs_of_a_server_without_an_engine", args: []string{"logs", "--quiet"}, wantCode: "logs.read_failed",
			remote: &remoteFailure{host: recording(t)},
		},
		{
			name: "kept_log_tail_that_no_server_has", args: []string{"logs", "web", "--kept", "--quiet"}, wantCode: "logs.no_kept_tail",
			remote: &remoteFailure{host: recording(t)},
		},
		{
			name: "state_directory_that_is_a_symbolic_link", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "state.directory_unusable",
			remote: answered("starshift refused root\n", 82),
		},
		{
			name: "lock_that_is_being_taken_while_it_is_read", args: locks(), ownDocument: true, class: exit.Failed, wantCode: "lock.status_busy",
			remote: answered("starshift step-lock-busy 2\n", 81),
		},
		{
			name: "fixed_script_that_fails", args: locks(), ownDocument: true, wantCode: "state.read_failed",
			remote: answered("starshift failed flock\n", 84),
		},
		{
			name: "signal_while_a_connection_is_opened", args: locks(), ownDocument: true, signalled: true, wantCode: "interrupted.signal",
			remote: &remoteFailure{
				host:    standInHost{Connection: standInConnection{Hang: true}},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
		},
		{
			name: "limit_of_the_invocation_while_a_script_runs", args: locks("--timeout", "1s"), ownDocument: true, wantCode: "timeout.invocation",
			remote: &remoteFailure{host: standInHost{Script: standInScript{Hang: true}}, clock: true, limitHeld: true},
		},
		{name: "release_identifier_that_has_not_its_form", args: listing("3f9a1c2b"), remote: holding, wantCode: "usage.invalid_value"},
		{name: "limit_of_releases_that_is_zero", args: listing("--limit", "0"), remote: holding, wantCode: "usage.invalid_value"},
		{name: "release_that_no_server_records", args: listing(releaseQ), remote: holding, ownDocument: true, wantCode: "release.not_recorded"},
		{
			name: "releases_of_a_server_that_cannot_be_reached", args: listing(), ownDocument: true, class: exit.Failed, wantCode: "ssh.unreachable",
			remote: connection("ssh: connect to host 192.0.2.11 port 22: Network is unreachable\r\n"),
		},
		{
			name: "releases_of_a_server_without_a_state_directory", args: listing(), ownDocument: true, class: exit.Failed, wantCode: "state.directory_missing",
			remote: &remoteFailure{host: standInHost{NoStateDirectory: true}},
		},
		{
			name: "releases_of_a_state_directory_that_is_a_symbolic_link", args: listing(), ownDocument: true, class: exit.Failed, wantCode: "state.directory_unusable",
			remote: &remoteFailure{host: standInHost{StateLink: true}},
		},
		{
			name: "releases_of_a_directory_of_records_that_is_a_symbolic_link", args: listing(), ownDocument: true, class: exit.Failed, wantCode: "state.directory_unusable",
			remote: answered("starshift refused directory 4\n", 82),
		},
		{
			name: "releases_of_a_fixed_script_that_fails", args: listing(), ownDocument: true, wantCode: "state.read_failed",
			remote: answered("starshift failed open\n", 84),
		},
		{
			name: "releases_of_a_connection_that_ends_while_a_script_runs", args: listing(), ownDocument: true, class: exit.Failed, wantCode: "ssh.connection_lost",
			remote: &remoteFailure{host: standInHost{Script: standInScript{Lost: true}}},
		},
		{
			name: "signal_while_release_records_are_read", args: listing(), ownDocument: true, signalled: true, wantCode: "interrupted.signal",
			remote: &remoteFailure{
				host:    standInHost{Script: standInScript{Hang: true}},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
		},
		{
			name: "limit_of_the_invocation_while_release_records_are_read", args: listing("--timeout", "1s"), ownDocument: true, wantCode: "timeout.invocation",
			remote: &remoteFailure{host: standInHost{Script: standInScript{Hang: true}}, clock: true, limitHeld: true},
		},
	}
}

// failures returns invocations that reach every place at which the program
// creates an error.
func failures() []failure {
	return []failure{
		{name: "no_command", args: nil, wantCode: "usage.missing_command"},
		{
			name: "deploy_that_builds_without_docker", args: []string{"deploy"}, progress: true, wantCode: "build.prerequisite_missing",
			remote: &remoteFailure{configuration: strings.Replace(oneServerConfiguration, "image: registry.example.com/myapp/web", "image: myapp/web", 1) + "registry:\n  transfer:\n    image: registry@sha256:" + strings.Repeat("a", 64) + "\n"},
		},
		{name: "build_with_a_skipped_hook", args: []string{"build", "--skip-hook", "pre-build"}, wantCode: "build.not_built", remote: &remoteFailure{configuration: oneServerConfiguration}},
		{name: "deploy_with_a_dry_run_that_reads_servers", args: []string{"deploy", "--version", "1.4.0", "--dry-run"}, wantCode: "deploy.not_built"},
		{name: "server_setup_with_a_skipped_hook", args: []string{"server", "setup", "--apply", "--skip-hook", "finally"}, wantCode: "setup.not_built"},
		{name: "run_detached", args: []string{"run", "migrate", "--detach"}, wantCode: "run.not_built"},
		{name: "exec_with_a_terminal", args: []string{"exec", "web", "--tty", "--", "sh"}, wantCode: "exec.not_built"},
		{
			name: "exec_without_one_of_several_servers", args: []string{"exec", "web", "--", "true"}, wantCode: "usage.server_required",
			remote: &remoteFailure{configuration: runConfiguration},
		},
		{
			name: "exec_in_a_disabled_service", args: []string{"exec", "web", "--", "true"}, wantCode: "service.disabled",
			remote: &remoteFailure{configuration: oneServerConfiguration + "    enabled: false\n"},
		},
		{name: "run_without_a_task_or_a_service", args: []string{"run"}, wantCode: "usage.missing_argument"},
		{name: "rollback_with_a_dry_run", args: []string{"rollback", "--dry-run"}, wantCode: "rollback.not_built"},
		{name: "recover_without_an_option", args: []string{"recover"}, wantCode: "recover.not_built"},
		{name: "remove_with_a_skipped_hook", args: []string{"remove", "--skip-hook", "finally"}, wantCode: "remove.not_built"},
		{name: "volume_of_the_ingress", args: []string{"volume", "remove", "--ingress"}, wantCode: "volume.not_built"},
		{name: "service_stop_with_a_skipped_hook", args: []string{"service", "stop", "web", "--skip-hook", "finally"}, wantCode: "service.not_built"},
		{
			name: "service_stop_of_a_disabled_service", args: []string{"service", "stop", "web"}, wantCode: "service.disabled",
			remote: &remoteFailure{configuration: oneServerConfiguration + "    enabled: false\n"},
		},
		{name: "prune_with_a_skipped_hook", args: []string{"prune", "--skip-hook", "finally"}, wantCode: "prune.not_built"},
		{name: "deploy_offline_without_a_dry_run", args: []string{"deploy", "--version", "1.4.0", "--offline"}, wantCode: "usage.conflicting_options"},
		{name: "unknown_command", args: []string{"plan"}, wantCode: "usage.unknown_command"},
		{name: "unknown_command_with_a_close_name", args: []string{"versoin"}, wantCode: "usage.unknown_command"},
		{name: "unknown_option", args: []string{"version", "--all"}, wantCode: "usage.unknown_option"},
		{name: "unknown_option_with_a_close_name", args: []string{"version", "--shrot"}, wantCode: "usage.unknown_option"},
		{name: "unknown_short_form", args: []string{"version", "-x"}, wantCode: "usage.unknown_option"},
		{name: "option_of_a_command_before_the_command", args: []string{"--short", "version"}, wantCode: "usage.unknown_option"},
		{name: "missing_value", args: []string{"version", "--output"}, wantCode: "usage.invalid_value"},
		{name: "invalid_value", args: []string{"version", "--output", "xml"}, wantCode: "usage.invalid_value"},
		{name: "value_for_a_switch", args: []string{"version", "--short=1"}, wantCode: "usage.invalid_value"},
		{name: "argument_that_the_command_does_not_take", args: []string{"version", "extra"}, wantCode: "usage.unexpected_argument"},
		{name: "different_values", args: []string{"version", "--output", "text", "--output", "json"}, wantCode: "usage.conflicting_options"},
		{name: "quiet_with_verbose", args: []string{"version", "--quiet", "--verbose"}, wantCode: "usage.conflicting_options"},
		{name: "short_with_json", args: []string{"version", "--short", "--output", "json"}, wantCode: "usage.conflicting_options"},
		{name: "option_that_does_not_apply", args: []string{"version", "--servers", "web-1"}, wantCode: "usage.option_not_applicable"},
		{name: "invalid_environment_variable", args: []string{"version"}, env: map[string]string{"STARSHIFT_OUTPUT": "xml"}, jsonByOption: true, wantCode: "usage.invalid_environment_variable"},
		{name: "invalid_environment_variable_of_a_setting_that_the_command_does_not_use", args: []string{"version"}, env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, wantCode: "usage.invalid_environment_variable"},
		{name: "result_that_cannot_be_written", args: []string{"version"}, stdoutFailsOnce: true, wantCode: "output.not_written"},
		{name: "no_subcommand", args: []string{"config"}, wantCode: "usage.missing_command"},
		{name: "unknown_subcommand", args: []string{"config", "print"}, wantCode: "usage.unknown_command"},
		{name: "unknown_subcommand_with_a_close_name", args: []string{"config", "vlidate"}, wantCode: "usage.unknown_command"},
		{name: "unknown_option_of_a_subcommand", args: []string{"config", "validate", "--strikt"}, wantCode: "usage.unknown_option"},
		{name: "option_of_a_subcommand_before_it", args: []string{"config", "--strict", "validate"}, wantCode: "usage.unknown_option"},
		{name: "argument_that_a_subcommand_does_not_take", args: []string{"config", "validate", "starshift.yaml"}, wantCode: "usage.unexpected_argument"},
		{name: "option_that_does_not_apply_to_a_subcommand", args: []string{"config", "validate", "--servers", "web-1"}, wantCode: "usage.option_not_applicable"},
		{name: "no_configuration_file", args: []string{"config", "validate"}, files: map[string]string{}, wantCode: "config.not_found"},
		{
			name: "ambiguous_configuration_file", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": validConfiguration, "starshift.yml": validConfiguration}, wantCode: "config.ambiguous",
		},
		{
			name: "configuration_file_that_does_not_exist", args: []string{"config", "validate", "--config", "missing.yaml"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.not_found",
		},
		{
			name: "configuration_file_named_by_the_variable_that_does_not_exist", args: []string{"config", "validate"}, env: map[string]string{"STARSHIFT_CONFIG": "missing.yaml"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.not_found",
		},
		{
			name: "empty_path_of_the_configuration_file", args: []string{"config", "validate", "--config="},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.not_found",
		},
		{
			name: "file_to_create_that_exists", args: []string{"init", "--project", "app"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.exists",
		},
		{
			name: "file_to_create_in_a_directory_that_does_not_exist", args: []string{"init", "--project", "app", "--config", "missing/app.yaml"},
			files: map[string]string{}, wantCode: "config.write_failed",
		},
		{
			name: "directory_as_the_configuration_file", args: []string{"config", "validate", "--config", "."},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "config.unreadable",
		},
		{
			name: "template_with_an_error", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml.tmpl": "{{ exec \"id\" }}\n"}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "configuration_that_is_not_valid", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": brokenConfiguration}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "configuration_with_a_variable_that_is_not_set", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "configuration_with_a_warning_and_strict", args: []string{"config", "validate", "--strict", "--allow-unset"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, ownDocument: true, wantCode: "config.invalid",
		},
		{
			name: "format_version_that_is_not_supported", args: []string{"config", "validate"},
			files: map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"}, diagnostics: true, ownDocument: true, wantCode: "config.unsupported_version",
		},
		{
			name: "environment_that_is_not_declared", args: []string{"config", "validate", "--environment", "qa"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "usage.unknown_environment",
		},
		{name: "more_arguments_than_a_subcommand_takes", args: []string{"config", "show", "servers", "services"}, wantCode: "usage.unexpected_argument"},
		{name: "no_configuration_file_to_show", args: []string{"config", "show"}, files: map[string]string{}, wantCode: "config.not_found"},
		{
			name: "configuration_to_show_that_is_not_valid", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": brokenConfiguration}, diagnostics: true, wantCode: "config.invalid",
		},
		{
			name: "environment_to_show_with_a_variable_that_is_not_set", args: []string{"config", "show", "--environment", "production"},
			files: map[string]string{"starshift.yaml": productionVariable}, diagnostics: true, wantCode: "config.invalid",
		},
		{
			name: "format_version_to_show_that_is_not_supported", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"}, diagnostics: true, wantCode: "config.unsupported_version",
		},
		{
			name: "no_environment_selected", args: []string{"config", "show"},
			files: map[string]string{"starshift.yaml": productionVariable}, wantCode: "usage.environment_required",
		},
		{
			name: "environment_to_show_that_is_not_declared", args: []string{"config", "show", "--environment", "qa"},
			files: map[string]string{"starshift.yaml": productionVariable}, wantCode: "usage.unknown_environment",
		},
		{
			name: "key_path_that_does_not_exist", args: []string{"config", "show", "services.wbe"},
			files: map[string]string{"starshift.yaml": validConfiguration}, wantCode: "usage.invalid_value",
		},
		{
			// The environment of the run holds no search path, so no client
			// is found, and the directory holds no configuration file.
			name: "blocking_findings_of_doctor", args: []string{"doctor"},
			files: map[string]string{}, ownDocument: true, wantCode: "findings.blocking",
		},
	}
}

// enter makes the directory with the files of the invocation the current
// working directory of the test. The runs of one invocation share the
// directory, so that they name the same paths. For an invocation of a
// command that contacts servers it creates the site and returns it.
func (f failure) enter(t *testing.T) *site {
	t.Helper()
	if f.remote == nil {
		if f.files != nil {
			enter(t, f.files)
		}
		return nil
	}
	configuration := f.remote.configuration
	if configuration == "" {
		configuration = oneServerConfiguration
	}
	files := map[string]string{"starshift.yaml": configuration}
	if f.remote.recorded != "" {
		files[".starshift/known_hosts"] = f.remote.recorded
	}
	hosts := map[string]standInHost{addressWeb1: f.remote.host}
	if f.remote.bastion != nil {
		hosts[addressBastion] = *f.remote.bastion
	}
	s := newSite(t, files, hosts)
	if f.remote.clientVersion != "" {
		s.behave(standInBehaviour{Version: f.remote.clientVersion, Hosts: map[string]standInHost{addressWeb1: f.remote.host}})
	}
	if f.remote.noClient {
		s.withoutClient()
	}
	if f.remote.prepare != nil {
		f.remote.prepare(t, s)
	}
	return s
}

// diagnosticLines matches the lines that stand before an error of the
// configuration on standard error: one for each diagnostic, and the
// summary line.
func diagnosticLines() *regexp.Regexp {
	return regexp.MustCompile(`^(?:[^\n:]+(?::[0-9]+){0,2}: (?:error|warning): [^\n]+\n)+[0-9]+ errors?, [0-9]+ warnings?\n$`)
}

// run runs the invocation, with text output or with JSON output. The
// site is the one that enter returned.
func (f failure) run(t *testing.T, s *site, asJSON bool) result {
	t.Helper()
	env := maps.Clone(f.env)
	if env == nil {
		env = map[string]string{}
	}
	args := f.args
	switch {
	case asJSON && f.jsonByOption:
		args = slices.Concat([]string{"--output", "json"}, args)
	case asJSON:
		env["STARSHIFT_OUTPUT"] = "json"
	}
	var stdout standardOutput = &bytes.Buffer{}
	if f.stdoutFailsOnce {
		stdout = &failsOnce{}
	}
	if s == nil {
		return runTo(t, env, stdout, args...)
	}
	if _, named := env["STARSHIFT_SSH_PROFILE"]; !named {
		env["STARSHIFT_SSH_PROFILE"] = "isolated"
	}
	return s.runTo(invocation{args: args, env: env, terminal: f.remote.terminal, answers: f.remote.answers, clock: f.remote.clock, limitHeld: f.remote.limitHeld, signals: f.remote.signals, setupLimit: f.remote.setupLimit}, stdout)
}

// failsOnce is a standard output whose first write fails.
type failsOnce struct {
	bytes.Buffer
	failed bool
}

func (w *failsOnce) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, os.ErrClosed
	}
	return w.Buffer.Write(p)
}

// layout returns the text form of an error from its JSON form, in the
// layout of the example of the specification.
func layout(t *testing.T, element map[string]any) string {
	t.Helper()
	text := func(object map[string]any, member string) string {
		value, ok := object[member].(string)
		if !ok {
			t.Fatalf("member %s: got %v, want a string", member, object[member])
		}
		return value
	}
	var b strings.Builder
	b.WriteString("Error: " + text(element, "message") + " (" + text(element, "code") + ")\n")

	scope, ok := element["scope"].(map[string]any)
	if !ok || len(scope) != 5 {
		t.Fatalf("member scope: got %v, want an object with 5 members", element["scope"])
	}
	var parts []string
	for _, member := range []string{"server", "service", "release", "operation", "phase"} {
		value, present := scope[member]
		if !present {
			t.Fatalf("member scope.%s: got none, want a string or null", member)
		}
		if value != nil {
			parts = append(parts, member+" "+text(scope, member))
		}
	}
	if len(parts) > 0 {
		b.WriteString("  Scope:     " + strings.Join(parts, ", ") + "\n")
	}
	b.WriteString("  Cause:     " + text(element, "cause") + "\n")

	observed, ok := element["observed"].(map[string]any)
	if !ok {
		t.Fatalf("member observed: got %v, want an object", element["observed"])
	}
	b.WriteString("  Observed:  " + text(observed, "summary") + "\n")

	next, ok := element["next"].([]any)
	if !ok {
		t.Fatalf("member next: got %v, want a list", element["next"])
	}
	for i, entry := range next {
		action, ok := entry.(map[string]any)
		if !ok || len(action) != 2 {
			t.Fatalf("entry of next: got %v, want an object with action and command", entry)
		}
		label := "  Next:      "
		if i > 0 {
			label = "             "
		}
		b.WriteString(label + text(action, "action") + "\n")
		command, present := action["command"]
		if !present {
			t.Fatalf("member command of an entry of next: got none, want a string or null")
		}
		if command != nil {
			b.WriteString("               " + text(action, "command") + "\n")
		}
	}
	return b.String()
}

// Spec: CLI-030
// Spec: CLI-031
func TestEveryErrorIsComplete(t *testing.T) {
	form := regexp.MustCompile(`^[a-z][a-z_]*\.[a-z][a-z_]*$`)
	reported := map[exit.Code]bool{}
	for _, f := range slices.Concat(failures(), remoteFailures(t), setupFailures()) {
		t.Run(f.name, func(t *testing.T) {
			s := f.enter(t)
			asText, asJSON := f.run(t, s, false), f.run(t, s, true)
			if asText.err == nil || asJSON.err == nil {
				t.Fatalf("Run: got the errors %v and %v, want an error with text output and with JSON output", asText.err, asJSON.err)
			}
			e := structured(asText.err)
			reported[e.Code] = true

			if e.Code != f.wantCode {
				t.Errorf("code: got %q, want %q", e.Code, f.wantCode)
			}
			if !form.MatchString(string(e.Code)) {
				t.Errorf("code: got %q, want the form <area>.<condition>", e.Code)
			}
			declaration, declared := exit.LookupCode(e.Code)
			if !declared {
				t.Errorf("code: got %q, which is not declared, want a declared code", e.Code)
			}
			wantClass := e.Class
			if f.class != exit.Success {
				wantClass = f.class
			}
			if !slices.Contains(declaration.Classes, e.Class) || asText.class != wantClass {
				t.Errorf("class: got %d with the exit class %d, want one of the declared classes %v, and the exit class %d", e.Class, asText.class, declaration.Classes, wantClass)
			}
			if e.Message == "" || e.Cause == "" || e.Observed == "" {
				t.Errorf("message, cause and observed state: got %q, %q and %q, want none empty", e.Message, e.Cause, e.Observed)
			}
			if len(e.Next) == 0 {
				t.Errorf("next actions: got none, want one or more")
			}
			for _, next := range e.Next {
				if next.Action == "" {
					t.Errorf("next action: got an entry without a sentence, want one in %v", e.Next)
				}
			}

			// The JSON form holds the same error, and the text form shows
			// every member of it.
			doc := decode(t, asJSON.stdout)
			if isError := doc["schema"] == "error/v1"; isError == f.ownDocument {
				t.Errorf("schema of the document: got %v, want the kind error exactly for a failure before the document of the command: %t", doc["schema"], !f.ownDocument)
			}
			if doc["exit_class"] != float64(asJSON.class) || asJSON.class != asText.class {
				t.Errorf("exit class: got %v in the document, %d with JSON output and %d with text output, want the same", doc["exit_class"], asJSON.class, asText.class)
			}
			errs, _ := doc["errors"].([]any)
			if len(errs) != 1 {
				t.Fatalf("errors of the document: got %d entries, want 1", len(errs))
			}
			element, ok := errs[0].(map[string]any)
			if !ok || len(element) != 7 {
				t.Fatalf("error of the document: got %v, want an object with the 7 fields of a structured error", errs[0])
			}
			if element["class"] != float64(e.Class) || element["code"] != string(e.Code) {
				t.Errorf("class and code of the document: got %v and %v, want %d and %q", element["class"], element["code"], e.Class, e.Code)
			}
			want := layout(t, element)
			if e.Class == exit.Usage {
				want += "Usage: " + synopsisOf(f.args) + "\n"
			}
			before, isLast := strings.CutSuffix(asJSON.stderr, want)
			switch {
			case f.signalled:
				if !isLast || before != signalLine("SIGINT") {
					t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the line of the signal", asJSON.stderr, want)
				}
			case f.progress:
				if !isLast || !strings.Contains(before, "validate: done") || strings.Contains(before, "build: started") {
					t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the lines of the phase validate", asJSON.stderr, want)
				}
			case f.impact:
				// The impact is written at every verbosity, before the error.
				if !isLast || !strings.HasPrefix(before, "Project myapp, environment default.\nSetup script for web1 (deploy@192.0.2.11)") {
					t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the impact of the confirmation", asJSON.stderr, want)
				}
			case f.question:
				// The question ends with the words that name the answer.
				if !isLast || !strings.HasSuffix(before, "? Type \"yes\" to confirm: ") {
					t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the question", asJSON.stderr, want)
				}
			case !isLast || (before != "") != f.diagnostics || (before != "" && !diagnosticLines().MatchString(before)):
				t.Errorf("standard error with JSON output:\n got %q\nwant the content of the document, %q, after the diagnostics of the configuration: %t", asJSON.stderr, want, f.diagnostics)
			}
			// A write that fails is another write in each form, so the
			// cause of that failure differs between the two, and so does
			// the name of a runtime directory.
			if !f.stdoutFailsOnce && !f.namesRuntime && asText.stderr != asJSON.stderr {
				t.Errorf("standard error with text output:\n got %q\nwant the same as with JSON output, %q", asText.stderr, asJSON.stderr)
			}
		})
	}
	// No command line reaches an internal error on purpose: any error that
	// is not a structured one is reported as one, with every field.
	internal := structured(errors.New("unexpected"))
	reported[internal.Code] = true
	if internal.Class != exit.Failed || internal.Message == "" || internal.Cause != "unexpected" || internal.Observed == "" || len(internal.Next) == 0 {
		t.Errorf("internal error: got %+v, want the class 1 and every field", internal)
	}
	waiting := notYetReachable()
	withEngine := reportedWithAnEngine()
	for _, declaration := range exit.Codes() {
		t.Run("reported_"+string(declaration.Code), func(t *testing.T) {
			issue, waits := waiting[declaration.Code]
			_, needsEngine := withEngine[declaration.Code]
			switch {
			case waits && reported[declaration.Code]:
				t.Errorf("failures that report %q: got one, want the code removed from the list of codes that no command reaches yet (%s)", declaration.Code, issue)
			case needsEngine && (waits || reported[declaration.Code]):
				t.Errorf("failures that report %q: got one, or an entry in the list of codes that no command reaches yet, want the code removed from the list of codes that need an engine", declaration.Code)
			case !waits && !needsEngine && !reported[declaration.Code]:
				t.Errorf("failures that report %q: got none, want one or more in the test", declaration.Code)
			}
		})
	}
	for code, test := range withEngine {
		t.Run("with_an_engine_"+string(code), func(t *testing.T) {
			if _, declared := exit.LookupCode(code); !declared {
				t.Errorf("code %q of the list of codes that need an engine: got no declaration, want the entry removed", code)
			}
			// The test that reports the code is declared in a file of this
			// package with the build tag of the integration tests, and
			// names the code.
			found := false
			files, err := filepath.Glob("integration_*_test.go")
			if err != nil {
				t.Fatalf("list the integration tests: got error %v, want none", err)
			}
			for _, file := range files {
				content, err := os.ReadFile(file) //nolint:gosec // a source file of this package
				if err != nil {
					t.Fatalf("read %s: got error %v, want none", file, err)
				}
				found = found || (strings.Contains(string(content), "func "+test+"(t *testing.T)") && strings.Contains(string(content), `"`+string(code)+`"`))
			}
			if !found {
				t.Errorf("integration test of %q: got no test %s that names the code, want one", code, test)
			}
		})
	}
	for code, issue := range waiting {
		t.Run("waiting_"+string(code), func(t *testing.T) {
			if _, declared := exit.LookupCode(code); !declared {
				t.Errorf("code %q of the list of codes that no command reaches yet: got no declaration, want the entry removed", code)
			}
			if !regexp.MustCompile(`^#[1-9][0-9]*$`).MatchString(issue) {
				t.Errorf("issue of %q: got %q, want the number of the issue that makes the code reachable", code, issue)
			}
		})
	}
}

// reportedWithAnEngine returns the declared codes that a command reports
// only for a server whose Docker Engine answers, which the stand-in of
// this file does not provide, each with the integration test of this
// package that reports it against a test server. A code of this list has
// no failure in this file and no entry in the list of codes that no
// command reaches yet.
func reportedWithAnEngine() map[exit.Code]string {
	const statusAndLogs = "TestIntegrationStatusLogsAndRemove"
	const withoutRegistry = "TestIntegrationDeployWithoutRegistry"
	const withRegistry = "TestIntegrationDeployWithRegistry"
	const statefulService = "TestIntegrationStatefulService"
	const volumeRemove = "TestIntegrationVolumeRemove"
	return map[exit.Code]string{
		exit.VolumeBindMount:    volumeRemove,
		exit.VolumeExternal:     volumeRemove,
		exit.VolumeForeign:      volumeRemove,
		exit.VolumeInUse:        volumeRemove,
		exit.VolumeNotFound:     volumeRemove,
		exit.StatusProblems:     statusAndLogs,
		exit.LogsNoContainer:    statusAndLogs,
		exit.LogsConnectionLost: statusAndLogs,
		exit.UsageFollowLimit:   statusAndLogs,
		// The server answers and has no ingress.
		exit.IngressNotInstalled: "TestIntegrationIngress",
		// A deployment that builds reports these codes once the docker
		// program of the operator machine answers, or from the preflight
		// phase on a server whose engine answers.
		exit.BuildFailed:          withoutRegistry,
		exit.BuildSourceRefused:   withoutRegistry,
		exit.TransferFailed:       withoutRegistry,
		exit.ImageDeliveryRefused: withoutRegistry,
		// A run that publishes to a registry reports these codes once the
		// docker program of the operator machine answers.
		exit.BuildVersionPublished: withRegistry,
		exit.PublishFailed:         withRegistry,
		exit.PublishTagConflict:    withRegistry,
		// A deployment reads what an image declares from a server whose
		// engine holds it.
		exit.VolumePathNotCovered: statefulService,
		// A first creation searches the other servers of the inventory,
		// whose engines answer.
		exit.ServiceOnAnotherServer: statefulService,
	}
}

// notYetReachable returns the declared codes that no command line of
// this file reaches, each with the issue whose work makes it reachable. A
// package can report a condition before a command uses the package, and a
// command can report a condition only for a server whose engine answers,
// which the stand-in of this file does not provide. The list only
// shrinks: the test fails when a listed code is reported by a failure of
// this file, and when a listed code is no longer declared. A code that is
// not listed needs a failure that reports it.
func notYetReachable() map[exit.Code]string {
	return map[exit.Code]string{
		// internal/state reports the code for a state directory of a
		// later format. The first command that changes state reaches it: a
		// command that only reads, such as releases, shows what it can
		// interpret and warns.
		exit.StateUnsupportedFormat: "#35",
		// internal/lock reports these codes for a lock that cannot be
		// taken. The first command that takes a lock reaches them.
		exit.LockChangeInProgress: "#35",
		exit.LockFrozen:           "#35",
		exit.LockHeld:             "#35",
		exit.LockSessionFailed:    "#35",
		// internal/deploy reports these codes for the procedures of one
		// service on one server. The first command that changes a service
		// reaches them.
		exit.ContainerNotRemoved: "#64",
		exit.ContainerNotStopped: "#64",
		exit.EngineRequestFailed: "#64",
		exit.MountInUse:          "#64",
		exit.NameCollision:       "#64",
		exit.RolloutCreateFailed: "#64",
		exit.RolloutNotReady:     "#64",
		exit.ServiceNotDeployed:  "#64",
		// internal/deploy reports these codes for the run of a release
		// on one server and for its retention. The first command that
		// deploys a release reaches them.
		exit.RetentionFailed:     "#80",
		exit.RolloutHeldBack:     "#80",
		exit.StateRecordTooLarge: "#80",
		// internal/deploy reports these codes for the run of a task
		// container on one server. The command run reaches them.
		exit.TaskAlreadyRunning:   "#106",
		exit.TaskFailedToStart:    "#106",
		exit.TaskImageUnavailable: "#106",
		exit.TaskImageUnknown:     "#106",
		exit.TaskMountInUse:       "#106",
		exit.TaskOutcomeUnknown:   "#106",
		exit.TaskStorageMissing:   "#106",
		exit.TaskTimedOut:         "#106",
		// internal/deploy and internal/operation report these codes for a
		// command in a running container. The stand-in of this file has no
		// engine: the tests of internal/operation report them.
		exit.ExecInputIncomplete:   "#106",
		exit.ExecNotStarted:        "#106",
		exit.ExecOutcomeUnknown:    "#106",
		exit.ExecOutputIncomplete:  "#106",
		exit.AuditCommandEndFailed: "#106",
		exit.ServiceNotRunning:     "#106",
		// internal/deploy reports these codes for a stateful service and
		// for the volumes of a service on its server. The stand-in of this file answers
		// no request to an engine, so no failure of this file reaches them:
		// the tests of internal/operation report them.
		exit.ServiceKindChanged: "#105",
		exit.MountSourceMissing: "#105",
		exit.VolumeCreateFailed: "#105",
		exit.VolumeMissing:      "#105",
		// internal/planner reports these codes for the plan of a
		// deployment. The first command that computes such a plan reaches
		// them.
		exit.PlanNotConfirmed: "#95",
		exit.PlanNotObserved:  "#95",
		// internal/operation reports these codes for the run of a
		// deployment across its servers. The command deploy reaches them.
		exit.AuditEndFailed:        "#98",
		exit.AuditStartFailed:      "#98",
		exit.LockLost:              "#98",
		exit.LockReleaseFailed:     "#98",
		exit.PlanNotBuilt:          "#98",
		exit.ServerClockUnreadable: "#98",
		exit.ServerLost:            "#98",
		exit.ServerUnreachable:     "#98",
		exit.StateRecordMissing:    "#98",
		exit.StateRecordUnreadable: "#98",
		// internal/operation reports these codes for the run of a removal
		// on a server whose engine answers. The command remove reaches
		// them.
		exit.HookOutcomeUnknown: "#98",
		exit.RemoveStepFailed:   "#98",
		// internal/operation reports the code for a clean-up on a server
		// whose engine answers. The command prune reaches it.
		exit.PruneDeletionFailed: "#98",
		// internal/operation reports these codes when a server changes
		// between the plan and the deletion of a volume, and when its
		// engine refuses the deletion or does not answer it. The command
		// volume remove reaches them.
		exit.VolumeChanged:         "#98",
		exit.VolumeDeletionFailed:  "#98",
		exit.VolumeDeletionUnknown: "#98",
		// internal/planner reports these codes for the plan of a
		// rollback: the target that cannot be resolved, and the checks
		// that precede every change. The command rollback reaches them.
		exit.RollbackCurrentReleaseUnknown:  "#109",
		exit.RollbackImageUnavailable:       "#109",
		exit.RollbackLimitedToServices:      "#109",
		exit.RollbackNoPreviousRelease:      "#109",
		exit.RollbackPreviousReleasesDiffer: "#109",
		exit.RollbackRecordMissing:          "#109",
		exit.RollbackRecordUnreadable:       "#109",
		exit.RollbackSecretNotDeclared:      "#109",
		// internal/output reports the code for the folder of the local
		// log files. The first command that writes a local log file
		// reaches it.
		exit.LogDirectoryNotPrivate: "#72",
		// internal/secret reports these codes for a secret that cannot be
		// resolved. The first command that resolves a secret reaches them.
		exit.SecretCommandFailed:   "#84",
		exit.SecretCommandTimeout:  "#84",
		exit.SecretEmpty:           "#84",
		exit.SecretFieldMissing:    "#84",
		exit.SecretFieldNotString:  "#84",
		exit.SecretFilePermissions: "#84",
		exit.SecretSourceInvalid:   "#84",
		exit.SecretSourceMissing:   "#84",
		exit.SecretTooLarge:        "#84",
		exit.SecretValueInvalid:    "#84",
		// internal/hook reports these codes for a hook entry that failed
		// or timed out, and for a secret that cannot be the environment
		// variable of an entry. The first command that runs a hook point
		// reaches them.
		exit.HookFailed:           "#92",
		exit.HookNotRecorded:      "#92",
		exit.HookTimedOut:         "#92",
		exit.SecretNotDeliverable: "#92",
		// The command deploy reports these codes for a server whose
		// engine answers: the checks of a server, the images and the
		// networks of a deployment. The stand-in of this file answers no
		// request to an engine, so no failure of this file reaches them.
		// The tests of internal/check and of internal/operation, against
		// the model server, and the integration tests of deploy report
		// them.
		exit.DockerCgroup:           "#98",
		exit.DockerEngine:           "#98",
		exit.DockerIdentity:         "#98",
		exit.DockerInsecureRegistry: "#98",
		exit.DockerLocal:            "#98",
		exit.DockerMode:             "#98",
		exit.DockerSecurity:         "#98",
		exit.DockerSwarm:            "#98",
		exit.DockerVersion:          "#98",
		exit.ImageNotResolved:       "#98",
		exit.ImagePlatformMismatch:  "#98",
		exit.ImagePullFailed:        "#98",
		exit.ImageReservedLabels:    "#98",
		exit.NetExternalMissing:     "#98",
		exit.NetExternalReserved:    "#98",
		exit.NetExternalUnsupported: "#98",
		exit.NetGatewayMode:         "#98",
		exit.NetworkCreateFailed:    "#98",
		// The codes of the shared ingress, which the same tests report:
		// those of internal/ingress, internal/deploy and
		// internal/operation against the model server, and the
		// integration tests of the ingress.
		exit.IngAdminExposed:              "#98",
		exit.NetIPv6RouteHazard:           "#98",
		exit.IngHostConflict:              "#98",
		exit.TLSHostSettingConflict:       "#98",
		exit.IngImageIncompatible:         "#98",
		exit.IngImageSignatureInvalid:     "#98",
		exit.IngImageUnresolved:           "#98",
		exit.IngKernelSettingMissing:      "#98",
		exit.IngModuleIncompatible:        "#98",
		exit.IngModuleMissing:             "#98",
		exit.IngNotRunning:                "#98",
		exit.IngPointerUnreadable:         "#98",
		exit.IngVersionBelowMinimum:       "#98",
		exit.IngressChangeFailed:          "#98",
		exit.IngressChangeRejected:        "#98",
		exit.IngressCreateFailed:          "#98",
		exit.IngressSwitchUnconfirmed:     "#98",
		exit.NetBindingMismatch:           "#98",
		exit.NetIngressNetworkNotInternal: "#98",
		exit.SecretNotGiven:               "#98",
		exit.StateOtherEngine:             "#98",
	}
}

// commandNamed returns the command with the name, such as "version" or
// "config validate".
func commandNamed(commands []command, name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

// synopsisOf returns the synopsis that a usage error of a command line of
// a test shows: that of the command that the command line names, otherwise
// that of the command with subcommands that it names, otherwise that of
// starshift. The command lines of the tests hold no value of an option that
// is the name of a command.
func synopsisOf(args []string) string {
	all := commands()
	for i, arg := range args {
		if cmd, ok := commandNamed(all, arg); ok {
			return cmd.synopsis
		}
		if len(subcommands(all, arg)) == 0 {
			continue
		}
		for _, next := range args[i+1:] {
			if cmd, ok := commandNamed(all, arg+" "+next); ok {
				return cmd.synopsis
			}
		}
		return "starshift [global options] " + arg + " <subcommand> [options] [arguments]"
	}
	return "starshift [global options] <command> [options] [arguments]"
}

// Spec: CLI-030
func TestWriteErrors_Layout(t *testing.T) {
	tests := []struct {
		name string
		err  *exit.StructuredError
		want string
	}{
		{
			name: "example_of_the_specification",
			err: &exit.StructuredError{
				Class:    exit.Failed,
				Code:     "rollout.not_ready",
				Message:  "the new container of web did not become ready",
				Scope:    exit.Scope{Server: "web-1", Service: "web", Release: "20261229-101502-8b1f4e7a", Phase: "rollout"},
				Cause:    "the readiness check failed 6 times in 30s: GET /up returned 503",
				Observed: "the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving",
				Next:     []exit.Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}},
			},
			want: "Error: the new container of web did not become ready (rollout.not_ready)\n" +
				"  Scope:     server web-1, service web, release 20261229-101502-8b1f4e7a, phase rollout\n" +
				"  Cause:     the readiness check failed 6 times in 30s: GET /up returned 503\n" +
				"  Observed:  the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving\n" +
				"  Next:      fix the cause and deploy again\n" +
				"               starshift deploy\n",
		},
		{
			name: "no_scope_and_two_next_actions",
			err: &exit.StructuredError{
				Class:    exit.Refused,
				Code:     "lock.held",
				Message:  "the lock is held",
				Cause:    "another operation holds the lock",
				Observed: "nothing was changed",
				Next: []exit.Action{
					{Action: "see who holds the lock", Command: "starshift lock status"},
					{Action: "run the command again when the other operation has ended"},
				},
			},
			want: "Error: the lock is held (lock.held)\n" +
				"  Cause:     another operation holds the lock\n" +
				"  Observed:  nothing was changed\n" +
				"  Next:      see who holds the lock\n" +
				"               starshift lock status\n" +
				"             run the command again when the other operation has ended\n",
		},
		{
			name: "usage_error_with_the_synopsis",
			err: &exit.StructuredError{
				Class:    exit.Usage,
				Code:     "usage.unknown_command",
				Message:  "no command was given",
				Cause:    "the command line names no command",
				Observed: "nothing was changed",
				Next:     []exit.Action{{Action: "see the list of commands", Command: "starshift --help"}},
			},
			want: "Error: no command was given (usage.unknown_command)\n" +
				"  Cause:     the command line names no command\n" +
				"  Observed:  nothing was changed\n" +
				"  Next:      see the list of commands\n" +
				"               starshift --help\n" +
				"Usage: starshift [global options] <command> [options] [arguments]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got bytes.Buffer
			if err := writeErrors(&got, []*exit.StructuredError{tt.err}, rootSynopsis, false); err != nil {
				t.Fatalf("writeErrors: got error %v, want none", err)
			}
			if got.String() != tt.want {
				t.Errorf("writeErrors:\n got %q\nwant %q", got.String(), tt.want)
			}
			document := mustJSON(t, output.ErrorOf(tt.err))
			var element map[string]any
			if err := json.Unmarshal([]byte(document), &element); err != nil {
				t.Fatalf("decode the JSON form: got error %v, want none", err)
			}
			want := strings.TrimSuffix(tt.want, "Usage: starshift [global options] <command> [options] [arguments]\n")
			if fromJSON := layout(t, element); fromJSON != want {
				t.Errorf("text form of the JSON form:\n got %q\nwant %q", fromJSON, want)
			}
		})
	}
}
