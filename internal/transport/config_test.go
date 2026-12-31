package transport

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// exampleFile is the path of a generated file in the argument lists of
// the tests that write none.
const exampleFile = "/run/user/1000/starshift/EXAMPLE/ssh_config"

// wantEnforced returns the options of the table of HST-012, written out
// here a second time, as the generated file must hold them for every
// host.
func wantEnforced(interactive bool, connectTimeout string) []directive {
	want := []directive{
		{"StrictHostKeyChecking", []string{"yes"}},
		{"UpdateHostKeys", []string{"no"}},
		{"CheckHostIP", []string{"no"}},
		{"VerifyHostKeyDNS", []string{"no"}},
		{"PreferredAuthentications", []string{"publickey"}},
		{"PubkeyAuthentication", []string{"yes"}},
		{"PasswordAuthentication", []string{"no"}},
		{"KbdInteractiveAuthentication", []string{"no"}},
		{"GSSAPIAuthentication", []string{"no"}},
		{"HostbasedAuthentication", []string{"no"}},
		{"GSSAPIDelegateCredentials", []string{"no"}},
		{"NoHostAuthenticationForLocalhost", []string{"no"}},
	}
	if !interactive {
		want = append(want, directive{"BatchMode", []string{"yes"}})
	}
	return append(want,
		directive{"ForwardAgent", []string{"no"}},
		directive{"ForwardX11", []string{"no"}},
		directive{"Tunnel", []string{"no"}},
		directive{"ClearAllForwardings", []string{"yes"}},
		directive{"PermitLocalCommand", []string{"no"}},
		directive{"RemoteCommand", []string{"none"}},
		directive{"RequestTTY", []string{"no"}},
		directive{"EscapeChar", []string{"none"}},
		directive{"ServerAliveInterval", []string{"15"}},
		directive{"ServerAliveCountMax", []string{"3"}},
		directive{"ConnectTimeout", []string{connectTimeout}},
		directive{"ConnectionAttempts", []string{"1"}},
		directive{"ControlMaster", []string{"no"}},
		directive{"ControlPath", []string{"none"}},
		directive{"ControlPersist", []string{"no"}},
	)
}

// wantCommandLine returns the options that the table of HST-012 marks for
// the command line, in the form of the arguments.
func wantCommandLine(interactive bool) []string {
	want := []string{
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UpdateHostKeys=no",
		"-o", "CheckHostIP=no",
		"-o", "PreferredAuthentications=publickey",
		"-o", "PubkeyAuthentication=yes",
		"-o", "NoHostAuthenticationForLocalhost=no",
	}
	if !interactive {
		want = append(want, "-o", "BatchMode=yes")
	}
	return append(want,
		"-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no",
	)
}

func sameDirectives(got, want []directive) bool {
	return slices.EqualFunc(got, want, func(a, b directive) bool {
		return a.keyword == b.keyword && slices.Equal(a.arguments, b.arguments)
	})
}

// parsed generates the configuration and reads the file of the first
// server back.
func parsed(t *testing.T, settings Settings, servers []Server) []directive {
	t.Helper()
	if len(servers) == 0 {
		t.Fatalf("parsed: got no server, want one or more: every server has a file of its own")
	}
	return parsedOf(t, settings, servers, servers[0].Name)
}

// parsedOf generates the configuration and reads the file of one server
// back.
func parsedOf(t *testing.T, settings Settings, servers []Server, server string) []directive {
	t.Helper()
	configuration, err := NewConfiguration(settings, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	directives, err := parseConfiguration(configuration.Content(server))
	if err != nil {
		t.Fatalf("generated file of %s: got the error %v, want a file that OpenSSH reads as written", server, err)
	}
	return directives
}

// whole returns the text of the generated file of every server, each
// after a line that names the file.
func whole(configuration *Configuration) []byte {
	var text []byte
	for _, server := range configuration.Servers() {
		text = append(text, "### "+configurationName+"."+server+"\n"...)
		text = append(text, configuration.Content(server)...)
	}
	return text
}

// Spec: HST-010, HST-011, HST-012
func TestConfiguration_Golden(t *testing.T) {
	inventory := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy"},
		{Name: "web2", Host: "web2.example.com", User: "deploy", Port: 2222, IdentityFile: "/home/operator/.ssh/deploy"},
		{Name: "db1", Host: "2001:db8::20", User: "root", Port: 22, IdentityFile: "~/keys/deploy key 100%"},
	}
	tests := []struct {
		name     string
		settings Settings
		servers  []Server
	}{
		{
			name:     "operator",
			settings: Settings{Profile: ProfileOperator, UserConfiguration: true},
			servers:  inventory,
		},
		{
			name:     "operator_without_user_configuration",
			settings: Settings{Profile: ProfileOperator},
			servers:  inventory,
		},
		{
			name:     "operator_with_terminal",
			settings: Settings{Profile: ProfileOperator, Interactive: true, UserConfiguration: true},
			servers:  inventory,
		},
		{
			name:     "operator_aliases",
			settings: Settings{Profile: ProfileOperator, UserConfiguration: true},
			servers: []Server{
				{Name: "web1", Host: "prod-web1"},
				{Name: "web2", Host: "prod-web2"},
				{Name: "tools", Host: "198.51.100.7"},
			},
		},
		{
			name:     "isolated",
			settings: Settings{Profile: ProfileIsolated, UserConfiguration: true},
			servers:  inventory,
		},
		{
			name:     "isolated_with_terminal_and_connect_timeout",
			settings: Settings{Profile: ProfileIsolated, Interactive: true, ConnectTimeout: 3 * time.Second},
			servers:  inventory,
		},
		{
			name:     "identity_file_with_special_characters",
			settings: Settings{Profile: ProfileIsolated},
			servers: []Server{
				{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: `/keys/a "quoted" name\with # and 'more' %h $HOME`},
			},
		},
		{
			name:     "no_server",
			settings: Settings{Profile: ProfileOperator, UserConfiguration: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configuration, err := NewConfiguration(test.settings, test.servers)
			if err != nil {
				t.Fatalf("NewConfiguration: got the error %v, want none", err)
			}
			golden(t, "configuration/"+test.name+".golden", whole(configuration))
		})
	}
}

