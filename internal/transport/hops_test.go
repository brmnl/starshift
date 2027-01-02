package transport

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// behindJumps returns a server behind the given jump servers.
func behindJumps(jumps ...Hop) Server {
	return Server{Name: "web1", Host: "10.0.0.10", User: "deploy", Port: 2222, Jump: jumps}
}

// Spec: HST-011, HST-015, HST-024
func TestServer_Hops(t *testing.T) {
	bastion := Hop{Host: "Bastion.example.com", User: "ops", Port: 2200}
	inner := Hop{Host: "2001:DB8::5", User: "ops"}
	tests := []struct {
		name            string
		server          Server
		wantOperands    []string
		wantIdentifiers []string
		wantJump        string
	}{
		{name: "direct", server: behindJumps(), wantOperands: []string{"10.0.0.10"}, wantIdentifiers: []string{""}},
		{
			name:            "two_jump_servers",
			server:          behindJumps(bastion, inner),
			wantOperands:    []string{"Bastion.example.com", "2001:DB8::5", "10.0.0.10"},
			wantIdentifiers: []string{"", "bastion.example.com_2200__2001-db8--5_22", "bastion.example.com_2200__2001-db8--5_22__10.0.0.10_2222"},
			wantJump:        "Bastion.example.com,[2001:DB8::5]",
		},
		{
			name:            "host_of_the_server_as_jump_server",
			server:          behindJumps(Hop{Host: "10.0.0.10", User: "ops"}),
			wantOperands:    []string{"jump+1", "10.0.0.10"},
			wantIdentifiers: []string{"", "10.0.0.10_22__10.0.0.10_2222"},
			wantJump:        "jump+1",
		},
		{
			name:            "one_host_three_times_in_two_spellings",
			server:          behindJumps(bastion, Hop{Host: "bastion.EXAMPLE.com", User: "ops", Port: 2201}, Hop{Host: "bastion.example.com", User: "ops"}),
			wantOperands:    []string{"jump+1", "jump+2", "bastion.example.com", "10.0.0.10"},
			wantIdentifiers: []string{"", "bastion.example.com_2200__bastion.example.com_2201", "bastion.example.com_2200__bastion.example.com_2201__bastion.example.com_22", "bastion.example.com_2200__bastion.example.com_2201__bastion.example.com_22__10.0.0.10_2222"},
			wantJump:        "jump+1,jump+2,bastion.example.com",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hops := test.server.hops()
			if len(hops) != len(test.wantOperands) {
				t.Fatalf("hops: got %d, want %d", len(hops), len(test.wantOperands))
			}
			for i, h := range hops {
				if got := h.operand(); got != test.wantOperands[i] {
					t.Errorf("operand of hop %d: got %q, want %q", i+1, got, test.wantOperands[i])
				}
				if got := h.identifier(); got != test.wantIdentifiers[i] {
					t.Errorf("identifier of hop %d: got %q, want %q", i+1, got, test.wantIdentifiers[i])
				}
				if name := h.identifier(); name != "" && !validLookupName(name) {
					t.Errorf("identifier %q: want a valid lookup name", name)
				}
			}
			if got := test.server.own().proxyJump(); got != test.wantJump {
				t.Errorf("ProxyJump of the server: got %q, want %q", got, test.wantJump)
			}
		})
	}
}

// Spec: HST-024
func TestValidLookupName_RouteIdentifier(t *testing.T) {
	long := Server{Name: "web1", Host: strings.Repeat("a", 253), Port: 65535}
	for range maxJumps {
		long.Jump = append(long.Jump, Hop{Host: strings.Repeat("b", 253), Port: 65535})
	}
	identifier := long.own().identifier()
	if !validLookupName(identifier) {
		t.Errorf("identifier of the longest route, %d characters: want a valid lookup name", len(identifier))
	}
	for _, name := range []string{identifier + "a", "a_22__b 22", "a_22__*", "a_22__b\n22", strings.Repeat("a", 254)} {
		if validLookupName(name) {
			t.Errorf("lookup name %q: want it refused", name)
		}
	}
}

