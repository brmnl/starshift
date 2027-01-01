package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// withAliases returns a valid configuration with the one environment
// production, which every command that reads it has to name, and with the
// given lines under aliases.
func withAliases(lines ...string) string {
	text := "version: 1\nproject: myapp\nimage: registry.example.com/myapp\n" +
		"servers:\n  web-1:\n    host: 192.0.2.10\n" +
		"services:\n  web:\n    port: 8080\n" +
		"environments:\n  production: {}\n"
	if len(lines) > 0 {
		text += "aliases:\n  " + strings.Join(lines, "\n  ") + "\n"
	}
	return text
}

// Spec: HKS-025
// Spec: HKS-026
// Spec: CFG-030
// Spec: CLI-001
// Spec: CLI-003
func TestAlias_BehavesAsTheExpandedCommand(t *testing.T) {
	aliases := withAliases(
		`v: "version --short"`,
		`check: "config validate --environment production"`,
		`json: "config show --output json"`,
		`image: config show image --environment production`,
		`reference: "config show services.${SERVICE} --environment production"`,
		`cfg: config`,
		`manual: config validate --help`,
		`noisy: version -qq`,
	)
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "command_with_an_option", args: []string{"v"}, want: []string{"version", "--short"}},
		// The only environment is production, which no command uses
		// without a selection: the alias is found before an environment is
		// selected, and its option counts as typed.
		{name: "option_that_selects_the_environment", args: []string{"check"}, want: []string{"config", "validate", "--environment", "production"}},
		{name: "environment_that_production_needs", args: []string{"image"}, want: []string{"config", "show", "image", "--environment", "production"}},
		{name: "options_around_the_name", args: []string{"--environment", "production", "json", "services.web"}, want: []string{"--environment", "production", "config", "show", "--output", "json", "services.web"}},
		{name: "typed_option_replaces_that_of_the_value", args: []string{"check", "--environment", "staging"}, want: []string{"config", "validate", "--environment", "staging"}},
		{name: "subcommand_that_the_user_appends", args: []string{"cfg", "validate"}, want: []string{"config", "validate"}},
		{name: "subcommand_that_is_missing", args: []string{"cfg"}, want: []string{"config"}},
		{name: "reference_stays_as_written", args: []string{"reference"}, want: []string{"config", "show", "services.${SERVICE}", "--environment", "production"}},
		{name: "unknown_option_after_the_name", args: []string{"v", "--shrot"}, want: []string{"version", "--short", "--shrot"}},
		{name: "configuration_file_after_the_name", args: []string{"check", "--config", "other.yaml"}, want: []string{"config", "validate", "--environment", "production", "--config", "other.yaml"}},
		{name: "help_in_the_value", args: []string{"manual"}, want: []string{"config", "validate", "--help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, map[string]string{"starshift.yaml": aliases, "other.yaml": aliases})
			env := map[string]string{"SERVICE": "web"}
			got, want := run(t, env, tt.args...), run(t, env, tt.want...)
			want.stderr = "starshift " + strings.Join(tt.want, " ") + "\n" + want.stderr
			if !same(got, want) {
				t.Errorf("starshift %s:\n got %+v\nwant what the expanded command gives after its command line, %+v", strings.Join(tt.args, " "), got, want)
			}
		})
	}
	t.Run("expanded_line_at_the_quiet_verbosity", func(t *testing.T) {
		enter(t, map[string]string{"starshift.yaml": aliases})
		if got := run(t, nil, "v", "--quiet"); got.stderr != "starshift version --short --quiet\n" || got.class != exit.Success {
			t.Errorf("standard error and exit class: got %q and %d, want the expanded command line and 0", got.stderr, got.class)
		}
	})
}