// Spec: HST-011
func TestConfiguration_Parts(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222},
		{Name: "db1", Host: "2001:db8::20", User: "admin"},
	}
	tests := []struct {
		name     string
		settings Settings
		want     []string
	}{
		{
			name:     "operator",
			settings: Settings{Profile: ProfileOperator, UserConfiguration: true},
			want:     []string{"Host *", "Host 203.0.113.10", "Match all"},
		},
		{
			name:     "isolated",
			settings: Settings{Profile: ProfileIsolated, UserConfiguration: true},
			want:     []string{"Host *", "Host 203.0.113.10"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Every server has a file of its own, which holds its section
			// and that of no other server.
			headersOf := func(server string) []string {
				var headers []string
				for _, d := range parsedOf(t, test.settings, servers, server) {
					if d.keyword == "Host" || d.keyword == "Match" {
						headers = append(headers, d.keyword+" "+strings.Join(d.arguments, " "))
					}
				}
				return headers
			}
			if headers := headersOf("web1"); !slices.Equal(headers, test.want) {
				t.Errorf("sections of the file of web1: got %q, want %q, in this order", headers, test.want)
			}
			other := slices.Clone(test.want)
			other[1] = "Host 2001:db8::20"
			if headers := headersOf("db1"); !slices.Equal(headers, other) {
				t.Errorf("sections of the file of db1: got %q, want %q, in this order", headers, other)
			}
			directives := parsed(t, test.settings, servers)
			if len(directives) == 0 || directives[0].keyword != "Host" {
				t.Fatalf("first directive: got %v, want the header of the section for every host", directives)
			}

			// The values of the project stand before the files of the
			// operator, so they take precedence.
			web1, _ := section(directives, directive{"Host", []string{"203.0.113.10"}})
			want := []directive{{"User", []string{"deploy"}}, {"Port", []string{"2222"}}}
			if test.settings.Profile == ProfileIsolated {
				want = append(want, directive{"IdentityFile", []string{"none"}})
			}
			if !sameDirectives(web1, want) {
				t.Errorf("section of web1: got %v, want %v", web1, want)
			}
		})
	}
}

