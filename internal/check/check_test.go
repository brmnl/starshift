package check

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// fit returns what an engine that meets every requirement reports.
func fit() engine.Info {
	return engine.Info{
		ID: "engine-of-web1", Version: MinimumEngine, Name: "web1", Kernel: "6.12.0",
		CgroupVersion: "2", SecurityOptions: []string{engine.SecuritySeccompBuiltin, "name=cgroupns"}, Swarm: engine.SwarmInactive,
		Platform: "Docker Engine - Community", Components: []string{engine.ComponentEngine, "containerd", "runc", "docker-init"},
		OperatingSystem: "Debian GNU/Linux 13 (trixie)", OSType: "linux", Architecture: "x86_64", CPUs: 4, Memory: 8 << 30, DataRoot: "/var/lib/docker",
		CgroupDriver: "systemd", StorageDriver: "overlayfs", LoggingDriver: "json-file", FirewallBackend: "iptables",
	}
}

// facts returns what a server that is set up states about itself.
func facts() script.Facts {
	return script.Facts{
		BashMajor: 5, BashMinor: 2, Socket: script.KindSocket, IPv6: true,
		State: script.KindDirectory, Usable: true, Setgid: true, Locks: true, FileSystem: "ext4",
		Host: "web1", Kernel: "6.12.0",
	}
}

// versionFile returns the file VERSION of a state directory that was set
// up for an engine.
func versionFile(t *testing.T, engineID string) VersionFile {
	t.Helper()
	content, err := state.Version{Format: state.Format, MinTool: "1.0", EngineID: engineID}.Encode()
	if err != nil {
		t.Fatalf("encode the file VERSION: got %v, want no error", err)
	}
	return VersionFile{Content: content}
}

// failed returns the identifiers of the findings that block, in their
// order.
func failed(findings []Finding) []string {
	var ids []string
	for _, finding := range Blockers(findings) {
		ids = append(ids, finding.ID)
	}
	return ids
}