// Spec: HKS-025
// Spec: HKS-026
// Spec: CLI-001
// Spec: CLI-005
func TestExpand(t *testing.T) {
	const name = "a"
	tests := []struct {
		name  string
		words []string
		args  []string
		want  []string
	}{
		{name: "arguments_are_appended", words: []string{"run", "web", "--", "echo"}, args: []string{name, "hello", "there"}, want: []string{"run", "web", "--", "echo", "hello", "there"}},
		{name: "typed_options_after_an_alias_that_passes_arguments_on", words: []string{"run", "web", "--timeout", "1m", "--", "echo"}, args: []string{name, "--timeout", "2m", "--yes"}, want: []string{"run", "web", "--timeout", "1m", "--", "echo", "--timeout", "2m", "--yes"}},
		{name: "typed_end_of_options", words: []string{"run", "web"}, args: []string{name, "--", "echo", "--environment", "x"}, want: []string{"run", "web", "--", "echo", "--environment", "x"}},
		{name: "shell_syntax_is_an_argument", words: []string{"status", "&&", "logs"}, args: []string{name}, want: []string{"status", "&&", "logs"}},
		{name: "option_typed_after", words: []string{"logs", "--environment", "staging", "--services", "web"}, args: []string{name, "--environment", "production", "--services", "worker"}, want: []string{"logs", "--environment", "production", "--services", "worker"}},
		{name: "option_typed_before", words: []string{"logs", "--environment", "staging", "--services", "web"}, args: []string{"--environment", "production", name, "--services", "worker"}, want: []string{"--environment", "production", "logs", "--services", "worker"}},
		{name: "option_with_an_equals_sign", words: []string{"logs", "--services=web", "--environment=staging"}, args: []string{name, "--services=worker"}, want: []string{"logs", "--environment=staging", "--services=worker"}},
		{name: "list_is_replaced_as_a_whole", words: []string{"logs", "--services", "web", "--services", "api"}, args: []string{name, "--services", "worker"}, want: []string{"logs", "--services", "worker"}},
		{name: "option_of_the_command", words: []string{"logs", "--tail", "5", "--services", "web"}, args: []string{name, "--tail", "50"}, want: []string{"logs", "--services", "web", "--tail", "50"}},
		{name: "short_option_replaces_the_long_form", words: []string{"status", "--verbose"}, args: []string{name, "-v"}, want: []string{"status", "-v"}},
		{name: "group_of_short_options", words: []string{"status", "-vq"}, args: []string{name, "--quiet"}, want: []string{"status", "-v", "--quiet"}},
		{name: "typed_confirmation", words: []string{"deploy", "--environment", "production"}, args: []string{name, "--yes"}, want: []string{"deploy", "--environment", "production", "--yes"}},
		{name: "value_that_looks_like_an_alias", words: []string{"logs", "--services", name}, args: []string{name}, want: []string{"logs", "--services", name}},
		{name: "typed_option_whose_value_is_the_name", words: []string{"logs"}, args: []string{"--environment", "x", name, name}, want: []string{"--environment", "x", "logs", name}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(tt.args)
			ln, _ := scan(tt.args, commands())
			if !ln.unknownFirstWord() || ln.word != name {
				t.Fatalf("first word of %q: got %q, want %q", tt.args, ln.word, name)
			}
			if got := expand(tt.args, ln.wordAt, tt.words, commands()); !slices.Equal(got, tt.want) {
				t.Errorf("expanded command line: got %q, want %q", got, tt.want)
			}
			if !slices.Equal(tt.args, before) {
				t.Errorf("command line of the invocation: got it changed to %q, want %q", tt.args, before)
			}
		})
	}
}