// Spec: HST-010, HST-011
func TestConfiguration_Profiles(t *testing.T) {
	servers := []Server{{Name: "web1", Host: "prod-web1", User: "deploy"}}
	tests := []struct {
		name     string
		settings Settings
		want     []directive
		included bool
	}{
		{
			name:     "operator_with_user_configuration",
			settings: Settings{Profile: ProfileOperator, UserConfiguration: true},
			want:     []directive{{"Include", []string{"~/.ssh/config"}}, {"Include", []string{"/etc/ssh/ssh_config"}}},
			included: true,
		},
		{
			name:     "operator_without_user_configuration",
			settings: Settings{Profile: ProfileOperator},
			want:     []directive{{"Include", []string{"/etc/ssh/ssh_config"}}},
			included: true,
		},
		{
			name:     "isolated",
			settings: Settings{Profile: ProfileIsolated, UserConfiguration: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directives := parsed(t, test.settings, servers)
			last, found := section(directives, directive{"Match", []string{"all"}})
			if found != test.included {
				t.Fatalf("section for the files of the operator: got %t, want %t", found, test.included)
			}
			if !sameDirectives(last, test.want) {
				t.Errorf("included files: got %v, want %v", last, test.want)
			}
			for _, d := range directives {
				if d.keyword == "Include" && !test.included {
					t.Errorf("isolated profile: got %v, want no file other than the generated one", d)
				}
			}
			if test.included && directives[len(directives)-1].keyword != "Include" {
				t.Errorf("last directive: got %v, want the included files after every other part", directives[len(directives)-1])
			}
		})
	}

	t.Run("default_key_files", func(t *testing.T) {
		withFile := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: "/keys/deploy"}}
		tests := []struct {
			name     string
			settings Settings
			servers  []Server
			want     []directive
		}{
			{name: "operator_without_identity", settings: Settings{Profile: ProfileOperator}, servers: servers, want: []directive{{"User", []string{"deploy"}}}},
			{name: "isolated_without_identity", settings: Settings{Profile: ProfileIsolated}, servers: servers, want: []directive{{"User", []string{"deploy"}}, {"IdentityFile", []string{"none"}}}},
			{name: "operator_with_identity", settings: Settings{Profile: ProfileOperator}, servers: withFile, want: []directive{{"User", []string{"deploy"}}, {"IdentityFile", []string{"/keys/deploy"}}, {"IdentitiesOnly", []string{"yes"}}}},
			{name: "isolated_with_identity", settings: Settings{Profile: ProfileIsolated}, servers: withFile, want: []directive{{"User", []string{"deploy"}}, {"IdentityFile", []string{"/keys/deploy"}}, {"IdentitiesOnly", []string{"yes"}}}},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, _ := section(parsed(t, test.settings, test.servers), directive{"Host", []string{test.servers[0].Host}})
				if !sameDirectives(got, test.want) {
					t.Errorf("section of the server: got %v, want %v", got, test.want)
				}
			})
		}
	})

	t.Run("account_with_the_isolated_profile", func(t *testing.T) {
		withoutUser := []Server{{Name: "web1", Host: "203.0.113.10"}}
		if _, err := NewConfiguration(Settings{Profile: ProfileOperator}, withoutUser); err != nil {
			t.Errorf("operator profile, server without user: got the error %v, want none", err)
		}
		_, err := NewConfiguration(Settings{Profile: ProfileIsolated}, withoutUser)
		e := structured(t, err)
		if e.Class != exit.InvalidConfiguration || e.Scope.Server != "web1" || !strings.Contains(e.Message, "servers.web1.user") {
			t.Errorf("isolated profile, server without user: got %+v, want exit class 3 naming the server and the key user", e)
		}
	})

	t.Run("no_profile", func(t *testing.T) {
		if _, err := NewConfiguration(Settings{}, servers); err == nil {
			t.Error("settings without a profile: got no error, want one")
		}
	})
}

// Spec: HST-012
func TestConfiguration_EnforcedOptions(t *testing.T) {
	inventories := map[string][]Server{
		"one_server": {{Name: "tools", Host: "198.51.100.7", User: "deploy"}},
		"servers": {
			{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: "/keys/deploy"},
			{Name: "db1", Host: "db1.example.com", User: "root"},
		},
	}
	tests := []struct {
		name           string
		settings       Settings
		connectTimeout string
	}{
		{name: "operator_without_terminal", settings: Settings{Profile: ProfileOperator, UserConfiguration: true}, connectTimeout: "15"},
		{name: "operator_with_terminal", settings: Settings{Profile: ProfileOperator, Interactive: true, UserConfiguration: true}, connectTimeout: "15"},
		{name: "isolated_without_terminal", settings: Settings{Profile: ProfileIsolated}, connectTimeout: "15"},
		{name: "isolated_with_terminal", settings: Settings{Profile: ProfileIsolated, Interactive: true}, connectTimeout: "15"},
		{name: "shortest_connect_timeout", settings: Settings{Profile: ProfileOperator, ConnectTimeout: time.Second}, connectTimeout: "1"},
		{name: "longest_connect_timeout", settings: Settings{Profile: ProfileOperator, ConnectTimeout: 5 * time.Minute}, connectTimeout: "300"},
		{name: "connect_timeout_with_part_of_a_second", settings: Settings{Profile: ProfileOperator, ConnectTimeout: 1500 * time.Millisecond}, connectTimeout: "2"},
	}
	for _, test := range tests {
		for inventory, servers := range inventories {
			t.Run(test.name+"/"+inventory, func(t *testing.T) {
				// The file of the last server holds the enforced options
				// as that of the first does.
				directives := parsedOf(t, test.settings, servers, servers[len(servers)-1].Name)
				want := wantEnforced(test.settings.Interactive, test.connectTimeout)

				// The section for every host is the first of the file, so
				// that its values are the first that OpenSSH obtains.
				if len(directives) == 0 || directives[0].keyword != "Host" || !slices.Equal(directives[0].arguments, []string{"*"}) {
					t.Fatalf("first directive: got %v, want the header Host *", directives)
				}
				got, _ := section(directives, directive{"Host", []string{"*"}})
				if !sameDirectives(got, want) {
					t.Errorf("enforced options: got %v, want %v", got, want)
				}

				// No later part of the file sets an enforced option.
				enforced := map[string]bool{}
				for _, d := range want {
					enforced[strings.ToLower(d.keyword)] = true
				}
				enforced["batchmode"] = true
				for _, d := range directives[1+len(got):] {
					if enforced[strings.ToLower(d.keyword)] {
						t.Errorf("after the section for every host: got %v, want no enforced option", d)
					}
				}

				for _, list := range arguments(t, test.settings, servers) {
					options := list[slices.Index(list, "-F")+2 : slices.Index(list, "--")]
					if want := wantCommandLine(test.settings.Interactive); !slices.Equal(options, want) {
						t.Errorf("options of the command line: got %q, want %q", options, want)
					}
				}
			})
		}
	}
}

