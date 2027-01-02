package check

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// survey returns the survey of a Tier 1 server that is set up.
func survey() script.Survey {
	return script.Survey{
		EUID: 1000, Account: "deploy", OSType: "Linux", Architecture: "x86_64", ArchSource: script.ArchFromKernel,
		OSID: "debian", OSVersion: "13", OSName: "Debian GNU/Linux 13 (trixie)", CPUs: 4, MemoryKiB: 8 << 20, Shell: true, Dpkg: true,
		Packages:      map[string]string{"docker-ce": "5:29.8.2-1~debian.13~trixie", "ca-certificates": "20250419", "curl": "8.14.1-2"},
		DockerProgram: true, EngineProgram: true, SocketAccess: true, GroupMember: true, KeyStored: true, SourceWritten: true,
		Systemd: true, StartAtBoot: true, FlockExit: true, SyncOperand: true, StatFormat: true, DfColumn: true,
		Locks: true, LocksUsable: true, LocksSetgid: true,
	}
}

// examined returns the examination of a Tier 1 server that is set up and
// passes every item.
func examined(t *testing.T) Examined {
	t.Helper()
	info := fit()
	info.SecurityOptions = append(info.SecurityOptions, "name=apparmor")
	e := Examined{
		Asked:    true,
		Link:     Link{Host: "192.0.2.11", Port: 22, Account: "deploy", Address: "192.0.2.11", Client: "9.9", KeyType: "ssh-ed25519", KeyFingerprint: "SHA256:abc", KeySource: "the project file", KeyLine: 1},
		Sessions: SessionsAsked,
		Survey:   survey(),
		// 40 GiB are free on the file system of the data directory.
		SpaceAsked: true, FreeKiB: 40 << 20,
	}
	e.Observed = Observed{Server: "web1", Info: info, Facts: facts(), Version: versionFile(t, info.ID)}
	e.Identity = pass(DockerIdentity, "web1", "the engine identity "+info.ID+" equals the record", "the record")
	return e
}

// results returns the result of every item by its identifier, and fails
// for an item that appears twice or under a wrong heading.
func results(t *testing.T, groups []Group) map[string]Result {
	t.Helper()
	found := map[string]Result{}
	areas := map[string]string{"ssh": HeadingConnection, "platform": HeadingPlatform, "docker": HeadingDocker, "state": HeadingState, "net": HeadingNetwork}
	for _, group := range groups {
		for _, finding := range group.Findings {
			if _, twice := found[finding.ID]; twice {
				t.Errorf("item %s: got it twice, want every item once", finding.ID)
			}
			if area, _, _ := strings.Cut(finding.ID, "."); areas[area] != group.Heading {
				t.Errorf("item %s: got it under the heading %s, want %s", finding.ID, group.Heading, areas[area])
			}
			if finding.Server != "web1" || finding.Observed == "" || finding.Expected == "" {
				t.Errorf("item %s: got %+v, want the server, what was observed and what is needed", finding.ID, finding)
			}
			if finding.Result == Skipped && finding.Remediation != "" {
				t.Errorf("item %s: got the remediation %q of a skipped item, want none", finding.ID, finding.Remediation)
			}
			found[finding.ID] = finding.Result
		}
	}
	return found
}

// itemsOfRequirement lists the items of HST-044, in its order.
func itemsOfRequirement() []string {
	return []string{
		SSHConnection, SSHRootAccount, SSHHostKey, SSHAuthentication, SSHSessions, SSHOutput,
		PlatformOS, PlatformArchitecture, PlatformKernel, PlatformTools, PlatformResources,
		DockerEngine, DockerLocal, DockerInsecureRegistry, DockerVersion, DockerMode, DockerUserNamespace, DockerCgroup, DockerSecurity, DockerSwarm,
		DockerIdentity, DockerPackage, DockerStorageDriver, DockerLoggingDriver, DockerLiveRestore, DockerFirewall, DockerStartAtBoot, DockerWarnings,
		StateDirectory,
	}
}

// Every item of the requirement appears once, in its order and under its
// heading. A Tier 1 server that is set up passes them all.
//
// Spec: HST-043
// Spec: HST-044
func TestItems_Order(t *testing.T) {
	groups := Items(examined(t))
	var got []string
	for _, finding := range All(groups) {
		got = append(got, finding.ID)
		if finding.Result != Pass {
			t.Errorf("item %s: got %s (%s), want pass", finding.ID, finding.Result, finding.Observed)
		}
	}
	if want := itemsOfRequirement(); !slices.Equal(got, want) {
		t.Errorf("items:\n got %v\nwant %v", got, want)
	}
	results(t, groups)
	engineItem := All(groups)[11]
	if !strings.Contains(engineItem.Observed, "access to the engine as the account deploy is equivalent to root on the server") {
		t.Errorf("item docker.engine: got %q, want the statement that the access is equivalent to root", engineItem.Observed)
	}
}