// Every requirement of the engine has its finding, and a finding that
// blocks leads to a refusal with exit class 4 and the code of the
// finding.
//
// Spec: HST-033, OPR-023
func TestEngine(t *testing.T) {
	tests := []struct {
		name   string
		change func(info *engine.Info)
		want   []string
		names  string
	}{
		{"an_engine_that_meets_every_requirement", func(*engine.Info) {}, nil, ""},
		{"a_later_version", func(info *engine.Info) { info.Version = "29.10.2" }, nil, ""},
		{"a_later_major_version", func(info *engine.Info) { info.Version = "30.0.0" }, nil, ""},
		{"a_version_with_a_suffix", func(info *engine.Info) { info.Version = "29.8.2-rc.1" }, nil, ""},
		{"an_older_patch_version", func(info *engine.Info) { info.Version = "29.8.1" }, []string{DockerVersion}, "29.8.1"},
		{"an_older_minor_version", func(info *engine.Info) { info.Version = "29.4.2" }, []string{DockerVersion}, "29.8.2 or later"},
		{"an_older_major_version", func(info *engine.Info) { info.Version = "28.0.4" }, []string{DockerVersion}, "28.0.4"},
		{"a_version_that_is_none", func(info *engine.Info) { info.Version = "dev" }, []string{DockerVersion}, "dev"},
		{"rootless_mode", func(info *engine.Info) { info.SecurityOptions = append(info.SecurityOptions, engine.SecurityRootless) }, []string{DockerMode}, "rootless"},
		{"another_engine_with_a_compatible_interface", func(info *engine.Info) {
			info.Platform, info.Components = "linux/amd64/fedora-43", []string{"Podman Engine", "Conmon", "OCI Runtime (crun)"}
		}, []string{DockerMode}, "Podman Engine"},
		{"an_engine_that_states_no_components", func(info *engine.Info) { info.Platform, info.Components = "", nil }, []string{DockerMode}, "states no components"},
		{"an_engine_that_states_a_product_alone", func(info *engine.Info) { info.Components = nil }, []string{DockerMode}, "Docker Engine - Community"},
		{"a_docker_engine_that_was_built_without_a_product_name", func(info *engine.Info) { info.Platform = "" }, nil, ""},
		{"another_engine_in_rootless_mode", func(info *engine.Info) {
			info.Components, info.SecurityOptions = []string{"Podman Engine"}, append(info.SecurityOptions, engine.SecurityRootless)
		}, []string{DockerMode}, "Podman Engine"},
		{"control_groups_version_1", func(info *engine.Info) { info.CgroupVersion = "1" }, []string{DockerCgroup}, "control groups"},
		{"no_seccomp_support", func(info *engine.Info) { info.SecurityOptions = []string{"name=cgroupns"} }, []string{DockerSecurity}, "seccomp"},
		{"a_seccomp_profile_of_its_own", func(info *engine.Info) {
			info.SecurityOptions = []string{"name=seccomp,profile=/etc/docker/seccomp.json"}
		}, []string{DockerSecurity}, "seccomp"},
		{"swarm_mode", func(info *engine.Info) { info.Swarm = "active" }, []string{DockerSwarm}, "swarm"},
		{
			"several_requirements_at_once",
			func(info *engine.Info) { info.Version, info.CgroupVersion, info.Swarm = "27.0.1", "1", "pending" },
			[]string{DockerVersion, DockerCgroup, DockerSwarm},
			"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := fit()
			tt.change(&info)
			findings := Engine("web1", info)
			if got := failed(findings); !slices.Equal(got, tt.want) {
				t.Fatalf("blocking findings: got %v, want %v", got, tt.want)
			}
			for _, finding := range Blockers(findings) {
				refusal := finding.Refusal()
				declaration, declared := exit.LookupCode(refusal.Code)
				if refusal.Class != exit.Refused || string(refusal.Code) != finding.ID || !declared || !slices.Contains(declaration.Classes, exit.Refused) ||
					refusal.Scope.Server != "web1" || refusal.Cause == "" || refusal.Observed == "" || len(refusal.Next) == 0 {
					t.Errorf("refusal of %s: got %+v, want exit class 4, the declared code of the finding, the server and a next action", finding.ID, refusal)
				}
				if tt.names != "" && len(tt.want) == 1 && !strings.Contains(refusal.Message, tt.names) {
					t.Errorf("message of %s: got %q, want it to name %q", finding.ID, refusal.Message, tt.names)
				}
			}
		})
	}
	t.Run("user_namespace_remapping_is_accepted_with_a_warning", func(t *testing.T) {
		info := fit()
		info.SecurityOptions = append(info.SecurityOptions, engine.SecurityUserNamespace)
		findings := Engine("web1", info)
		warned := slices.IndexFunc(findings, func(f Finding) bool { return f.ID == DockerUserNamespace })
		if len(Blockers(findings)) != 0 || warned < 0 || findings[warned].Severity() != Warning {
			t.Errorf("findings: got %+v, want no blocking finding and the warning %s", findings, DockerUserNamespace)
		}
	})
}