// arguments returns, for every server, the argument list of the process
// that resolves its effective configuration. The lists of the processes
// that open a connection begin with the same file and options: the tests
// of the shared connection, of a session and of the fetch of a host key
// compare them.
func arguments(t *testing.T, settings Settings, servers []Server) [][]string {
	t.Helper()
	configuration, err := NewConfiguration(settings, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	var lists [][]string
	for _, server := range servers {
		list, err := configuration.ResolveArguments(exampleFile, server.Name)
		if err != nil {
			t.Fatalf("ResolveArguments: got the error %v, want none", err)
		}
		lists = append(lists, list)
	}
	return lists
}

// Spec: HST-012
func TestNewConfiguration_ConnectTimeout(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		valid   bool
	}{
		{name: "default", timeout: 0, valid: true},
		{name: "lower_bound", timeout: time.Second, valid: true},
		{name: "upper_bound", timeout: 5 * time.Minute, valid: true},
		{name: "below_the_range", timeout: 999 * time.Millisecond},
		{name: "above_the_range", timeout: 5*time.Minute + time.Millisecond},
		{name: "negative", timeout: -time.Second},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewConfiguration(Settings{Profile: ProfileOperator, ConnectTimeout: test.timeout}, nil)
			if test.valid {
				if err != nil {
					t.Errorf("NewConfiguration: got the error %v, want none", err)
				}
				return
			}
			e := structured(t, err)
			if e.Class != exit.Usage || !strings.Contains(e.Message, "1s") || !strings.Contains(e.Message, "5m") {
				t.Errorf("error: got %+v, want exit class 2 stating the range from 1s to 5m", e)
			}
		})
	}
}