// Every command that loads the configuration reports an alias that is not
// valid, and so does the use of that alias.
//
// Spec: HKS-025
// Spec: HKS-026
// Spec: HKS-027
// Spec: CFG-032
// Spec: CFG-035
// Spec: CFG-036
// Spec: CLI-005
func TestAlias_NotValid(t *testing.T) {
	tests := []struct {
		name  string
		alias string
		want  []string
		// unused marks an alias whose name starts a command, or is not
		// that of an alias, so that it cannot be used.
		unused bool
	}{
		{name: "name_of_a_command", alias: `deploy: "deploy --version latest"`, unused: true, want: []string{":14:3: error: aliases.deploy: deploy is a command of starshift and cannot be the name of an alias"}},
		{name: "name_of_a_command_with_subcommands", alias: `config: version`, unused: true, want: []string{"aliases.config: config is a command of starshift"}},
		{name: "reserved_word", alias: `help: version`, want: []string{"aliases.help: help is reserved and cannot be the name of an alias"}},
		{name: "another_alias", alias: `a: "b"`, want: []string{":14:6: error: aliases.a: the first word of the value of the alias a is not a command of starshift", `"b"`}},
		{name: "blank_value", alias: `a: "  "`, want: []string{"the first word of the value of the alias a is not a command of starshift: the value is blank"}},
		{name: "option_before_the_command", alias: `a: "--environment staging logs"`, want: []string{"the first word of the value of the alias a is not a command"}},
		{name: "unknown_subcommand", alias: `a: config vlidate`, want: []string{"the value of the alias a is not a command line of starshift", `"vlidate" is not a subcommand of config`}},
		{name: "unknown_option", alias: `a: logs --services web --no-such-option`, want: []string{"the value of the alias a", "--no-such-option is not an option of logs"}},
		{name: "global_option_that_does_not_apply", alias: `a: version --servers web-1`, want: []string{"the value of the alias a", "--servers does not apply to version"}},
		{name: "option_without_its_value", alias: `a: logs --services`, want: []string{"the value of the alias a", "--services needs a value"}},
		{name: "quote_that_is_not_closed", alias: `a: "run web -- 'echo"`, want: []string{"the value of the alias a has a quote that is not closed"}},
		{name: "confirmation", alias: `ship: "deploy --yes --environment production"`, want: []string{"the alias ship holds the option --yes"}},
		{name: "short_confirmation", alias: `ship: deploy -y`, want: []string{"the alias ship holds the option -y"}},
		{name: "confirmation_in_a_group", alias: `ship: deploy -qy`, want: []string{"the alias ship holds the option -y"}},
		{name: "confirmation_in_quotes", alias: `ship: deploy "--y"es`, want: []string{"the alias ship holds the option --yes"}},
		{name: "fingerprint", alias: `pin: "server trust --fingerprint SHA256:abc"`, want: []string{"the alias pin holds the option --fingerprint"}},
		{name: "trust", alias: `pin: server trust --accept-new`, want: []string{"the alias pin holds the option --accept-new"}},
		{name: "outcome", alias: `answer: recover --hooks completed`, want: []string{"the alias answer holds the option --hooks"}},
		{name: "skipped_check", alias: `a: deploy --skip-hook=scan`, want: []string{"the alias a holds the option --skip-hook"}},
		{name: "allowed_hazard", alias: `a: deploy --allow-ipv6-route-hazard`, want: []string{"the alias a holds the option --allow-ipv6-route-hazard"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, _, _ := strings.Cut(tt.alias, ":")
			enter(t, map[string]string{"starshift.yaml": withAliases(`fine: version`, tt.alias)})
			lines := [][]string{
				{"config", "validate"},
				{"config", "show", "--environment", "production"},
				{"status", "--environment", "production"},
				{"deploy", "--environment", "production", "--version", "v1", "--dry-run", "--offline"},
				{"build", "--environment", "production"},
			}
			if !tt.unused {
				lines = append(lines, []string{name})
			}
			for _, args := range lines {
				got := run(t, nil, args...)
				if got.class != exit.InvalidConfiguration || codeOf(got.err) != "config.invalid" || got.stdout != "" {
					t.Errorf("starshift %s: got the class %d, the code %q and the output %q, want 3, config.invalid and none", strings.Join(args, " "), got.class, codeOf(got.err), got.stdout)
				}
				for _, want := range tt.want {
					if !strings.Contains(got.stderr, want) {
						t.Errorf("standard error of starshift %s:\n got %q\nwant it to contain %q", strings.Join(args, " "), got.stderr, want)
					}
				}
			}
			// Another alias is used although this one is not valid.
			if got := run(t, nil, "fine"); got.class != exit.Success {
				t.Errorf("starshift fine: got the class %d, want 0: only the alias that is used is checked\n%s", got.class, got.stderr)
			}
			if got := run(t, nil, "doctor", "--environment", "production"); got.class != exit.ProblemsFound || !strings.Contains(got.stdout, "the alias") && !strings.Contains(got.stdout, "of an alias") {
				t.Errorf("starshift doctor: got the class %d and the output %q, want 7 and a finding about the alias", got.class, got.stdout)
			}
		})
	}
}