// Spec: HST-005, HST-014, HST-015, HST-024, SEC-016
func TestNewConfiguration_InvalidRoutes(t *testing.T) {
	ops := func(host string) Hop { return Hop{Host: host, User: "ops"} }
	both := []Profile{ProfileOperator, ProfileIsolated}
	tests := []struct {
		name     string
		jumps    []Hop
		profiles []Profile
		contains []string
	}{
		{name: "five_jump_servers", jumps: []Hop{ops("a"), ops("b"), ops("c"), ops("d"), ops("e")}, profiles: both, contains: []string{"at most 4"}},
		{name: "host_read_as_an_option", jumps: []Hop{ops("-oProxyCommand=id")}, profiles: both, contains: []string{"jump server 1", "the host"}},
		{name: "host_with_shell_syntax", jumps: []Hop{ops("a"), ops("$(id)")}, profiles: both, contains: []string{"jump server 2", "the host"}},
		{name: "host_with_the_form_of_a_generated_name", jumps: []Hop{ops("jump+1")}, profiles: both, contains: []string{"the host"}},
		{name: "host_with_two_hops", jumps: []Hop{ops("a,b")}, profiles: both, contains: []string{"the host"}},
		{name: "user_read_as_an_option", jumps: []Hop{{Host: "a", User: "-l"}}, profiles: both, contains: []string{"the user"}},
		{name: "port_above_the_range", jumps: []Hop{{Host: "a", User: "ops", Port: 65536}}, profiles: both, contains: []string{"the port"}},
		{name: "no_user_with_the_isolated_profile", jumps: []Hop{{Host: "a"}}, profiles: []Profile{ProfileIsolated}, contains: []string{"needs a user for every jump server"}},
		{
			name:     "one_host_twice_with_the_operator_profile",
			jumps:    []Hop{{Host: "a", User: "ops", Port: 2201}, {Host: "A", User: "ops", Port: 2202}},
			profiles: []Profile{ProfileOperator},
			contains: []string{"servers.web1.jump", "jump server (hop 1, port 2201)", "jump server (hop 2, port 2202)"},
		},
		{
			name:     "host_of_the_server_as_jump_server_with_the_operator_profile",
			jumps:    []Hop{ops("10.0.0.10")},
			profiles: []Profile{ProfileOperator},
			contains: []string{"jump server (hop 1)", "server (hop 2, port 2222)"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, profile := range test.profiles {
				configuration, err := NewConfiguration(Settings{Profile: profile}, []Server{behindJumps(test.jumps...)})
				if configuration != nil {
					t.Errorf("%s profile: got a configuration, want none", profile)
				}
				e := structured(t, err)
				if e.Class != exit.InvalidConfiguration || e.Code != exit.ConfigInvalid || e.Scope.Server != "web1" {
					t.Errorf("%s profile: got %+v, want the class %d and the code %s for web1", profile, e, exit.InvalidConfiguration, exit.ConfigInvalid)
				}
				for _, part := range test.contains {
					if !strings.Contains(e.Message+" "+e.Cause, part) {
						t.Errorf("%s profile: got %q and the cause %q, want %q in them", profile, e.Message, e.Cause, part)
					}
				}
			}
		})
	}
	if _, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{behindJumps(Hop{Host: "a"})}); err != nil {
		t.Errorf("jump server without a user and the operator profile: got the error %v, want none", err)
	}
}

// The process of a jump server receives the generated file and no option
// of a command line, so the file alone holds every protection of a hop.
//
// Spec: HST-011, HST-012, HST-015, HST-016, HST-019, HST-020, HST-024
func TestConfiguration_BehindJumpServers(t *testing.T) {
	bastion := Hop{Host: "bastion.example.com", User: "ops", Port: 2200}
	second := Hop{Host: "2001:db8::5", User: "relay"}
	servers := map[string]struct {
		settings Settings
		server   Server
	}{
		"jumps_isolated": {settings: Settings{Profile: ProfileIsolated}, server: func() Server {
			s := behindJumps(bastion, second)
			s.IdentityFile = "/keys/deploy"
			return s
		}()},
		"jumps_operator":      {settings: Settings{Profile: ProfileOperator, UserConfiguration: true}, server: behindJumps(bastion, Hop{Host: "inner"})},
		"jumps_with_one_host": {settings: Settings{Profile: ProfileIsolated}, server: behindJumps(Hop{Host: "10.0.0.10", User: "ops"})},
		"jumps_with_terminal": {settings: Settings{Profile: ProfileIsolated, Interactive: true}, server: behindJumps(bastion)},
	}
	for name, test := range servers {
		t.Run(name, func(t *testing.T) {
			configuration, err := NewConfiguration(test.settings, []Server{test.server})
			if err != nil {
				t.Fatalf("NewConfiguration: got the error %v, want none", err)
			}
			content := configuration.Content("web1")
			golden(t, "configuration/"+name+".golden", content)
			directives, err := parseConfiguration(content)
			if err != nil {
				t.Fatalf("generated file: %v", err)
			}
			for _, h := range test.server.hops() {
				lines, found := section(directives, directive{"Host", []string{h.operand()}})
				if !found {
					t.Fatalf("generated file: got no section for hop %d, want one under %s", h.index+1, h.operand())
				}
				if got := value(lines, "HostKeyAlias"); got != h.identifier() {
					t.Errorf("HostKeyAlias of hop %d: got %q, want %q", h.index+1, got, h.identifier())
				}
				if test.settings.Profile == ProfileIsolated && (value(lines, "UserKnownHostsFile") != "none" || value(lines, "GlobalKnownHostsFile") != "none") {
					t.Errorf("trust sources of hop %d before they are known: got %v, want none, so that no host key is accepted", h.index+1, lines)
				}
			}
			arguments, err := configuration.ResolveArguments(exampleFile, "web1")
			if err != nil {
				t.Fatalf("ResolveArguments: got the error %v, want none", err)
			}
			if got := argumentAfter(arguments, "-F"); got != "./ssh_config.web1" {
				t.Errorf("-F: got %q, want the path relative to the runtime directory, which holds no character with a meaning for a shell", got)
			}
		})
	}
}