// Spec: HST-014, SEC-016
func TestNewConfiguration_InvalidValues(t *testing.T) {
	valid := Server{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 22, IdentityFile: "/keys/deploy"}
	tests := []struct {
		name   string
		change func(*Server)
		key    string
	}{
		{name: "host_empty", change: func(s *Server) { s.Host = "" }, key: "host"},
		{name: "host_read_as_an_option", change: func(s *Server) { s.Host = "-oProxyCommand=id" }, key: "host"},
		{name: "host_with_a_leading_hyphen", change: func(s *Server) { s.Host = "-web1" }, key: "host"},
		{name: "host_with_shell_syntax", change: func(s *Server) { s.Host = "web1.example.com; reboot" }, key: "host"},
		{name: "host_with_a_space", change: func(s *Server) { s.Host = "web1 ProxyCommand=id" }, key: "host"},
		{name: "host_with_a_line_feed", change: func(s *Server) { s.Host = "web1\n    ProxyCommand touch /tmp/marker" }, key: "host"},
		{name: "host_with_a_carriage_return", change: func(s *Server) { s.Host = "web1\rProxyCommand id" }, key: "host"},
		{name: "host_with_a_tab", change: func(s *Server) { s.Host = "web1\tweb2" }, key: "host"},
		{name: "host_with_a_nul", change: func(s *Server) { s.Host = "web1\x00" }, key: "host"},
		{name: "host_with_a_wildcard", change: func(s *Server) { s.Host = "*" }, key: "host"},
		{name: "host_with_a_question_mark", change: func(s *Server) { s.Host = "web?" }, key: "host"},
		{name: "host_with_a_negation", change: func(s *Server) { s.Host = "!web1" }, key: "host"},
		{name: "host_with_a_comma", change: func(s *Server) { s.Host = "web1,web2" }, key: "host"},
		{name: "host_with_an_account", change: func(s *Server) { s.Host = "root@web1" }, key: "host"},
		{name: "host_with_a_token", change: func(s *Server) { s.Host = "web%h" }, key: "host"},
		{name: "host_with_a_quote", change: func(s *Server) { s.Host = `web1"` }, key: "host"},
		{name: "host_with_a_comment_sign", change: func(s *Server) { s.Host = "web1#" }, key: "host"},
		{name: "host_with_an_equals_sign", change: func(s *Server) { s.Host = "web1=web2" }, key: "host"},
		{name: "host_with_a_slash", change: func(s *Server) { s.Host = "ssh://web1" }, key: "host"},
		{name: "host_in_brackets", change: func(s *Server) { s.Host = "[2001:db8::1]" }, key: "host"},
		{name: "host_with_a_letter_outside_ascii", change: func(s *Server) { s.Host = "wéb1" }, key: "host"},
		{name: "host_too_long", change: func(s *Server) { s.Host = strings.Repeat("a", 254) }, key: "host"},
		{name: "user_with_a_token", change: func(s *Server) { s.User = "deploy%h" }, key: "user"},
		{name: "user_read_as_an_option", change: func(s *Server) { s.User = "-oProxyCommand=id" }, key: "user"},
		{name: "user_with_a_leading_dot", change: func(s *Server) { s.User = ".deploy" }, key: "user"},
		{name: "user_with_a_space", change: func(s *Server) { s.User = "deploy admin" }, key: "user"},
		{name: "user_with_a_line_feed", change: func(s *Server) { s.User = "deploy\nProxyCommand id" }, key: "user"},
		{name: "user_with_an_at_sign", change: func(s *Server) { s.User = "deploy@web1" }, key: "user"},
		{name: "user_with_a_nul", change: func(s *Server) { s.User = "deploy\x00" }, key: "user"},
		{name: "user_too_long", change: func(s *Server) { s.User = strings.Repeat("a", 33) }, key: "user"},
		{name: "port_negative", change: func(s *Server) { s.Port = -1 }, key: "port"},
		{name: "port_above_the_range", change: func(s *Server) { s.Port = 65536 }, key: "port"},
		{name: "port_far_above_the_range", change: func(s *Server) { s.Port = 70000 }, key: "port"},
		{name: "identity_file_relative", change: func(s *Server) { s.IdentityFile = "keys/deploy" }, key: "identity.file"},
		{name: "identity_file_read_as_an_option", change: func(s *Server) { s.IdentityFile = "-oProxyCommand=id" }, key: "identity.file"},
		{name: "identity_file_home_of_another_account", change: func(s *Server) { s.IdentityFile = "~root/.ssh/id_ed25519" }, key: "identity.file"},
		{name: "identity_file_none", change: func(s *Server) { s.IdentityFile = "none" }, key: "identity.file"},
		{name: "identity_file_with_a_line_feed", change: func(s *Server) { s.IdentityFile = "/keys/deploy\n    ProxyCommand touch /tmp/marker" }, key: "identity.file"},
		{name: "identity_file_with_a_carriage_return", change: func(s *Server) { s.IdentityFile = "/keys/deploy\rProxyCommand id" }, key: "identity.file"},
		{name: "identity_file_with_a_tab", change: func(s *Server) { s.IdentityFile = "/keys/de\tploy" }, key: "identity.file"},
		{name: "identity_file_with_a_nul", change: func(s *Server) { s.IdentityFile = "/keys/deploy\x00" }, key: "identity.file"},
		{name: "identity_file_with_a_delete_character", change: func(s *Server) { s.IdentityFile = "/keys/deploy\x7f" }, key: "identity.file"},
		{name: "identity_file_with_a_control_character_above_ascii", change: func(s *Server) { s.IdentityFile = "/keys/deploy\u0085" }, key: "identity.file"},
		{name: "identity_file_with_invalid_utf8", change: func(s *Server) { s.IdentityFile = "/keys/deploy\xff" }, key: "identity.file"},
		{name: "identity_file_with_an_environment_reference", change: func(s *Server) { s.IdentityFile = "/keys/${HOME}/deploy" }, key: "identity.file"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := valid
			test.change(&server)
			for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
				configuration, err := NewConfiguration(Settings{Profile: profile}, []Server{server})
				if configuration != nil {
					t.Errorf("%s profile: got a configuration, want none for an invalid value", profile)
				}
				e := structured(t, err)
				if e.Class != exit.InvalidConfiguration || e.Code != exit.ConfigInvalid {
					t.Errorf("%s profile: got the class %d and the code %s, want %d and %s", profile, e.Class, e.Code, exit.InvalidConfiguration, exit.ConfigInvalid)
				}
				if want := "servers.web1." + test.key; !strings.Contains(e.Message, want) || e.Scope.Server != "web1" {
					t.Errorf("%s profile: got %+v, want the server and the key %s", profile, e, want)
				}
			}
		})
	}

	names := []string{"", "Web1", "web_1", "-web1", "web1-", "web 1", "web1\n# x", "web/1", "..", strings.Repeat("a", 64), "wéb"}
	for _, name := range names {
		t.Run("name_"+visible(name), func(t *testing.T) {
			server := valid
			server.Name = name
			_, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{server})
			e := structured(t, err)
			if e.Class != exit.InvalidConfiguration {
				t.Errorf("class: got %d, want %d", e.Class, exit.InvalidConfiguration)
			}
			if name != "" && strings.Contains(e.Message+e.Cause+e.Scope.Server, name) {
				t.Errorf("error: got %+v, want no repetition of the invalid name", e)
			}
		})
	}
}