// The items of the connection name every jump server with its account, its
// host key and the trust source.
//
// Spec: HST-044
// Spec: HST-015
func TestItems_BehindJumpServers(t *testing.T) {
	e := examined(t)
	e.Link.Address = ""
	e.Link.Jumps = []Jump{
		{Host: "bastion.example.com", Port: 2200, Account: "ops", KeyType: "ssh-ed25519", KeyFingerprint: "SHA256:one", KeySource: "the project file", KeyLine: 2},
		{Host: "10.0.0.5"},
	}
	observed := map[string]string{}
	for _, finding := range All(Items(e)) {
		observed[finding.ID] = finding.Observed
	}
	for id, want := range map[string]string{
		SSHConnection:     "connected through the jump servers bastion.example.com, port 2200 as the account ops, then 10.0.0.5 (the client did not report the account), to the address 192.0.2.11, port 22",
		SSHHostKey:        "ssh-ed25519 SHA256:abc, trusted by the project file, line 1; the jump server bastion.example.com: ssh-ed25519 SHA256:one, trusted by the project file, line 2; the jump server 10.0.0.5: the client verified the host key and did not report it",
		SSHAuthentication: "so it did on each jump server of the route",
	} {
		if !strings.Contains(observed[id], want) {
			t.Errorf("item %s: got %q, want it to contain %q", id, observed[id], want)
		}
	}
}