// Spec: HKS-025
// Spec: HKS-027
func TestAlias_Valid(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": withAliases(
		`wipe: "run web -- rm --yes /tmp/cache"`,
		`tail: "logs --services ${SVC}"`,
		`both: "status && logs"`,
		`locks: lock`,
		`quoted: "run web -- echo 'hello world' \\$HOME"`,
		`value: "config show --environment=production --output xml"`,
	)})
	if got := run(t, nil, "config", "validate"); got.class != exit.Success || got.stderr != "" {
		t.Errorf("starshift config validate: got the class %d and the error output %q, want 0 and none", got.class, got.stderr)
	}
	// What no check of the alias finds is a usage error of the expanded
	// command.
	if got := run(t, nil, "value"); got.class != exit.Usage || codeOf(got.err) != "usage.invalid_value" {
		t.Errorf("starshift value: got the class %d and the code %q, want 2 and usage.invalid_value", got.class, codeOf(got.err))
	}
}

// An alias cannot stand in an environment, and a structural problem of the
// key aliases ends the bootstrap stage as well.
//
// Spec: HKS-025
// Spec: CFG-030
func TestAlias_KeyNotValid(t *testing.T) {
	inEnvironment := strings.Replace(withAliases(), "production: {}", "production: {aliases: {c: status}}", 1)
	enter(t, map[string]string{"environment.yaml": inEnvironment, "list.yaml": withAliases() + "aliases: [c]\n", "twice.yaml": withAliases("c: version", "c: status")})
	if got := run(t, nil, "config", "validate", "--config", "environment.yaml"); got.class != exit.InvalidConfiguration || !strings.Contains(got.stderr, "environments.production.aliases") {
		t.Errorf("aliases in an environment: got the class %d and %q, want 3 and a diagnostic at environments.production.aliases", got.class, got.stderr)
	}
	for _, file := range []string{"list.yaml", "twice.yaml"} {
		got := run(t, nil, "c", "--config", file)
		if got.class != exit.InvalidConfiguration || codeOf(got.err) != "config.invalid" || !strings.Contains(got.stderr, `the word "c" is not a command of starshift`) {
			t.Errorf("starshift c --config %s: got the class %d and %q, want 3 and the word that is not a command", file, got.class, got.stderr)
		}
	}
}