// Spec: HST-014
func TestNewConfiguration_AcceptedValues(t *testing.T) {
	tests := []struct {
		name   string
		server Server
	}{
		{name: "host_name", server: Server{Name: "a", Host: "Web-1.Example_internal.COM"}},
		{name: "ipv4", server: Server{Name: "a", Host: "198.51.100.7"}},
		{name: "ipv6", server: Server{Name: "a", Host: "2001:db8::20"}},
		{name: "ipv6_loopback", server: Server{Name: "a", Host: "::1"}},
		{name: "longest_host", server: Server{Name: "a", Host: strings.Repeat("a", 253)}},
		{name: "longest_name", server: Server{Name: strings.Repeat("a", 63), Host: "h"}},
		{name: "name_with_digits_and_hyphen", server: Server{Name: "0-web-9", Host: "h"}},
		{name: "user_with_all_characters", server: Server{Name: "a", Host: "h", User: "_Deploy.user-1"}},
		{name: "user_root", server: Server{Name: "a", Host: "h", User: "root"}},
		{name: "longest_user", server: Server{Name: "a", Host: "h", User: strings.Repeat("u", 32)}},
		{name: "lowest_port", server: Server{Name: "a", Host: "h", Port: 1}},
		{name: "highest_port", server: Server{Name: "a", Host: "h", Port: 65535}},
		{name: "identity_file_absolute", server: Server{Name: "a", Host: "h", IdentityFile: "/home/operator/.ssh/id_ed25519"}},
		{name: "identity_file_in_home", server: Server{Name: "a", Host: "h", IdentityFile: "~/keys/deploy key 100%"}},
		{name: "identity_file_with_a_dollar_sign", server: Server{Name: "a", Host: "h", IdentityFile: "/keys/$HOME/a$"}},
		{name: "identity_file_outside_ascii", server: Server{Name: "a", Host: "h", IdentityFile: "/keys/schlüssel"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directives := parsed(t, Settings{Profile: ProfileOperator}, []Server{test.server})
			got, found := section(directives, directive{"Host", []string{test.server.Host}})
			if !found {
				t.Fatalf("section of the server: got none in %v", directives)
			}
			if user := value(got, "User"); user != test.server.User {
				t.Errorf("User: got %q, want %q", user, test.server.User)
			}
			wantPort := ""
			if test.server.Port != 0 {
				wantPort = strconv.Itoa(test.server.Port)
			}
			if port := value(got, "Port"); port != wantPort {
				t.Errorf("Port: got %q, want %q", port, wantPort)
			}
			if file := value(got, "IdentityFile"); file != strings.ReplaceAll(test.server.IdentityFile, "%", "%%") {
				t.Errorf("IdentityFile: got %q, want %q with every %% doubled", file, test.server.IdentityFile)
			}
		})
	}
}

// Case HST-011-6: servers that share an address have their own values.
// A section of an OpenSSH configuration is selected by the host name
// alone, so each server has a file of its own, which holds its section
// and that of no other server.
//
// Spec: HST-011, HST-004
func TestNewConfiguration_SharedAddress(t *testing.T) {
	tests := []struct {
		name    string
		servers []Server
	}{
		{
			name: "same_address_and_other_port",
			servers: []Server{
				{Name: "a", Host: "203.0.113.10", User: "deploy", Port: 22, IdentityFile: "/keys/a"},
				{Name: "b", Host: "203.0.113.10", User: "admin", Port: 2222, IdentityFile: "/keys/b"},
			},
		},
		{
			name:    "same_name_in_other_case",
			servers: []Server{{Name: "a", Host: "Example.COM", User: "admin", Port: 2201}, {Name: "b", Host: "example.com", User: "deploy", Port: 2202}},
		},
		{
			name:    "different_addresses",
			servers: []Server{{Name: "a", Host: "203.0.113.10", User: "admin"}, {Name: "b", Host: "203.0.113.11", User: "deploy"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configuration, err := NewConfiguration(Settings{Profile: ProfileOperator}, test.servers)
			if err != nil {
				t.Fatalf("NewConfiguration: got the error %v, want none", err)
			}
			for _, server := range test.servers {
				directives := parsedOf(t, Settings{Profile: ProfileOperator}, test.servers, server.Name)
				hosts := 0
				for _, d := range directives {
					if d.keyword == "Host" && !slices.Equal(d.arguments, []string{"*"}) {
						hosts++
					}
				}
				if hosts != 1 {
					t.Errorf("file of %s: got %d sections of a server, want the one of %s", server.Name, hosts, server.Name)
				}
				got, _ := section(directives, directive{"Host", []string{server.Host}})
				if user := value(got, "User"); user != server.User {
					t.Errorf("file of %s: got the user %q, want %q", server.Name, user, server.User)
				}
				if port := value(got, "Port"); server.Port != 0 && port != strconv.Itoa(server.Port) {
					t.Errorf("file of %s: got the port %q, want %d", server.Name, port, server.Port)
				}
				if file := value(got, "IdentityFile"); file != server.IdentityFile {
					t.Errorf("file of %s: got the identity file %q, want %q", server.Name, file, server.IdentityFile)
				}
				// Each process for a server is given the file of that server.
				arguments, err := configuration.ResolveArguments(exampleFile, server.Name)
				if err != nil {
					t.Fatalf("ResolveArguments: got the error %v, want none", err)
				}
				if got, want := argumentAfter(arguments, "-F"), exampleFile+"."+server.Name; got != want {
					t.Errorf("file of the process for %s: got %q, want %q", server.Name, got, want)
				}
			}
		})
	}

	t.Run("one_server_twice", func(t *testing.T) {
		server := Server{Name: "a", Host: "203.0.113.10"}
		if _, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{server, server}); err == nil {
			t.Error("NewConfiguration: got no error, want one for a server that is given twice")
		}
	})
}