// Each item has the result that the requirement states for what was
// found.
//
// Spec: HST-044
// Spec: HST-037
// Spec: DST-019
func TestItems_Results(t *testing.T) {
	tests := []struct {
		name   string
		change func(e *Examined)
		want   map[string]Result
		names  string
	}{
		{"the_account_is_root", func(e *Examined) { e.Survey.EUID, e.Survey.Account = 0, "root" }, map[string]Result{SSHRootAccount: Warn}, "the account on web1 is root"},
		{"nine_sessions", func(e *Examined) { e.Sessions = 9 }, map[string]Result{SSHSessions: Warn}, "permitted 9 of 10 sessions"},
		{"eight_sessions", func(e *Examined) { e.Sessions = 8 }, map[string]Result{SSHSessions: Warn}, "MaxSessions"},
		{"seven_sessions", func(e *Examined) { e.Sessions = 7 }, map[string]Result{SSHSessions: Fail}, "8 are needed"},
		{"sessions_that_were_not_counted", func(e *Examined) { e.SessionsErr = errors.New("the connection ended") }, map[string]Result{SSHSessions: Unknown}, "could not be counted"},
		{"output_of_a_start-up_file", func(e *Examined) { e.OutputErr = &script.OutputError{Stdout: "Welcome"} }, map[string]Result{SSHOutput: Fail}, `"Welcome"`},
		{"a_probe_that_did_not_run", func(e *Examined) { e.OutputErr = context.DeadlineExceeded }, map[string]Result{SSHOutput: Unknown}, "did not run"},
		{"another_operating_system", func(e *Examined) { e.Survey.OSType = "FreeBSD" }, map[string]Result{PlatformOS: Fail}, `"FreeBSD", not Linux`},
		{"a_distribution_outside_tier_1", func(e *Examined) { e.Survey.OSID, e.Survey.OSVersion = "fedora", "43" }, map[string]Result{PlatformOS: Warn}, "outside Tier 1"},
		{"an_older_version_of_a_tier_1_distribution", func(e *Examined) { e.Survey.OSVersion = "12" }, map[string]Result{PlatformOS: Warn}, `version "12"`},
		{"another_architecture", func(e *Examined) { e.Survey.Architecture = "riscv64" }, map[string]Result{PlatformArchitecture: Fail}, `"riscv64"`},
		{"aarch64_by_the_shell", func(e *Examined) { e.Survey.Architecture, e.Survey.ArchSource = "aarch64", script.ArchFromShell }, nil, "aarch64, by the shell"},
		{"a_flock_without_the_option", func(e *Examined) { e.Survey.FlockExit = false }, map[string]Result{PlatformTools: Fail}, "flock does not accept the option -E"},
		{"a_sync_that_ignores_its_operand", func(e *Examined) { e.Survey.SyncOperand = false }, map[string]Result{PlatformTools: Fail}, "sync does not take a file or a directory"},
		{"a_missing_utility", func(e *Examined) { e.Facts.MissingTools = []string{"sha256sum"} }, map[string]Result{PlatformTools: Fail}, "missing: sha256sum"},
		{"a_stat_without_the_format", func(e *Examined) { e.Survey.StatFormat = false }, map[string]Result{PlatformTools: Fail}, "stat does not state the owner, the group and the mode of a path with the options -c and -L and the format %u %g %a %U %G"},
		{"a_df_without_the_column", func(e *Examined) { e.Survey.DfColumn = false }, map[string]Result{PlatformTools: Fail}, "df does not state the free space of a file system with the options -k and --output=avail"},
		// Case HST-044-3: 1.2 GiB are free.
		{"little_free_space", func(e *Examined) { e.FreeKiB = 1258291 }, map[string]Result{PlatformResources: Warn}, "4 CPUs, 8.0 GiB of memory, 1.2 GiB free on the file system of /var/lib/docker, the data directory of Docker: less than 2.0 GiB is free on web1"},
		{"one_kibibyte_below_the_threshold", func(e *Examined) { e.FreeKiB = 2<<20 - 1 }, map[string]Result{PlatformResources: Warn}, "less than 2.0 GiB is free"},
		{"the_threshold_itself", func(e *Examined) { e.FreeKiB = 2 << 20 }, nil, "2.0 GiB free on the file system of /var/lib/docker"},
		{"no_free_space", func(e *Examined) { e.FreeKiB = 0 }, map[string]Result{PlatformResources: Warn}, "0.0 GiB free"},
		{"much_free_space", func(*Examined) {}, nil, "40.0 GiB free on the file system of /var/lib/docker, the data directory of Docker"},
		{"free_space_that_could_not_be_read", func(e *Examined) {
			e.FreeKiB, e.SpaceErr = 0, &script.FailedError{Script: "server-space", Stage: script.StageSpace, Status: 84}
		}, map[string]Result{PlatformResources: Unknown}, "the free space on the file system of /var/lib/docker, the data directory of Docker on web1, could not be read"},
		{"an_engine_that_names_no_data_directory", func(e *Examined) { e.SpaceAsked, e.FreeKiB, e.Info.DataRoot = false, 0, "" }, nil, "the free space on the file system of the data directory of Docker is not established: the engine did not name that directory"},
		{"another_engine", func(e *Examined) { e.Info.Components = []string{"Podman Engine"} }, map[string]Result{DockerMode: Fail}, "Podman Engine"},
		{"the_cgroupfs_driver", func(e *Examined) { e.Info.CgroupDriver = "cgroupfs" }, map[string]Result{DockerCgroup: Warn}, "outside Tier 1"},
		{"apparmor_without_an_added_key", func(*Examined) {}, nil, "AppArmor active, SELinux not active"},
		{"no_apparmor_on_a_tier_1_distribution", func(e *Examined) { e.Info.SecurityOptions = fit().SecurityOptions }, map[string]Result{DockerSecurity: Warn}, "Tier 1 requires AppArmor"},
		// The option as Docker Engine 29.10.2 writes it (F-3000).
		{"apparmor_with_an_added_key", func(e *Examined) {
			e.Info.SecurityOptions = append([]string{"name=apparmor,profile=default"}, fit().SecurityOptions...)
		}, nil, "AppArmor active, SELinux not active"},
		{"an_option_whose_name_begins_with_apparmor", func(e *Examined) {
			e.Info.SecurityOptions = append([]string{"name=apparmor2", "name=apparmor2,profile=default"}, fit().SecurityOptions...)
		}, map[string]Result{DockerSecurity: Warn}, "AppArmor not active"},
		{"selinux_outside_tier_1", func(e *Examined) {
			e.Survey.OSID, e.Survey.OSVersion = "fedora", "43"
			e.Info.SecurityOptions = append(fit().SecurityOptions, "name=selinux")
		}, map[string]Result{PlatformOS: Warn}, "AppArmor not active, SELinux active"},
		{"selinux_with_an_added_key", func(e *Examined) {
			e.Survey.OSID, e.Survey.OSVersion = "fedora", "43"
			e.Info.SecurityOptions = append(fit().SecurityOptions, "name=selinux,key=value")
		}, map[string]Result{PlatformOS: Warn}, "AppArmor not active, SELinux active"},
		{"an_option_whose_name_begins_with_selinux", func(e *Examined) {
			e.Survey.OSID, e.Survey.OSVersion = "fedora", "43"
			e.Info.SecurityOptions = append(fit().SecurityOptions, "name=selinux2,key=value")
		}, map[string]Result{PlatformOS: Warn, DockerSecurity: Warn}, "AppArmor not active, SELinux not active"},
		{"neither_apparmor_nor_selinux", func(e *Examined) {
			e.Survey.OSID, e.Survey.OSVersion = "fedora", "43"
			e.Info.SecurityOptions = fit().SecurityOptions
		}, map[string]Result{PlatformOS: Warn, DockerSecurity: Warn}, "without a mandatory access control profile"},
		{"user_namespace_remapping", func(e *Examined) {
			e.Info.SecurityOptions = append(e.Info.SecurityOptions, "name=userns")
		}, map[string]Result{DockerUserNamespace: Warn}, "remaps user namespaces"},
		{"a_service_that_is_not_enabled", func(e *Examined) { e.Survey.StartAtBoot = false }, map[string]Result{DockerStartAtBoot: Warn}, "docker.service is not enabled"},
		{"a_server_without_systemd", func(e *Examined) { e.Survey.Systemd = false }, map[string]Result{DockerStartAtBoot: Warn}, "does not run systemd"},
		{"warnings_of_the_engine", func(e *Examined) { e.Info.Warnings = []string{"WARNING: No swap limit support"} }, map[string]Result{DockerWarnings: Warn}, "No swap limit support"},
		{"the_package_of_the_distribution", func(e *Examined) { e.Survey.Packages = map[string]string{"docker.io": "26.1.5"} }, nil, "docker.io 26.1.5, the package of the distribution"},
		{"an_insecure_registry", func(e *Examined) {
			e.Registries, e.Info.InsecureRegistries = []string{"registry.example.com:5000"}, []string{"registry.example.com:5000"}
		}, map[string]Result{DockerInsecureRegistry: Fail}, "registry.example.com:5000"},
		{"no_state_directory", func(e *Examined) { e.Facts.State = script.KindMissing }, map[string]Result{StateDirectory: Fail}, "does not exist"},
		{"lock_files_that_do_not_pass_their_group_on", func(e *Examined) { e.Facts.LockRights.Mode = "770" }, map[string]Result{StateDirectory: Fail}, "the directory of its lock files: its mode is 770, not 2770"},
		{"lock_files_that_the_account_may_not_use", func(e *Examined) { e.Survey.LocksUsable = false }, map[string]Result{StateDirectory: Fail}, "the account may not read, write and search it"},
		// Cases HST-044-2 and STA-002-3: the mode found and the mode needed.
		{"a_state_directory_with_the_mode_0777", func(e *Examined) { e.Facts.StateRights.Mode = "777" }, map[string]Result{StateDirectory: Fail}, "its mode is 777, not 2770"},
		{"a_state_directory_that_others_may_write", func(e *Examined) { e.Facts.StateRights.Mode = "2777" }, map[string]Result{StateDirectory: Fail}, "its mode is 2777, not 2770; needed are the owner root, the group of the Docker socket and the mode 2770"},
		{"a_state_directory_of_another_group", func(e *Examined) { e.Facts.StateRights.GID, e.Facts.StateRights.Group = 1000, "deploy" }, map[string]Result{StateDirectory: Fail}, "its group is deploy (1000), not the group of the Docker socket, docker (989)"},
		{"a_state_directory_whose_rights_were_not_read", func(e *Examined) { e.Facts.StateRights = script.Rights{} }, map[string]Result{StateDirectory: Unknown}, "could not be read with stat"},
		{"a_server_without_ipv6", func(e *Examined) { e.Facts.IPv6 = false }, map[string]Result{NetIPv6KernelDisabled: Pass}, "IPv4 only"},
		{"an_engine_identity_that_differs", func(e *Examined) {
			e.Identity = fail(DockerIdentity, "web1", "the engine of web1 reports another identity", "the record", "starshift server trust --replace")
		}, map[string]Result{DockerIdentity: Fail}, "another identity"},
		{"facts_that_could_not_be_read", func(e *Examined) { e.Failed = &script.FailedError{Script: "server-facts", Status: 2} }, map[string]Result{
			PlatformOS: Skipped, PlatformArchitecture: Skipped, PlatformKernel: Skipped, PlatformTools: Unknown, PlatformResources: Skipped, DockerLocal: Skipped, StateDirectory: Skipped,
		}, "a fixed script that reads web1 failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := examined(t)
			tt.change(&e)
			groups := Items(e)
			got := results(t, groups)
			for id, result := range got {
				want := Pass
				if changed, named := tt.want[id]; named {
					want = changed
				}
				if result != want {
					t.Errorf("item %s: got %s, want %s", id, result, want)
				}
			}
			for id := range tt.want {
				if _, present := got[id]; !present {
					t.Errorf("item %s: got none, want it", id)
				}
			}
			var texts strings.Builder
			for _, finding := range All(groups) {
				texts.WriteString(finding.Observed + "\n" + finding.Remediation + "\n")
			}
			if !strings.Contains(texts.String(), tt.names) {
				t.Errorf("texts of the items: got %q, want them to name %q", texts.String(), tt.names)
			}
		})
	}
}

