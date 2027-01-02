package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// completionProject is a configuration with servers and a group, services
// of every kind, a task and two environments, one of which adds a server.
const completionProject = `version: 1
project: shop
image: registry.example.com/shop/web
servers:
  web-1: {host: 192.0.2.10, groups: [front]}
  web-2: {host: 192.0.2.11, groups: [front]}
  db-1: 192.0.2.12
services:
  web: {port: 8080, servers: [front]}
  worker: {command: [work], servers: [web-1]}
  db: {image: "postgres:18", stateful: true, servers: [db-1]}
  legacy: {command: [old], enabled: false}
tasks:
  migrate: {service: web, command: [migrate]}
environments:
  staging:
    servers:
      stage-1: 192.0.2.20
  production: {}
`

// candidates runs a request for completion candidates without
// descriptions and returns the candidates and the directive. It fails the
// test when the request writes to standard error or ends with an exit
// class other than 0.
func candidates(t *testing.T, env map[string]string, words ...string) (found []string, directive string) {
	t.Helper()
	got := run(t, env, append([]string{"__completeNoDesc"}, words...)...)
	if got.class != exit.Success || got.stderr != "" {
		t.Fatalf("request for candidates of %q: got the exit class %d and %q on standard error, want 0 and nothing", words, got.class, got.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, ":") {
		t.Fatalf("request for candidates of %q: got %q, want the line of the directive last", words, got.stdout)
	}
	return lines[:len(lines)-1], last
}

// The directives of the completion scripts of the command-line library.
const (
	// directiveFiles lets the shell complete file paths.
	directiveFiles = ":0"
	// directiveNoFiles lets the shell complete nothing beside the
	// candidates.
	directiveNoFiles = ":4"
)

// Spec: CLI-039
// Spec: CLI-004
func TestCompletion_Candidates(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": completionProject})
	tests := []struct {
		name          string
		words         []string
		want          []string
		wantDirective string
	}{
		// Case CLI-039-1.
		{name: "command", words: []string{"dep"}, want: []string{"deploy"}, wantDirective: directiveNoFiles},
		{
			name: "every_first_word", words: []string{""},
			want: []string{
				"init", "deploy", "rollback", "build", "status", "logs", "run", "exec", "service", "releases", "recover", "lock", "volume", "server", "ingress", "config",
				"doctor", "remove", "prune", "version", "completion",
			},
			wantDirective: directiveNoFiles,
		},
		{name: "first_word_after_a_global_option", words: []string{"--environment", "staging", "--quiet", "ver"}, want: []string{"version"}, wantDirective: directiveNoFiles},
		{name: "subcommand", words: []string{"config", ""}, want: []string{"validate", "show", "render", "schema"}, wantDirective: directiveNoFiles},
		{name: "subcommand_with_a_prefix", words: []string{"server", "s"}, want: []string{"setup"}, wantDirective: directiveNoFiles},
		{name: "no_request_after_a_word_that_is_no_command", words: []string{"ship", ""}, wantDirective: directiveNoFiles},
		{name: "no_command_within_a_word", words: []string{"Dep"}, wantDirective: directiveNoFiles},
		// The options of the command being typed, with the global options
		// that apply to it, and none that does not apply.
		{name: "options_of_the_command", words: []string{"deploy", "--se"}, want: []string{"--servers", "--services"}, wantDirective: directiveNoFiles},
		{name: "global_option_that_does_not_apply", words: []string{"version", "--"}, want: []string{"--short", "--output", "--verbose", "--quiet", "--no-color", "--help"}, wantDirective: directiveNoFiles},
		{name: "short_forms", words: []string{"logs", "-"}, wantDirective: directiveNoFiles, want: []string{
			"--release", "--since", "--until", "--tail", "--follow", "-f", "--no-timestamps", "--kept",
			"--config", "--environment", "--servers", "--services", "--verbose", "-v", "--quiet", "-q", "--no-color",
			"--timeout", "--connect-timeout", "--ssh-profile", "--connect-parallel", "--help", "-h",
		}},
		{name: "option_given_before", words: []string{"version", "--short", "--sh"}, wantDirective: directiveNoFiles},
		{name: "option_that_takes_a_list_given_before", words: []string{"deploy", "--servers", "web-1", "--ser"}, want: []string{"--servers", "--services"}, wantDirective: directiveNoFiles},
		{name: "global_options_before_the_command", words: []string{"--co"}, want: []string{"--config", "--connect-timeout", "--connect-parallel"}, wantDirective: directiveNoFiles},
		// Fixed values.
		{name: "output", words: []string{"status", "--output", ""}, want: []string{"text", "json"}, wantDirective: directiveNoFiles},
		{name: "output_after_an_equals_sign", words: []string{"status", "--output=j"}, want: []string{"json"}, wantDirective: directiveNoFiles},
		{name: "output_of_a_command_whose_result_is_a_payload", words: []string{"completion", "--output", ""}, want: []string{"text"}, wantDirective: directiveNoFiles},
		{name: "ssh_profile", words: []string{"lock", "status", "--ssh-profile", "i"}, want: []string{"isolated"}, wantDirective: directiveNoFiles},
		{name: "outcome_of_hook_entries", words: []string{"recover", "--hooks", ""}, want: []string{"completed", "rerun"}, wantDirective: directiveNoFiles},
		{name: "hook_points", words: []string{"build", "--skip-hook", "pre-build,post"}, want: []string{"pre-build,post-build", "pre-build,post-batch", "pre-build,post-deploy"}, wantDirective: directiveNoFiles},
		{name: "number_of_lines", words: []string{"logs", "--tail", ""}, want: []string{"all"}, wantDirective: directiveNoFiles},
		{name: "duration", words: []string{"deploy", "--timeout", ""}, wantDirective: directiveNoFiles},
		{name: "shell", words: []string{"completion", ""}, wantDirective: directiveNoFiles},
		// Names of the configuration file. Without a selection of the
		// environment, the names of every environment.
		{name: "environments", words: []string{"deploy", "--environment", ""}, want: []string{"staging", "production"}, wantDirective: directiveNoFiles},
		{name: "servers_of_every_environment", words: []string{"deploy", "--servers", ""}, want: []string{"web-1", "web-2", "db-1", "stage-1", "front", "all"}, wantDirective: directiveNoFiles},
		{name: "servers_of_the_selected_environment", words: []string{"deploy", "--environment", "production", "--servers", ""}, want: []string{"web-1", "web-2", "db-1", "front", "all"}, wantDirective: directiveNoFiles},
		{name: "environment_that_is_not_declared", words: []string{"deploy", "--environment", "test", "--servers", ""}, wantDirective: directiveNoFiles},
		{name: "term_after_a_comma", words: []string{"status", "--servers", "web-1,w"}, want: []string{"web-1,web-1", "web-1,web-2"}, wantDirective: directiveNoFiles},
		{name: "exclusion", words: []string{"status", "--servers", "front,-w"}, want: []string{"front,-web-1", "front,-web-2"}, wantDirective: directiveNoFiles},
		{name: "combination", words: []string{"status", "--servers=front+d"}, want: []string{"front+db-1"}, wantDirective: directiveNoFiles},
		{name: "enabled_services", words: []string{"status", "--services", ""}, want: []string{"web", "worker", "db", "all"}, wantDirective: directiveNoFiles},
		{name: "stateful_services", words: []string{"deploy", "--update-stateful", ""}, want: []string{"db"}, wantDirective: directiveNoFiles},
		{name: "task_or_service", words: []string{"run", ""}, want: []string{"migrate", "web", "worker", "db"}, wantDirective: directiveNoFiles},
		{name: "second_argument", words: []string{"run", "migrate", ""}, wantDirective: directiveNoFiles},
		{name: "one_service", words: []string{"service", "stop", ""}, want: []string{"web", "worker", "db"}, wantDirective: directiveNoFiles},
		{name: "service_of_logs", words: []string{"logs", "w"}, want: []string{"web", "worker"}, wantDirective: directiveNoFiles},
		{name: "service_of_exec", words: []string{"exec", "w"}, want: []string{"web", "worker"}, wantDirective: directiveNoFiles},
		{name: "argument_that_no_name_completes", words: []string{"releases", ""}, wantDirective: directiveNoFiles},
		// File paths, which the shell completes.
		{name: "configuration_file", words: []string{"deploy", "--config", ""}, wantDirective: directiveFiles},
		{name: "log_file", words: []string{"deploy", "--log-file="}, wantDirective: directiveFiles},
		{name: "arguments_that_are_passed_on", words: []string{"run", "migrate", "--", ""}, wantDirective: directiveFiles},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, directive := candidates(t, nil, tt.words...)
			if !slices.Equal(found, tt.want) || directive != tt.wantDirective {
				t.Errorf("candidates of %q: got %q and the directive %s, want %q and %s", tt.words, found, directive, tt.want, tt.wantDirective)
			}
		})
	}
}