// The engine that answers is the engine of the server: its socket is a
// Unix socket, and it reports the host name and the kernel release of
// the server.
//
// Spec: HST-032
func TestLocal(t *testing.T) {
	tests := []struct {
		name   string
		change func(info *engine.Info, facts *script.Facts)
		passes bool
		names  string
	}{
		{"the_engine_of_the_server", func(*engine.Info, *script.Facts) {}, true, ""},
		{"a_socket_that_is_a_file", func(_ *engine.Info, f *script.Facts) { f.Socket = script.KindOther }, false, "no Unix socket"},
		{"no_socket", func(_ *engine.Info, f *script.Facts) { f.Socket = script.KindMissing }, false, "no Unix socket"},
		{"another_host_name", func(info *engine.Info, _ *script.Facts) { info.Name = "build-machine" }, false, `"build-machine"`},
		{"another_kernel", func(info *engine.Info, _ *script.Facts) { info.Kernel = "6.8.0-desktop" }, false, `"6.8.0-desktop"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, stated := fit(), facts()
			tt.change(&info, &stated)
			finding := Local("web1", info, stated)
			if finding.ID != DockerLocal || finding.Blocking() == tt.passes || !strings.Contains(finding.Observed, tt.names) {
				t.Errorf("finding: got %+v, want %s that passes: %t and names %q", finding, DockerLocal, tt.passes, tt.names)
			}
			if !tt.passes && finding.Refusal().Code != exit.DockerLocal {
				t.Errorf("refusal: got the code %s, want %s", finding.Refusal().Code, exit.DockerLocal)
			}
		})
	}
}

// A server provides Bash 4.0 or later and the utilities of the fixed
// scripts, and its state directory is the one that server setup prepared
// for the engine that answers.
//
// Spec: HST-037, STA-002, STA-003, REL-024, DST-027
func TestToolsAndState(t *testing.T) {
	t.Run("tools", func(t *testing.T) {
		old, missing := facts(), facts()
		old.BashMajor, old.BashMinor = 3, 2
		missing.MissingTools = []string{"flock", "sync"}
		for name, stated := range map[string]script.Facts{"bash_3": old, "missing_utilities": missing} {
			finding := Tools("web1", stated)
			if !finding.Blocking() || finding.Refusal().Code != exit.PlatformTools {
				t.Errorf("%s: got %+v, want a blocking finding with the code %s", name, finding, exit.PlatformTools)
			}
		}
		if finding := Tools("web1", missing); !strings.Contains(finding.Observed, "flock, sync") {
			t.Errorf("missing utilities: got %q, want both named", finding.Observed)
		}
		if finding := Tools("web1", facts()); finding.Blocking() {
			t.Errorf("a server with every utility: got %+v, want a finding that passes", finding)
		}
	})
	later := []byte(`{"format": 2, "min_tool": "2.0", "engine_id": "engine-of-web1"}`)
	tests := []struct {
		name   string
		change func(f *script.Facts)
		file   func(t *testing.T) VersionFile
		code   exit.Code
		names  string
	}{
		{name: "set_up_for_the_engine_that_answers"},
		{name: "missing", change: func(f *script.Facts) { *f = script.Facts{State: script.KindMissing} }, code: exit.StateDirectoryMissing, names: "starshift server setup"},
		{name: "a_symbolic_link", change: func(f *script.Facts) { f.State = script.KindLink }, code: exit.StateDirectoryUnusable, names: "link"},
		{name: "a_file", change: func(f *script.Facts) { f.State = script.KindOther }, code: exit.StateDirectoryUnusable, names: "no directory"},
		{name: "not_usable_by_the_account", change: func(f *script.Facts) { f.Usable = false }, code: exit.StateDirectoryUnusable, names: "2770"},
		{name: "group_not_passed_on", change: func(f *script.Facts) { f.Setgid = false }, code: exit.StateDirectoryUnusable, names: "2770"},
		{name: "sticky_bit", change: func(f *script.Facts) { f.Sticky = true }, code: exit.StateDirectoryUnusable, names: "sticky"},
		{name: "network_file_system", change: func(f *script.Facts) { f.FileSystem = "nfs4" }, code: exit.StateDirectoryUnusable, names: "nfs4"},
		{name: "file_system_in_user_space", change: func(f *script.Facts) { f.FileSystem = "fuse.sshfs" }, code: exit.StateDirectoryUnusable, names: "fuse.sshfs"},
		{name: "without_the_lock_files", change: func(f *script.Facts) { f.Locks = false }, code: exit.StateDirectoryMissing, names: "server setup has not completed"},
		{
			name: "without_the_file_version", file: func(*testing.T) VersionFile { return VersionFile{Err: &script.MissingError{Path: state.VersionFile}} },
			code: exit.StateDirectoryMissing, names: "server setup has not completed",
		},
		{
			name: "file_version_not_read", file: func(*testing.T) VersionFile { return VersionFile{Err: errors.New("the script failed")} },
			code: exit.StateReadFailed, names: "could not be read",
		},
		{
			name: "file_version_that_is_no_json", file: func(*testing.T) VersionFile { return VersionFile{Content: []byte(`{"format": 1, "eng`)} },
			code: exit.StateRecordUnreadable, names: "never repaired silently",
		},
		{name: "a_later_format", file: func(*testing.T) VersionFile { return VersionFile{Content: later} }, code: exit.StateUnsupportedFormat, names: ""},
		{name: "set_up_for_another_engine", file: func(t *testing.T) VersionFile {
			t.Helper()
			return versionFile(t, "engine-of-a-clone")
		}, code: exit.StateOtherEngine, names: "engine-of-a-clone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stated, file := facts(), versionFile(t, "engine-of-web1")
			if tt.change != nil {
				tt.change(&stated)
			}
			if tt.file != nil {
				file = tt.file(t)
			}
			finding := State("web1", stated, file, "engine-of-web1")
			if finding.ID != StateDirectory || finding.Blocking() != (tt.code != "") {
				t.Fatalf("finding: got %+v, want %s that blocks: %t", finding, StateDirectory, tt.code != "")
			}
			if tt.code == "" {
				return
			}
			refusal := finding.Refusal()
			if refusal.Code != tt.code || refusal.Class != exit.Refused || !strings.Contains(refusal.Message+refusal.Next[0].Action, tt.names) {
				t.Errorf("refusal: got %+v, want the code %s and the words %q", refusal, tt.code, tt.names)
			}
		})
	}
	if !errors.Is(&script.MissingError{Path: state.VersionFile}, fs.ErrNotExist) {
		t.Errorf("a file that is missing: got an error that does not wrap fs.ErrNotExist, want one")
	}
}