// An engine that the account cannot reach fails the item docker.engine,
// which states whether the docker program is missing, the engine does
// not answer on its socket or the account may not use the socket; the
// items that depend on it are skipped and name it.
//
// Spec: HST-033
// Spec: HST-044
func TestItems_EngineNotReached(t *testing.T) {
	tests := []struct {
		name   string
		change func(e *Examined)
		names  string
	}{
		{"no_engine_installed", func(e *Examined) {
			e.Survey.DockerProgram, e.Survey.EngineProgram, e.Facts.Socket = false, false, script.KindMissing
		}, "no Docker Engine is installed on web1"},
		{"the_docker_program_is_missing", func(e *Examined) { e.Survey.DockerProgram = false }, "the docker program is missing from the search path"},
		{"the_engine_does_not_run", func(e *Examined) { e.Facts.Socket = script.KindMissing }, "does not answer: /var/run/docker.sock is no socket (missing)"},
		{"the_account_may_not_use_the_socket", func(e *Examined) { e.Survey.SocketAccess = false }, "the account may not use the socket"},
		{"the_engine_answers_with_an_error", func(e *Examined) { e.Asked, e.Refused = true, errors.New("the engine answered with the status 500") }, "the status 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := examined(t)
			e.Asked, e.SpaceAsked, e.FreeKiB = false, false, 0
			tt.change(&e)
			groups := Items(e)
			got := results(t, groups)
			// Without an engine that names its data directory, the free space
			// is stated as not established, and the item passes: the item
			// docker.engine reports the engine.
			if resources := All(groups)[10]; resources.ID != PlatformResources || resources.Result != Pass || !strings.Contains(resources.Observed, "is not established: no engine answered") {
				t.Errorf("item platform.resources: got %+v, want it passed with the statement that the free space is not established", resources)
			}
			if got[DockerEngine] != Fail || got[DockerVersion] != Skipped || got[DockerIdentity] != Skipped || got[StateDirectory] != Skipped || got[DockerPackage] != Pass {
				t.Errorf("items: got %v, want docker.engine failed, the items of the engine and of the state directory skipped, and the package reported", got)
			}
			if len(got) != len(itemsOfRequirement()) {
				t.Errorf("items: got %d, want the %d of the requirement", len(got), len(itemsOfRequirement()))
			}
			reached := All(groups)[11]
			if reached.ID != DockerEngine || !strings.Contains(reached.Observed, tt.names) || reached.Remediation == "" {
				t.Errorf("item docker.engine: got %+v, want it to name %q and what to do", reached, tt.names)
			}
		})
	}
}