// Spec: HST-011, HST-012
func TestResolveArguments_Golden(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: "/home/operator/.ssh/deploy"},
		{Name: "db1", Host: "2001:db8::20", User: "admin"},
	}
	configuration, err := NewConfiguration(Settings{Profile: ProfileIsolated}, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	got, err := configuration.ResolveArguments(exampleFile, "web1")
	if err != nil {
		t.Fatalf("ResolveArguments: got the error %v, want none", err)
	}
	golden(t, "arguments/resolve.golden", []byte(strings.Join(got, "\n")+"\n"))
}

// The argument lists of the processes that open a connection have the
// same form. TestConnect_Arguments, TestStart_Arguments and the test of
// the fetch of a host key check it on the lists that the dialer builds.
//
// Spec: HST-011, SEC-016
func TestResolveArguments_Form(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: "/keys/deploy"},
		{Name: "alias", Host: "prod-web1"},
		{Name: "db1", Host: "2001:db8::20"},
	}
	configuration, err := NewConfiguration(Settings{Profile: ProfileOperator}, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	for _, server := range servers {
		t.Run(server.Name, func(t *testing.T) {
			got, err := configuration.ResolveArguments(exampleFile, server.Name)
			if err != nil {
				t.Fatalf("ResolveArguments: got the error %v, want none", err)
			}
			file := slices.Index(got, "-F")
			if file < 0 || got[file+1] != FileOf(exampleFile, server.Name) || slices.Index(got[file+1:], "-F") >= 0 {
				t.Errorf("arguments: got %q, want -F once, with the generated file of the server", got)
			}
			if n := len(got); n < 2 || got[n-2] != "--" || got[n-1] != server.Host {
				t.Errorf("arguments: got %q, want them to end with -- and the destination %s", got, server.Host)
			}
			if separator := slices.Index(got, "--"); separator != len(got)-2 {
				t.Errorf("arguments: got -- at %d of %q, want it once, before the destination", separator, got)
			}
			// No value of the server stands before the separator,
			// where it could be read as an option.
			for i, argument := range got[:len(got)-2] {
				if i == file+1 {
					// The name of the server ends the name of its file. It
					// holds lower-case letters, digits and hyphens only and
					// stands inside the value of -F.
					argument = strings.TrimSuffix(argument, "."+server.Name)
				}
				for _, value := range []string{server.Host, server.Name, "deploy", "2222", "/keys/deploy"} {
					if strings.Contains(argument, value) {
						t.Errorf("argument %q before --: want no value of the server", argument)
					}
				}
			}
			if got[0] != "-G" {
				t.Errorf("arguments: got %q, want -G first, which prints the configuration and opens no connection", got)
			}
		})
	}

	refusals := []struct {
		name   string
		file   string
		server string
	}{
		{name: "relative_file", file: "ssh_config", server: "web1"},
		{name: "file_read_as_an_option", file: "-oProxyCommand=id", server: "web1"},
		{name: "empty_file", file: "", server: "web1"},
		{name: "file_with_a_nul", file: "/run/ssh_config\x00", server: "web1"},
		{name: "server_without_section", file: exampleFile, server: "web9"},
		{name: "address_in_place_of_the_name", file: exampleFile, server: "203.0.113.10"},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			got, err := configuration.ResolveArguments(test.file, test.server)
			if err == nil || got != nil {
				t.Errorf("ResolveArguments: got %q and the error %v, want no arguments and an error", got, err)
			}
		})
	}
}