// Case CLI-039-2, and the form of the candidates with their descriptions.
//
// Spec: CLI-039
func TestCompletion_CandidatesWithDescriptions(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": "version: 1\nproject: shop\nimage: registry.example.com/shop/web\nservers:\n  web-1: 192.0.2.10\n" +
		"services:\n  web: {port: 8080}\n  worker: {command: [work]}\n"})
	tests := []struct {
		words []string
		want  string
	}{
		{words: []string{"logs", "--services", ""}, want: "web\tservice\nworker\tservice\nall\tevery enabled service\n:4\n"},
		{words: []string{"dep"}, want: "deploy\tDeploy a version\n:4\n"},
		{words: []string{"version", "--sh"}, want: "--short\tPrint only the version number\n:4\n"},
		{words: []string{"version", "--output", ""}, want: "text\njson\n:4\n"},
		{words: nil, want: ""},
	}
	for _, tt := range tests {
		got := run(t, nil, append([]string{"__complete"}, tt.words...)...)
		if tt.want == "" {
			// Without a word the request completes an empty word.
			tt.want = run(t, nil, "__complete", "").stdout
		}
		if got.stdout != tt.want || got.stderr != "" || got.class != exit.Success {
			t.Errorf("candidates of %q: got %q, %q on standard error and the exit class %d, want %q, nothing and 0", tt.words, got.stdout, got.stderr, got.class, tt.want)
		}
	}
}