// A server that was not reached has one failed item, the one that the
// error belongs to, and every other item is skipped and names it.
//
// Spec: HST-043
// Spec: OPR-025
func TestUnreached(t *testing.T) {
	tests := []struct {
		code exit.Code
		want string
	}{
		{exit.SSHRefused, SSHConnection},
		{exit.SSHTimeout, SSHConnection},
		{exit.SSHForwardingDenied, SSHConnection},
		{exit.SSHImplicitRoot, SSHConnection},
		{exit.SSHHostKeyUnknown, SSHHostKey},
		{exit.SSHHostKeyChanged, SSHHostKey},
		{exit.SSHHostKeyRevoked, SSHHostKey},
		{exit.SSHAuthentication, SSHAuthentication},
		{exit.SSHIdentityUnusable, SSHAuthentication},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			groups := Unreached("web1", Link{Err: &exit.StructuredError{Code: tt.code, Message: "the server web1 was not reached", Cause: "the cause", Next: []exit.Action{{Action: "do this"}}}})
			for id, result := range results(t, groups) {
				want := Skipped
				if id == tt.want {
					want = Fail
				}
				if result != want {
					t.Errorf("item %s: got %s, want %s", id, result, want)
				}
			}
			for _, finding := range All(groups) {
				if finding.ID == tt.want && (finding.Observed != "the server web1 was not reached: the cause" || finding.Remediation != "do this") {
					t.Errorf("item %s: got %+v, want the message, the cause and the next action of the error", finding.ID, finding)
				}
				if finding.ID != tt.want && !strings.Contains(finding.Observed, tt.want) {
					t.Errorf("item %s: got %q, want it to name the item %s", finding.ID, finding.Observed, tt.want)
				}
			}
		})
	}
}