// Spec: CFG-030
// Spec: CFG-001
// Spec: HKS-027
// Spec: CLI-003
func TestAlias_WordThatIsNoCommand(t *testing.T) {
	const (
		plain  = "starshift.yaml"
		broken = "version: 1\nproject: [\n"
	)
	declared := withAliases("console: version", "web-logs: logs --services web")
	tests := []struct {
		name      string
		files     map[string]string
		env       map[string]string
		args      []string
		wantClass exit.Class
		wantCode  string
		want      []string
		without   string
	}{
		{name: "no_configuration_file", args: []string{"console"}, wantClass: exit.Usage, wantCode: "usage.unknown_command", want: []string{`"console" is not a command`, "no configuration file was found"}},
		{name: "path_that_names_no_file", files: map[string]string{plain: declared}, args: []string{"--config", "missing.yaml", "console"}, wantClass: exit.Usage, wantCode: "usage.unknown_command"},
		{name: "empty_path", files: map[string]string{plain: declared}, args: []string{"--config=", "console"}, wantClass: exit.Usage, wantCode: "usage.unknown_command"},
		{name: "word_that_is_no_alias", files: map[string]string{plain: declared}, args: []string{"consle"}, wantClass: exit.Usage, wantCode: "usage.unknown_command", want: []string{`"consle" is not a command`, "console, web-logs", `the closest alias is "console"`}},
		{name: "configuration_without_aliases", files: map[string]string{plain: withAliases()}, args: []string{"console"}, wantClass: exit.Usage, wantCode: "usage.unknown_command", want: []string{"starshift.yaml declares no alias"}},
		{name: "two_candidates", files: map[string]string{plain: declared, "starshift.yml": declared}, args: []string{"console"}, wantClass: exit.InvalidConfiguration, wantCode: "config.ambiguous", want: []string{`the word "console" is not a command of starshift`}},
		{name: "syntax_error", files: map[string]string{plain: broken}, args: []string{"ship"}, wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", want: []string{"starshift.yaml:", `the word "ship" is not a command of starshift`}},
		{name: "syntax_error_and_a_command_that_reads_no_file", files: map[string]string{plain: broken}, args: []string{"version"}, wantClass: exit.Success},
		{name: "unknown_key_elsewhere", files: map[string]string{plain: declared + "unknown: 1\n"}, args: []string{"console"}, wantClass: exit.Success},
		{name: "newer_format_version", files: map[string]string{plain: strings.Replace(declared, "version: 1", "version: 99", 1)}, args: []string{"console"}, wantClass: exit.Success},
		// A command never leads to the bootstrap stage: its own loading
		// reports the problems of the file.
		{name: "command_with_an_unknown_key_in_the_file", files: map[string]string{plain: declared + "unknown: 1\n"}, args: []string{"status", "--environment", "production"}, wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", want: []string{"unknown: unknown key"}, without: "not a command"},
		{name: "file_of_the_variable", files: map[string]string{"app.yaml": declared}, env: map[string]string{"STARSHIFT_CONFIG": "app.yaml"}, args: []string{"console"}, wantClass: exit.Success},
		{name: "file_of_the_option_before_the_variable", files: map[string]string{"app.yaml": declared}, env: map[string]string{"STARSHIFT_CONFIG": "missing.yaml"}, args: []string{"--config", "app.yaml", "web-logs", "--tail", "many"}, wantClass: exit.Usage, wantCode: "usage.invalid_value"},
		{name: "two_paths", files: map[string]string{"a.yaml": declared, "b.yaml": declared}, args: []string{"--config", "a.yaml", "--config", "b.yaml", "console"}, wantClass: exit.Usage, wantCode: "usage.conflicting_options"},
		{name: "wrong_option_before_the_word", files: map[string]string{plain: declared}, args: []string{"--colour", "console"}, wantClass: exit.Usage, wantCode: "usage.unknown_option"},
		{name: "invalid_variable_and_a_word", files: map[string]string{plain: declared}, env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, args: []string{"consle"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable", want: []string{"STARSHIFT_LOG_FILES", `"consle" is not a command`}},
		{name: "invalid_variable_and_an_alias", files: map[string]string{plain: declared}, env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, args: []string{"console"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable", without: "not a command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, tt.files)
			got := run(t, tt.env, tt.args...)
			if got.class != tt.wantClass || codeOf(got.err) != tt.wantCode {
				t.Errorf("exit class and code: got %d and %q, want %d and %q\n%s", got.class, codeOf(got.err), tt.wantClass, tt.wantCode, got.stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if tt.without != "" && strings.Contains(got.stderr, tt.without) {
				t.Errorf("standard error:\n got %q\nwant it without %q", got.stderr, tt.without)
			}
		})
	}
}

// What is typed after an alias that holds "--" belongs to the command
// that it passes arguments on to, also an option with the name of one of
// starshift.
//
// Spec: CFG-030
// Spec: HKS-026
func TestAlias_ConfigurationFileAfterTheName(t *testing.T) {
	aliases := withAliases(`console: "run web -- bin/console"`)
	enter(t, map[string]string{"starshift.yaml": aliases, "other.yaml": withAliases(`pass: "run web -- bin/console"`, "plain: version --short")})
	tests := []struct {
		name      string
		args      []string
		wantFirst string
		wantCode  string
	}{
		{name: "option_of_the_command_in_the_container", args: []string{"console", "--config", "missing.ini"}, wantFirst: "starshift run web -- bin/console --config missing.ini\n", wantCode: "usage.environment_required"},
		{name: "alias_of_the_other_file", args: []string{"plain", "--config", "other.yaml"}, wantFirst: "starshift version --short --config other.yaml\n", wantCode: "usage.option_not_applicable"},
		{name: "alias_of_the_other_file_that_passes_arguments_on", args: []string{"pass", "--config", "other.yaml"}, wantFirst: "Error: --config is typed after the alias pass", wantCode: "usage.conflicting_options"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if !strings.HasPrefix(got.stderr, tt.wantFirst) || codeOf(got.err) != tt.wantCode {
				t.Errorf("standard error and code: got %q and %q, want it to start with %q, and %q", got.stderr, codeOf(got.err), tt.wantFirst, tt.wantCode)
			}
		})
	}
}

// Spec: CLI-002
// Spec: CFG-030
// Spec: HKS-025
func TestHelp_Aliases(t *testing.T) {
	builtin := run(t, nil, "--help").stdout
	tests := []struct {
		name  string
		files map[string]string
		args  []string
		// want is the part of the overview about the aliases.
		want       string
		wantStderr string
	}{
		{name: "no_configuration_file", args: []string{"--help"}},
		{name: "no_alias", files: map[string]string{"starshift.yaml": withAliases()}, args: []string{"--help"}},
		{
			name:  "aliases_with_their_values",
			files: map[string]string{"starshift.yaml": withAliases(`v: version`, `web-logs: "logs --services web"`, `odd: "version \e[31m\n -- https://u:hidden@example.com/"`)},
			args:  []string{"--help"},
			want:  "Aliases of the configuration file:\n  v         version\n  web-logs  logs --services web\n  odd       version \\x1b[31m\\n -- https://u:[redacted]@example.com/\n",
		},
		{name: "word_that_is_an_alias", files: map[string]string{"starshift.yaml": withAliases(`v: version`)}, args: []string{"v", "--help"}, want: "Aliases of the configuration file:\n  v  version\n"},
		{name: "file_of_the_option", files: map[string]string{"app.yaml": withAliases(`v: version`)}, args: []string{"--help", "--config", "app.yaml"}, want: "Aliases of the configuration file:\n  v  version\n"},
		{name: "syntax_error", files: map[string]string{"starshift.yaml": "a: [\n"}, args: []string{"--help"}, wantStderr: "Warning: the aliases of the configuration file are not listed: starshift.yaml:"},
		{name: "two_candidates", files: map[string]string{"starshift.yaml": withAliases(), "starshift.yml": withAliases()}, args: []string{"-h"}, wantStderr: "Warning: the aliases of the configuration file are not listed: the configuration file is ambiguous"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, tt.files)
			got := run(t, nil, tt.args...)
			if got.class != exit.Success {
				t.Errorf("exit class: got %d, want 0", got.class)
			}
			want := builtin
			if tt.want != "" {
				want = strings.Replace(builtin, "\nGlobal options:\n", "\n"+tt.want+"\nGlobal options:\n", 1)
			}
			if got.stdout != want {
				t.Errorf("standard output:\n got %q\nwant %q", got.stdout, want)
			}
			if !strings.HasPrefix(got.stderr, tt.wantStderr) || (tt.wantStderr == "") != (got.stderr == "") || strings.Count(got.stderr, "\n") > 1 {
				t.Errorf("standard error: got %q, want one line that starts with %q, or nothing", got.stderr, tt.wantStderr)
			}
		})
	}
}

// Spec: HKS-026
func TestAlias_IsNotExpandedTwice(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": withAliases(`v: version v`)})
	got := run(t, nil, "v")
	if got.class != exit.Usage || codeOf(got.err) != "usage.unexpected_argument" || !strings.HasPrefix(got.stderr, "starshift version v\n") {
		t.Errorf("starshift v: got the class %d, the code %q and %q, want 2, usage.unexpected_argument and one expansion", got.class, codeOf(got.err), got.stderr)
	}
}

// The operation log states the command line that ran and the alias that
// led to it.
//
// Spec: HKS-026
func TestAlias_InTheOperationLog(t *testing.T) {
	dir := enter(t, map[string]string{"starshift.yaml": withAliases(`ship: deploy --environment production`)})
	logFile := filepath.Join(dir, "operation.jsonl")
	var stderr bytes.Buffer
	a := &app{form: outputText, args: []string{"ship", "--log-file", logFile}, inv: Invocation{
		Getenv: func(string) string { return "" },
		Stdout: &bytes.Buffer{},
		Stderr: &stderr,
		Now:    time.Now,
	}}
	a.line, _ = scan(a.args, commands())
	a.present()
	if err := a.expandAlias(t.Context(), commands()); err != nil {
		t.Fatalf("expand the alias: got error %v, want none", err)
	}
	_, closeLogs, err := a.presentRun(&remote{config: &config.Config{Project: "myapp"}, environment: "production"}, commandDeploy, "20270101-120000-8b1f4e7a", false)
	if err != nil {
		t.Fatalf("open the operation log: got error %v, want none", err)
	}
	closeLogs()
	content, err := fs.ReadFile(os.DirFS(dir), "operation.jsonl")
	if err != nil {
		t.Fatalf("read the operation log: got error %v, want the file", err)
	}
	first, _, _ := strings.Cut(string(content), "\n")
	for _, want := range []string{`"alias":"ship"`, `"arguments":["deploy","--environment","production","--log-file",`} {
		if !strings.Contains(first, want) {
			t.Errorf("first line of the operation log:\n got %s\nwant it to contain %s", first, want)
		}
	}
}

// A rule about the relationships of the configuration concerns the
// selected environment only.
//
// Spec: CFG-032
func TestSemanticErrors_OfTheSelectedEnvironment(t *testing.T) {
	text := "version: 1\nproject: myapp\nimage: registry.example.com/myapp\n" +
		"servers:\n  web-1: 192.0.2.10\n  web-2: 192.0.2.11\n" +
		"services:\n  web:\n    port: 8080\n    servers: [web-1]\n" +
		"environments:\n  staging: {}\n" +
		"  production:\n    services: {web: {secrets: [unknown]}}\n" +
		"  moved:\n    servers: {web-1: null}\n"
	enter(t, map[string]string{"starshift.yaml": text})
	tests := []struct {
		environment string
		wantClass   exit.Class
		want        []string
	}{
		{environment: "staging", wantClass: exit.Success},
		{environment: "production", wantClass: exit.InvalidConfiguration, want: []string{"starshift.yaml:14:", "services.web.secrets[0]", "unknown"}},
		{environment: "moved", wantClass: exit.InvalidConfiguration, want: []string{"services.web.servers[0]", "web-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.environment, func(t *testing.T) {
			got := run(t, nil, "deploy", "--environment", tt.environment, "--version", "v1", "--dry-run", "--offline")
			if got.class != tt.wantClass {
				t.Errorf("exit class: got %d, want %d\n%s", got.class, tt.wantClass, got.stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
		})
	}
}

// Whatever the value of an alias holds, a configuration that is valid
// gives no option that counts only when it is typed.
//
// Spec: HKS-025
// Spec: HKS-027
// Spec: CLI-005
// Spec: SEC-032
func FuzzAliasValue(f *testing.F) {
	for _, seed := range []string{
		"deploy", "deploy --yes", "deploy -qy", "deploy \"--y\"es", "deploy --environment --yes", "deploy \\-y", "server trust --accept-new",
		"server trust --fingerprint=SHA256:abc", "deploy --skip-hook scan", "run web -- rm --yes", "lock", "config validate --strict", "-y deploy", "--", "'", "version -",
	} {
		f.Add(seed)
	}
	counts := []string{optionYes, optionAcceptNew, optionFingerprint, optionReplace}
	f.Fuzz(func(t *testing.T, text string) {
		encoded, err := json.Marshal(text)
		if err != nil {
			t.Skip("the text has no JSON form")
		}
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatalf("open the directory of the test: got error %v, want none", err)
		}
		defer func() { _ = root.Close() }()
		if err := root.WriteFile("starshift.yaml", []byte(withAliases("a: "+string(encoded))), 0o600); err != nil {
			t.Fatalf("write the configuration: got error %v, want none", err)
		}
		aliases, err := config.LoadAliases(t.Context(), config.Options{Dir: root.Name()})
		if err != nil {
			return
		}
		words, found, err := aliases.Words("a", checkAlias(commands()))
		if err != nil {
			return
		}
		if !found || len(words) == 0 {
			t.Fatalf("words of %q: got %q and found %t, want the words of a valid alias", text, words, found)
		}
		ln, _ := read(words, commands())
		for name := range ln.given {
			if slices.Contains(counts, name) || strings.HasPrefix(name, "allow-") || strings.HasPrefix(name, "skip-") {
				t.Errorf("alias value %q: got it accepted with the option --%s, want it refused", text, name)
			}
		}
	})
}