// The configuration file that gives the names is the one that the command
// line names with --config, otherwise the one that STARSHIFT_CONFIG names,
// otherwise the one of the current directory. A template file is rendered,
// which has no side effects.
//
// Spec: CLI-039
// Spec: CLI-040
func TestCompletion_ConfigurationFile(t *testing.T) {
	file := func(server string) string {
		return "version: 1\nproject: shop\nimage: registry.example.com/shop/web\nservers:\n  " + server + ": 192.0.2.10\nservices:\n  web: {port: 8080}\n"
	}
	dir := enter(t, map[string]string{
		"starshift.yaml":     file("here-1"),
		"deploy/other.yaml":  file("other-1"),
		"deploy/named.yaml":  file("named-1"),
		"template/app.tmpl":  file("{{ env \"SERVER_NAME\" }}"),
		"template/bad.tmpl":  file("{{ env \"NOT_SET\" }}"),
		"deploy/broken.yaml": "version: 1\nproject: [",
	})
	tests := []struct {
		name  string
		env   map[string]string
		words []string
		want  []string
	}{
		{name: "current_directory", words: []string{"status", "--servers", ""}, want: []string{"here-1", "all"}},
		{name: "variable", env: map[string]string{"STARSHIFT_CONFIG": "deploy/other.yaml"}, words: []string{"status", "--servers", ""}, want: []string{"other-1", "all"}},
		{name: "option", env: map[string]string{"STARSHIFT_CONFIG": "deploy/other.yaml"}, words: []string{"status", "--config", "deploy/named.yaml", "--servers", ""}, want: []string{"named-1", "all"}},
		{name: "option_with_an_equals_sign", words: []string{"status", "--servers", "", "--config=" + filepath.Join(dir, "deploy", "named.yaml")}},
		{name: "option_after_the_word", words: []string{"status", "--config", "deploy/named.yaml", "--servers", "n"}, want: []string{"named-1"}},
		{name: "template", env: map[string]string{"SERVER_NAME": "rendered-1"}, words: []string{"status", "--config", "template/app.tmpl", "--servers", ""}, want: []string{"rendered-1", "all"}},
		// Case CLI-040-3, and the other files that give no names.
		{name: "template_that_fails", words: []string{"status", "--config", "template/bad.tmpl", "--servers", ""}},
		{name: "syntax_error", words: []string{"logs", "--config", "deploy/broken.yaml", "--services", ""}},
		{name: "missing_file", words: []string{"logs", "--config", "deploy/missing.yaml", "--services", ""}},
		{name: "directory", words: []string{"logs", "--config", "deploy", "--services", ""}},
		{name: "empty_path", words: []string{"logs", "--config", "", "--services", ""}},
		{name: "environments_of_a_broken_file", words: []string{"logs", "--config", "deploy/broken.yaml", "--environment", ""}},
		{name: "environment_of_a_file_without_environments", words: []string{"logs", "--environment", ""}, want: []string{"default"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, _ := candidates(t, tt.env, tt.words...)
			if !slices.Equal(found, tt.want) {
				t.Errorf("candidates of %q: got %q, want %q", tt.words, found, tt.want)
			}
		})
	}
}