// The facts of the setup script follow from an examination, and the
// pending steps from them: every step for a Tier 1 server without an
// engine, no installation step where an engine or a conflicting package
// is installed or outside Tier 1, and no step for what is present.
//
// Spec: HST-045
// Spec: HST-046
// Spec: HST-047
func TestSetupFacts(t *testing.T) {
	fresh := func(e *Examined) {
		e.Asked, e.Info = false, engine.Info{}
		e.Survey.Packages = map[string]string{"ca-certificates": "20250419"}
		e.Survey.DockerProgram, e.Survey.EngineProgram, e.Survey.SocketAccess, e.Survey.GroupMember = false, false, false, false
		e.Survey.KeyStored, e.Survey.SourceWritten, e.Survey.Locks = false, false, false
		e.Facts.Socket, e.Facts.State, e.Facts.Locks = script.KindMissing, script.KindMissing, false
	}
	tests := []struct {
		name   string
		change func(e *Examined)
		grant  bool
		want   string
	}{
		{"a_server_that_is_set_up", func(*Examined) {}, true, "none"},
		{"a_fresh_tier_1_server", fresh, false, "123467"},
		{"a_fresh_tier_1_server_with_the_grant", fresh, true, "1234567"},
		{"with_the_tools_the_key_and_the_source", func(e *Examined) {
			fresh(e)
			e.Survey.Packages["curl"], e.Survey.KeyStored, e.Survey.SourceWritten = "8.14.1", true, true
		}, false, "467"},
		{"a_conflicting_package", func(e *Examined) { fresh(e); e.Survey.Packages["containerd"] = "1.7.24" }, true, "567"},
		{"outside_tier_1", func(e *Examined) { fresh(e); e.Survey.OSID = "fedora" }, true, "567"},
		{"another_architecture_of_a_tier_1_distribution", func(e *Examined) { fresh(e); e.Survey.Architecture = "riscv64" }, false, "67"},
		{"the_package_of_the_distribution", func(e *Examined) { fresh(e); e.Survey.Packages["docker.io"] = "26.1.5" }, false, "67"},
		{"an_engine_without_a_state_directory", func(e *Examined) { e.Facts.State, e.Facts.Locks, e.Survey.Locks = script.KindMissing, false, false }, false, "67"},
		// A state directory with another owner, another group or another
		// mode: step 6 is pending and corrects it, and step 7 is not, because
		// the file VERSION names the engine (HST-047, step 6).
		{"a_state_directory_that_others_may_write", func(e *Examined) { e.Facts.StateRights.Mode = "2777" }, false, "6"},
		{"a_state_directory_of_another_group", func(e *Examined) { e.Facts.StateRights.GID = 1000 }, false, "6"},
		{"a_state_directory_of_another_owner", func(e *Examined) { e.Facts.StateRights.UID = 1000 }, false, "6"},
		{"lock_files_that_others_may_write", func(e *Examined) { e.Facts.LockRights.Mode = "2777" }, false, "6"},
		{"a_state_directory_whose_rights_were_not_read", func(e *Examined) { e.Facts.StateRights = script.Rights{} }, false, "6"},
		{"a_state_directory_that_others_may_write_and_without_the_file_version", func(e *Examined) {
			e.Facts.StateRights.Mode = "2777"
			e.Version = VersionFile{Err: &script.MissingError{Path: "VERSION"}}
		}, false, "67"},
		{"a_state_directory_without_the_file_version", func(e *Examined) { e.Version = VersionFile{Err: &script.MissingError{Path: "VERSION"}} }, false, "7"},
		{"a_state_directory_of_another_engine", func(e *Examined) { e.Info.ID = "another-engine" }, false, "7"},
		{"an_account_without_access", func(e *Examined) {
			e.Asked, e.Survey.SocketAccess, e.Survey.GroupMember = false, false, false
			e.Facts.Usable, e.Survey.LocksUsable = false, false
		}, true, "567"},
		{"an_account_without_access_and_without_the_grant", func(e *Examined) {
			e.Asked, e.Survey.SocketAccess, e.Survey.GroupMember = false, false, false
		}, false, "7"},
		{"the_grant_for_root", func(e *Examined) { e.Survey.EUID, e.Survey.Account = 0, "root" }, true, "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := examined(t)
			tt.change(&e)
			if got := script.PendingSetupSteps(SetupFacts(e, tt.grant)).String(); got != tt.want {
				t.Errorf("pending steps: got %s, want %s\nfacts: %+v", got, tt.want, SetupFacts(e, tt.grant))
			}
		})
	}
}

// A state directory that exists with other rights than a state directory
// has is never adopted or corrected without a statement of what was
// found. The audit entries of server setup go to a state directory that
// the account can write, whatever its rights.
//
// Spec: HST-047
// Spec: HST-048
// Spec: STA-003
func TestFoundRights(t *testing.T) {
	tests := []struct {
		name     string
		change   func(f *script.Facts)
		want     string
		ready    bool
		writable bool
	}{
		{"the_rights_of_a_state_directory", func(*script.Facts) {}, "", true, true},
		{"writable_by_others", func(f *script.Facts) { f.StateRights.Mode = "2777" }, "its mode is 2777, not 2770", false, true},
		{
			"another_group_on_the_lock_files", func(f *script.Facts) { f.LockRights.GID, f.LockRights.Group = 1000, "deploy" },
			"the directory of its lock files: its group is deploy (1000), not the group of the Docker socket, docker (989)", false, true,
		},
		{"no_state_directory", func(f *script.Facts) { f.State = script.KindMissing }, "", false, false},
		{"rights_that_were_not_read", func(f *script.Facts) { f.StateRights = script.Rights{} }, "", false, true},
		// A server without an engine has no socket whose group could be
		// compared: the owner and the mode are stated.
		{"no_socket_of_an_engine", func(f *script.Facts) {
			f.Socket, f.SocketRights = script.KindMissing, script.Rights{}
			f.StateRights = script.Rights{Read: true, UID: 1000, GID: 1000, Mode: "755", User: "deploy", Group: "deploy"}
		}, "its owner is deploy (1000), not root; its mode is 755, not 2770", false, true},
		{"a_network_file_system", func(f *script.Facts) { f.FileSystem = "nfs4" }, "", false, false},
		{"not_usable_by_the_account", func(f *script.Facts) { f.Usable = false }, "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stated := facts()
			tt.change(&stated)
			if got := FoundRights(stated); got != tt.want {
				t.Errorf("FoundRights: got %q, want %q", got, tt.want)
			}
			if got := DirectoryReady(stated, survey()); got != tt.ready {
				t.Errorf("DirectoryReady: got %t, want %t", got, tt.ready)
			}
			if got := DirectoryWritable(stated, survey()); got != tt.writable {
				t.Errorf("DirectoryWritable: got %t, want %t", got, tt.writable)
			}
		})
	}
}