// An engine that lists a registry of the configuration as insecure is
// refused; a registry on a loopback address is exempt.
//
// Spec: IMG-004
func TestRegistries(t *testing.T) {
	tests := []struct {
		name       string
		insecure   []string
		registries []string
		listed     string
	}{
		{"a_default_daemon", []string{"127.0.0.0/8", "::1/128"}, []string{"registry.example.com", "ghcr.io"}, ""},
		{"listed_by_its_name", []string{"127.0.0.0/8", "registry.example.com"}, []string{"registry.example.com"}, "registry.example.com"},
		{"listed_with_its_port", []string{"registry.example.com:5000"}, []string{"registry.example.com:5000"}, "registry.example.com:5000"},
		{"another_port_of_the_host", []string{"registry.example.com:5000"}, []string{"registry.example.com"}, ""},
		{"in_a_listed_range", []string{"10.0.0.0/8"}, []string{"10.1.2.3:5000"}, "10.1.2.3:5000 (entry 10.0.0.0/8)"},
		{"outside_a_listed_range", []string{"10.0.0.0/8"}, []string{"192.0.2.7:5000"}, ""},
		{"loopback_address_is_exempt", []string{"127.0.0.0/8"}, []string{"127.0.0.1:15050", "localhost:5000", "[::1]:5000"}, ""},
		{"a_name_in_another_case", []string{"Registry.Example.com"}, []string{"registry.example.com"}, "registry.example.com"},
		{"no_registry", []string{"registry.example.com"}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := fit()
			info.InsecureRegistries = tt.insecure
			finding := Registries("web1", info, tt.registries)
			if finding.ID != DockerInsecureRegistry || finding.Blocking() != (tt.listed != "") || !strings.Contains(finding.Observed, tt.listed) {
				t.Errorf("finding: got %+v, want %s that names %q", finding, DockerInsecureRegistry, tt.listed)
			}
			if tt.listed != "" && (finding.Refusal().Code != exit.DockerInsecureRegistry || !strings.Contains(finding.Remediation, "insecure-registries")) {
				t.Errorf("refusal: got %+v, want the code %s and the entry of the daemon settings", finding.Refusal(), exit.DockerInsecureRegistry)
			}
		})
	}
}