// Spec: HST-011, HST-013
func TestClient_Start(t *testing.T) {
	directory := installStandIn(t, behaviour{Output: "OpenSSH_9.9p1\n"})
	variables := map[string]string{
		"PATH":            "." + string(os.PathListSeparator) + directory,
		"HOME":            "/home/operator",
		"USER":            "operator",
		"LOGNAME":         "operator",
		"SSH_AUTH_SOCK":   "/run/user/1000/agent.sock",
		"TERM":            "xterm-256color",
		"LANG":            "de_DE.UTF-8",
		"LC_ALL":          "de_DE.UTF-8",
		"API_TOKEN":       "s3cret",
		"XDG_RUNTIME_DIR": privateDir(t),
		"TMPDIR":          t.TempDir(),
	}
	env := environment(t, variables)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := FindClient(ctx, env)
	if err != nil {
		t.Fatalf("FindClient: got the error %v, want none", err)
	}
	runtime, err := NewRuntimeDir(env)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	t.Cleanup(func() {
		if err := runtime.Remove(); err != nil {
			t.Errorf("Remove: got the error %v, want none", err)
		}
	})
	configuration, err := NewConfiguration(Settings{Profile: ProfileIsolated}, []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy"}})
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	file, err := configuration.Write(runtime)
	if err != nil {
		t.Fatalf("Write: got the error %v, want none", err)
	}
	if want := filepath.Join(runtime.Path(), "ssh_config"); file != want {
		t.Errorf("generated file: got %s, want %s", file, want)
	}
	written, err := fs.ReadFile(os.DirFS(runtime.Path()), "ssh_config.web1")
	if err != nil {
		t.Fatalf("reading the generated file: %v", err)
	}
	if string(written) != string(configuration.Content("web1")) {
		t.Errorf("generated file: got\n%s\nwant\n%s", written, configuration.Content("web1"))
	}
	if got, want := FileOf(file, "web1"), filepath.Join(runtime.Path(), "ssh_config.web1"); got != want {
		t.Errorf("FileOf: got %s, want %s", got, want)
	}

	// The argument list is the same in each case: the environment of a
	// process follows from the agent and the terminal alone.
	arguments, err := configuration.ResolveArguments(file, "web1")
	if err != nil {
		t.Fatalf("ResolveArguments: got the error %v, want none", err)
	}
	tests := []struct {
		name     string
		agent    bool
		terminal bool
		want     []string
	}{
		{
			name: "without_agent",
			want: []string{"PATH=" + directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"},
		},
		{
			name:  "with_agent",
			agent: true,
			want:  []string{"PATH=" + directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator", "SSH_AUTH_SOCK=/run/user/1000/agent.sock"},
		},
		{
			name:     "with_agent_and_terminal",
			agent:    true,
			terminal: true,
			want:     []string{"PATH=" + directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator", "SSH_AUTH_SOCK=/run/user/1000/agent.sock", "TERM=xterm-256color"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// The stand-in records how it was started and contacts nothing.
			if err := command(ctx, client.Path, arguments, env.Client(test.agent, test.terminal)).Run(); err != nil {
				t.Fatalf("starting the stand-in: %v", err)
			}
			r, ok := started(t, directory)
			if !ok {
				t.Fatal("the stand-in was not started")
			}
			if !slices.Equal(r.Args, arguments) {
				t.Errorf("arguments of the process: got %q, want %q", r.Args, arguments)
			}
			if i := slices.Index(r.Args, "-F"); i < 0 || r.Args[i+1] != FileOf(file, "web1") {
				t.Errorf("arguments of the process: got %q, want -F with %s", r.Args, FileOf(file, "web1"))
			}
			if !slices.Equal(r.Env, test.want) {
				t.Errorf("environment of the process: got %q, want %q", r.Env, test.want)
			}
		})
	}

	t.Run("no_variable_set", func(t *testing.T) {
		// The process must not inherit the environment of the tests.
		t.Setenv("STARSHIFT_TEST_MARKER", "inherited")
		if err := command(ctx, client.Path, []string{"-V"}, environment(t, nil).Client(true, true)).Run(); err != nil {
			t.Fatalf("starting the stand-in: %v", err)
		}
		r, _ := started(t, directory)
		if len(r.Env) != 0 {
			t.Errorf("environment of the process: got %q, want none", r.Env)
		}
		if err := command(ctx, client.Path, []string{"-V"}, nil).Run(); err != nil {
			t.Fatalf("starting the stand-in: %v", err)
		}
		r, _ = started(t, directory)
		if len(r.Env) != 0 {
			t.Errorf("environment of the process started with a nil environment: got %q, want none", r.Env)
		}
	})
}

// Spec: HST-011
func TestUserConfigurationExists(t *testing.T) {
	withFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(withFile, ".ssh"), 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(withFile, ".ssh", "config"), []byte("Host *\n"), 0o600); err != nil {
		t.Fatalf("writing a file: %v", err)
	}
	withoutFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(withoutFile, ".ssh"), 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	notAFolder := t.TempDir()
	if err := os.WriteFile(filepath.Join(notAFolder, ".ssh"), nil, 0o600); err != nil {
		t.Fatalf("writing a file: %v", err)
	}
	tests := []struct {
		name    string
		home    string
		want    bool
		wantErr bool
	}{
		{name: "file_exists", home: withFile, want: true},
		{name: "no_file", home: withoutFile},
		{name: "no_folder", home: t.TempDir()},
		{name: "no_home", home: filepath.Join(withoutFile, "missing")},
		{name: "folder_is_a_file", home: notAFolder, wantErr: true},
		{name: "relative_home", home: "home", wantErr: true},
		{name: "empty_home", home: "", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := UserConfigurationExists(test.home)
			if got != test.want || (err != nil) != test.wantErr {
				t.Errorf("UserConfigurationExists: got %t and the error %v, want %t and an error: %t", got, err, test.want, test.wantErr)
			}
		})
	}
}