// What no pending step supplies is missing without a step: the steps
// that install the engine supply its items and those of the state
// directory, and every other blocking finding stays.
//
// Spec: HST-045
func TestUncovered(t *testing.T) {
	blocking := []Finding{
		fail(SSHSessions, "web1", "seven", "eight", ""), fail(DockerEngine, "web1", "none", "one", ""),
		fail(DockerVersion, "web1", "old", "new", ""), fail(StateDirectory, "web1", "missing", "present", ""), pass(PlatformOS, "web1", "Linux", "Linux"),
	}
	tests := []struct {
		steps []script.SetupStep
		want  []string
	}{
		{nil, []string{SSHSessions, DockerEngine, DockerVersion, StateDirectory}},
		{[]script.SetupStep{script.SetupEngine, script.SetupDirectory, script.SetupVersion}, []string{SSHSessions}},
		{[]script.SetupStep{script.SetupAccess}, []string{SSHSessions, DockerVersion}},
		{[]script.SetupStep{script.SetupDirectory}, []string{SSHSessions, DockerEngine, DockerVersion}},
		{[]script.SetupStep{script.SetupVersion}, []string{SSHSessions, DockerEngine, DockerVersion}},
	}
	for _, tt := range tests {
		var got []string
		for _, finding := range Uncovered(blocking, script.NewSetupSteps(tt.steps...)) {
			got = append(got, finding.ID)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("Uncovered with the steps %v: got %v, want %v", tt.steps, got, tt.want)
		}
	}
}

// probeRunner answers the fixed scripts of an examination by their names.
type probeRunner struct {
	answers map[string]script.Output
	ran     []string
}

func (r *probeRunner) Run(_ context.Context, s script.Script, _ []byte) (script.Output, error) {
	r.ran = append(r.ran, s.Name())
	answer, known := r.answers[s.Name()]
	if !known {
		return script.Output{Status: 127}, nil
	}
	return answer, nil
}

// infoEngine is an engine that answers the request for its properties.
type infoEngine struct {
	engine.Engine
	info engine.Info
	err  error
}

func (e infoEngine) Info(context.Context) (engine.Info, error) { return e.info, e.err }