// An identity that the project does not record is recorded, one that
// differs from its record refuses, and two servers with one identity
// refuse with one finding that names both.
//
// Spec: HST-034, HST-035
func TestIdentities(t *testing.T) {
	servers := []Engines{{Server: "web1", Address: "192.0.2.11", ID: "a"}, {Server: "web2", Address: "192.0.2.12", ID: "b"}, {Server: "web3", Address: "192.0.2.13", ID: "c"}}
	t.Run("no_record", func(t *testing.T) {
		findings, record := Identities(servers, nil)
		if len(Blockers(findings)) != 0 || len(record) != 3 || record["web2"] != "b" {
			t.Errorf("got %+v and the record %v, want no blocking finding and every identity to record", findings, record)
		}
	})
	t.Run("recorded_and_equal", func(t *testing.T) {
		findings, record := Identities(servers, map[string]string{"web1": "a", "web2": "b", "web3": "c", "old": "z"})
		if len(Blockers(findings)) != 0 || len(record) != 0 {
			t.Errorf("got %+v and the record %v, want no blocking finding and nothing to record", findings, record)
		}
	})
	t.Run("recorded_and_different", func(t *testing.T) {
		findings, record := Identities(servers, map[string]string{"web1": "a", "web2": "another"})
		blocking := Blockers(findings)
		if len(blocking) != 1 || blocking[0].Server != "web2" || blocking[0].Refusal().Code != exit.DockerIdentity || len(record) != 1 || record["web3"] != "c" {
			t.Fatalf("got %+v and the record %v, want the finding of web2 and the identity of web3 to record", findings, record)
		}
		for _, want := range []string{" b,", "another", "--replace"} {
			if !strings.Contains(blocking[0].Observed+blocking[0].Remediation, want) {
				t.Errorf("finding: got %+v, want both values and the option that records the new one (%q)", blocking[0], want)
			}
		}
	})
	t.Run("duplicate", func(t *testing.T) {
		same := []Engines{servers[0], {Server: "web2", Address: "192.0.2.12", ID: "a"}, servers[2]}
		findings, record := Identities(same, map[string]string{"web1": "a"})
		blocking := Blockers(findings)
		if len(blocking) != 1 || !strings.Contains(blocking[0].Observed, "web1 (192.0.2.11), web2 (192.0.2.12)") || !strings.Contains(blocking[0].Observed, "machine image") || !strings.Contains(blocking[0].Observed, "one server") {
			t.Fatalf("got %+v, want one finding that names both servers with their addresses and both causes", blocking)
		}
		if _, recorded := record["web2"]; recorded || record["web3"] != "c" {
			t.Errorf("record: got %v, want no identity of a server that shares one and the identity of web3", record)
		}
	})
}