// Case CLI-039-3, and the script of every shell.
//
// Spec: CLI-039
// Spec: CLI-006
// Spec: CLI-008
func TestCompletion_Script(t *testing.T) {
	// A configuration file that is not valid changes nothing: the command
	// reads none.
	enter(t, map[string]string{"starshift.yaml": "version: 1\nproject: ["})
	for shell, want := range map[string][]string{
		"bash": {"# bash completion V2 for starshift", "__start_starshift", "__complete", "complete -o default -F __start_starshift starshift"},
		"zsh":  {"#compdef starshift", "__complete", "compdef _starshift starshift"},
		"fish": {"# fish completion for starshift", "__complete", "complete -c starshift"},
	} {
		t.Run(shell, func(t *testing.T) {
			got := run(t, map[string]string{"STARSHIFT_OUTPUT": "json"}, "completion", shell)
			if got.class != exit.Success || got.stderr != "" {
				t.Fatalf("completion %s: got the exit class %d and %q on standard error, want 0 and nothing", shell, got.class, got.stderr)
			}
			for _, part := range want {
				if !strings.Contains(got.stdout, part) {
					t.Errorf("script of %s: got\n%s\nwant it to contain %q", shell, got.stdout, part)
				}
			}
			if again := run(t, nil, "completion", "--output", "text", shell, "-q"); again.stdout != got.stdout {
				t.Errorf("script with --output text: got another text, want the same script")
			}
		})
	}
	for _, tt := range []struct {
		args     []string
		wantCode exit.Code
	}{
		{args: []string{"completion", "powershell"}, wantCode: exit.UsageInvalidValue},
		{args: []string{"completion", "Bash"}, wantCode: exit.UsageInvalidValue},
		{args: []string{"completion", ""}, wantCode: exit.UsageInvalidValue},
		{args: []string{"completion"}, wantCode: exit.UsageMissingArgument},
		{args: []string{"completion", "bash", "zsh"}, wantCode: exit.UsageUnexpectedArgument},
		{args: []string{"completion", "bash", "--output", "json"}, wantCode: exit.UsageOptionNotApplicable},
		{args: []string{"completion", "bash", "--environment", "staging"}, wantCode: exit.UsageOptionNotApplicable},
		{args: []string{"completion", "bash", "--config", "starshift.yaml"}, wantCode: exit.UsageOptionNotApplicable},
	} {
		t.Run(strings.Join(tt.args, "_"), func(t *testing.T) {
			got := run(t, nil, tt.args...)
			// The error of --output json is written as a document of the kind
			// error, as for every command (CLI-023).
			if got.class != exit.Usage || codeOf(got.err) != string(tt.wantCode) || (got.stdout != "") != slices.Contains(tt.args, "json") {
				t.Errorf("%q: got the exit class %d, the code %q and %q on standard output, want 2, %s and no script", tt.args, got.class, codeOf(got.err), got.stdout, tt.wantCode)
			}
			if !strings.Contains(got.stderr, "starshift completion bash|zsh|fish") || !strings.Contains(got.stderr, "starshift completion --help") {
				t.Errorf("standard error:\n got %s\nwant the synopsis and the command line of the help", got.stderr)
			}
		})
	}
}

// Spec: CLI-039
// Spec: CLI-002
// Spec: CLI-042
func TestCompletion_Help(t *testing.T) {
	golden := goldenFolder(t, "completion")
	got := run(t, nil, "completion", "--help")
	golden.check(t, "help.golden", got.stdout)
	if got.class != exit.Success || got.stderr != "" {
		t.Errorf("run: got the exit class %d and %q on standard error, want 0 and nothing", got.class, got.stderr)
	}
	if overview := run(t, nil, "--help").stdout; !strings.Contains(overview, "\n  completion  ") {
		t.Errorf("overview:\n got %s\nwant the command completion listed", overview)
	}
}

// Every option that takes a value states what completes it, also where
// nothing does, so that a new option is not forgotten; and every option
// whose check accepts fixed words offers them.
//
// Spec: CLI-039
func TestCompletion_EveryOptionThatTakesAValue(t *testing.T) {
	sources := valueSources()
	for _, cmd := range commands() {
		for _, opt := range cmd.allOptions() {
			if !opt.kind.takesValue() {
				continue
			}
			source, listed := sources[opt.name]
			if !listed {
				t.Errorf("option --%s of %s: got no entry in the table of what completes a value, want one", opt.name, cmd.name)
				continue
			}
			for _, value := range source.Fixed {
				if opt.check != nil && opt.check(value) != "" {
					t.Errorf("option --%s of %s: got the fixed value %q, which its check refuses", opt.name, cmd.name, value)
				}
			}
			if strings.Contains(opt.value, "|") && len(source.Fixed) == 0 {
				t.Errorf("option --%s of %s: got no fixed value, want those of <%s>", opt.name, cmd.name, opt.value)
			}
		}
	}
}