// An examination counts the sessions first, then asks the server, and
// asks the engine only where the docker program is installed and the
// account may use the socket. A question without an answer is no error:
// the item that needs it reports it. An examination whose context has
// ended returns its error.
//
// Spec: HST-043
// Spec: HST-044
func TestExamine(t *testing.T) {
	const (
		freshFacts  = "starshift facts\nbash 5 2\nsocket missing\nipv6 yes\nstate missing\nhost web1\nkernel 6.12.0\nend\n"
		socketFacts = "starshift facts\nbash 5 2\nsocket socket\nipv6 yes\nstate missing\nhost web1\nkernel 6.12.0\nend\n"
		freshSurvey = "starshift survey\neuid 1000\naccount deploy\nostype Linux\narch x86_64 kernel\nos debian 13\nosname Debian\ncpus 4\nmemory 8141204\nsh yes\ndpkg yes\n" +
			"client no\ndaemon no\nsocketaccess no\nmember no\nkey no\nsource no\nsystemd yes\nboot no\nflock yes\nsync yes\nstat yes\ndf yes\nend\n"
	)
	withEngine := strings.NewReplacer("client no", "client yes", "socketaccess no", "socketaccess yes").Replace(freshSurvey)
	answers := func(factsText, surveyText string) map[string]script.Output {
		return map[string]script.Output{
			"session-probe": {Stdout: []byte("starshift probe 1000\n")},
			"server-facts":  {Stdout: []byte(factsText)},
			"server-survey": {Stdout: []byte(surveyText)},
		}
	}
	counted := func(context.Context, int) (int, error) { return 10, nil }

	t.Run("a_server_without_an_engine", func(t *testing.T) {
		runner := &probeRunner{answers: answers(freshFacts, freshSurvey)}
		asked := false
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: runner, Sessions: counted, Engine: func() (engine.Engine, error) {
			asked = true
			return nil, errors.New("not expected")
		}})
		if err != nil || asked || e.Asked || e.Sessions != 10 || e.OutputErr != nil || e.Failed != nil || e.SurveyErr != nil || e.Server != "web1" {
			t.Errorf("Examine: got %+v and %v, want a server that was read and an engine that was not asked", e, err)
		}
		if want := []string{"session-probe", "server-facts", "server-survey"}; !slices.Equal(runner.ran, want) {
			t.Errorf("scripts: got %v, want %v", runner.ran, want)
		}
	})
	t.Run("a_server_with_an_engine", func(t *testing.T) {
		runner := &probeRunner{answers: answers(socketFacts, withEngine)}
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: runner, Engine: func() (engine.Engine, error) {
			return infoEngine{info: fit()}, nil
		}})
		if err != nil || !e.Asked || e.Refused != nil || e.Info.ID != fit().ID || e.SessionsErr == nil {
			t.Errorf("Examine: got %+v and %v, want the properties of the engine, and sessions that were not counted", e, err)
		}
		// The free space is asked for last, for the data directory that the
		// engine names. The runner of this case does not answer the script,
		// so the item reports that the space could not be established.
		var failed *script.FailedError
		if !e.SpaceAsked || !errors.As(e.SpaceErr, &failed) || runner.ran[len(runner.ran)-1] != "server-space" {
			t.Errorf("Examine: got the free space asked %t, the error %v and the scripts %v, want the script of the free space run last and its failure", e.SpaceAsked, e.SpaceErr, runner.ran)
		}
		if got := results(t, Items(e)); got[PlatformResources] != Unknown {
			t.Errorf("item platform.resources: got %s, want unknown", got[PlatformResources])
		}
	})
	t.Run("a_server_with_an_engine_and_little_free_space", func(t *testing.T) {
		with := answers(socketFacts, withEngine)
		with["server-space"] = script.Output{Stdout: []byte("starshift space 1258291\n")}
		runner := &probeRunner{answers: with}
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: runner, Sessions: counted, Engine: func() (engine.Engine, error) {
			return infoEngine{info: fit()}, nil
		}})
		if err != nil || !e.SpaceAsked || e.SpaceErr != nil || e.FreeKiB != 1258291 {
			t.Errorf("Examine: got the free space asked %t, %d KiB, the error %v and %v, want 1258291 KiB", e.SpaceAsked, e.FreeKiB, e.SpaceErr, err)
		}
		if got := results(t, Items(e)); got[PlatformResources] != Warn {
			t.Errorf("item platform.resources: got %s, want warn", got[PlatformResources])
		}
	})
	t.Run("an_engine_that_names_no_data_directory", func(t *testing.T) {
		info := fit()
		info.DataRoot = ""
		runner := &probeRunner{answers: answers(socketFacts, withEngine)}
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: runner, Sessions: counted, Engine: func() (engine.Engine, error) {
			return infoEngine{info: info}, nil
		}})
		if err != nil || e.SpaceAsked || slices.Contains(runner.ran, "server-space") {
			t.Errorf("Examine: got the free space asked %t, the scripts %v and %v, want no script of the free space", e.SpaceAsked, runner.ran, err)
		}
	})
	t.Run("an_engine_that_does_not_answer", func(t *testing.T) {
		runner := &probeRunner{answers: answers(socketFacts, withEngine)}
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: runner, Sessions: counted, Engine: func() (engine.Engine, error) {
			return infoEngine{err: &engine.NoAnswerError{Request: "Info", Err: errors.New("the stream ended")}}, nil
		}})
		if err != nil || !e.Asked || e.Refused == nil {
			t.Errorf("Examine: got %+v and %v, want an engine that was asked and did not answer", e, err)
		}
		if got := results(t, Items(e)); got[DockerEngine] != Fail {
			t.Errorf("item docker.engine: got %s, want fail", got[DockerEngine])
		}
	})
	t.Run("a_server_that_states_nothing", func(t *testing.T) {
		e, err := Examine(t.Context(), Subject{Name: "web1", Runner: &probeRunner{}, Sessions: counted})
		var printed *script.OutputError
		if err != nil || !errors.As(e.OutputErr, &printed) || e.Failed == nil || e.SurveyErr == nil || e.Asked {
			t.Errorf("Examine: got %+v and %v, want every question without an answer and no error", e, err)
		}
		got := results(t, Items(e))
		if got[SSHOutput] != Fail || got[PlatformTools] != Unknown || got[DockerEngine] != Skipped {
			t.Errorf("items: got %v, want ssh.output failed, platform.tools unknown and docker.engine skipped", got)
		}
	})
	t.Run("a_context_that_has_ended", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		ended := errors.New("the work was ended")
		cancel(ended)
		if _, err := Examine(ctx, Subject{Name: "web1", Runner: &probeRunner{}, Sessions: counted}); !errors.Is(err, ended) {
			t.Errorf("Examine: got %v, want the cause of the context", err)
		}
	})
}