// The default network of a project is compared with its options, and an
// object that holds its name without the labels of the project is a
// collision that names both owners.
//
// Spec: NET-003, NET-002, OPR-023
func TestNetworks(t *testing.T) {
	wanted := engine.Network{
		Name: "shop-production-default", Driver: "bridge", IPv6: true, Subnets: []string{"10.0.1.0/24", "fd00::/64"},
		GatewayModeIPv4: engine.GatewayNAT, GatewayModeIPv6: engine.GatewayNAT,
	}
	tests := []struct {
		name   string
		change func(n *engine.Network)
		ipv6   bool
		want   map[string]Severity
	}{
		{"with_its_options", func(*engine.Network) {}, true, nil},
		{"gateway_mode_for_ipv4", func(n *engine.Network) { n.GatewayModeIPv4 = "nat-unprotected" }, true, map[string]Severity{NetGatewayMode: Blocking}},
		{"gateway_mode_for_both", func(n *engine.Network) { n.GatewayModeIPv4, n.GatewayModeIPv6 = "routed", "routed" }, true, map[string]Severity{NetGatewayMode: Blocking}},
		{"no_ipv6_on_a_server_with_ipv6", func(n *engine.Network) { n.IPv6, n.Subnets = false, n.Subnets[:1] }, true, map[string]Severity{NetIPv6Mismatch: Warning}},
		{"no_ipv6_on_a_server_without", func(n *engine.Network) { n.IPv6, n.Subnets = false, n.Subnets[:1] }, false, nil},
		{"internal", func(n *engine.Network) { n.Internal = true }, true, map[string]Severity{NetOptionsDiffer: Warning}},
		{"another_subnet_size", func(n *engine.Network) { n.Subnets = []string{"172.18.0.0/16", "fd00::/64"} }, true, map[string]Severity{NetOptionsDiffer: Warning}},
		{"no_stated_gateway_mode", func(n *engine.Network) { n.GatewayModeIPv4, n.GatewayModeIPv6 = "", "" }, true, map[string]Severity{NetOptionsDiffer: Warning}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			network := wanted
			network.Subnets = slices.Clone(wanted.Subnets)
			tt.change(&network)
			got := map[string]Severity{}
			for _, finding := range DefaultNetwork("web1", network, tt.ipv6) {
				got[finding.ID] = finding.Severity()
				if !strings.Contains(finding.Remediation, "starshift remove") {
					t.Errorf("remedy of %s: got %q, want the removal of what uses the network", finding.ID, finding.Remediation)
				}
			}
			if len(got) != len(tt.want) {
				t.Fatalf("findings: got %v, want %v", got, tt.want)
			}
			for id, severity := range tt.want {
				if got[id] != severity {
					t.Errorf("finding %s: got the severity %q, want %q", id, got[id], severity)
				}
			}
		})
	}
	t.Run("collision", func(t *testing.T) {
		plain := Collision("web1", "network", "a-b-c-default", nil, "a-b", "c")
		owned := Collision("web1", "network", "a-b-c-default", map[string]string{labelProject: "a", labelEnvironment: "b-c"}, "a-b", "c")
		if !plain.Blocking() || plain.Refusal().Code != exit.NameCollision || !strings.Contains(plain.Observed, "carries no labels") {
			t.Errorf("object without labels: got %+v, want the blocking finding name.collision", plain)
		}
		for _, want := range []string{"project a, environment b-c", "project a-b, environment c", "a-b-c-default"} {
			if !strings.Contains(owned.Observed, want) {
				t.Errorf("object of another project: got %q, want it to name %q", owned.Observed, want)
			}
		}
		if !Owned(map[string]string{labelProject: "a", labelEnvironment: "b-c"}, "a", "b-c") || Owned(nil, "a", "b-c") {
			t.Errorf("Owned: got another answer than the labels give")
		}
	})
}

// The findings of a server follow from what was read of it, in the order
// of the requirements, and a check that depends on one that failed is
// skipped.
//
// Spec: OPR-023, HST-033, NET-027
func TestServer(t *testing.T) {
	observed := Observed{Server: "web1", Info: fit(), Facts: facts()}
	observed.Version = versionFile(t, "engine-of-web1")
	if findings := Server(observed); len(Blockers(findings)) != 0 || len(findings) < 8 {
		t.Errorf("a server that is set up: got %+v, want every check passed", findings)
	}
	refused := observed
	refused.Info, refused.Refused = engine.Info{}, errors.New("permission denied while trying to connect to the Docker daemon socket")
	findings := Server(refused)
	if got := failed(findings); !slices.Equal(got, []string{DockerEngine}) {
		t.Errorf("an engine that refuses the account: got the blocking findings %v, want %s alone", got, DockerEngine)
	}
	if index := slices.IndexFunc(findings, func(f Finding) bool { return f.ID == StateDirectory }); index < 0 || findings[index].Result != Skipped || findings[index].Severity() != Info {
		t.Errorf("state directory behind an engine that cannot be reached: got %+v, want the check skipped", findings)
	}
	unread := observed
	unread.Facts, unread.Failed = script.Facts{}, errors.New("the answer of the script was not understood")
	if got := Blockers(Server(unread)); len(got) != 1 || got[0].ID != PlatformTools || got[0].Result != Unknown {
		t.Errorf("facts that could not be read: got %+v, want one finding without a result, which blocks", got)
	}
	without := observed
	without.Facts.IPv6 = false
	if findings := Server(without); len(Blockers(findings)) != 0 || !slices.ContainsFunc(findings, func(f Finding) bool { return f.ID == NetIPv6KernelDisabled && f.Severity() == Info }) {
		t.Errorf("a server without IPv6: got %+v, want the fact %s and no blocking finding", findings, NetIPv6KernelDisabled)
	}
}
