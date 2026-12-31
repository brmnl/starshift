package cli

import (
	"bytes"
	"maps"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// specification is the document that holds the tables of the recognised
// environment variables, seen from this package.
const specification = "../../docs/spec/15-cli-and-output.md"

// Spec: CLI-004
// Spec: CLI-010
func TestVariables_AreThoseOfTheSpecification(t *testing.T) {
	content, err := os.ReadFile(specification)
	if err != nil {
		t.Fatalf("read the specification: got error %v, want none", err)
	}
	_, rest, found := strings.Cut(string(content), "\n### CLI-010 ")
	if !found {
		t.Fatalf("requirement CLI-010 in %s: got none, want it", specification)
	}
	requirement, _, _ := strings.Cut(rest, "\n### ")

	type row struct {
		name         string
		conventional bool
		given        bool
	}
	name := regexp.MustCompile("`([A-Z][A-Z_]*)`")
	var want []row
	conventional, given := false, false
	for _, line := range strings.Split(requirement, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		switch first := strings.TrimSpace(cells[1]); {
		case first == "Variable":
			conventional, given = false, false
		case first == "Conventional variable":
			conventional, given = true, false
		case strings.HasPrefix(first, "Variable that "):
			conventional, given = false, true
		default:
			for _, m := range name.FindAllStringSubmatch(first, -1) {
				want = append(want, row{name: m[1], conventional: conventional, given: given})
			}
		}
	}
	if len(want) == 0 {
		t.Fatalf("variables in the tables of CLI-010: got none, want them")
	}

	var got []row
	for _, v := range variables() {
		got = append(got, row{name: v.name, conventional: v.conventional, given: v.given})
	}
	if !slices.Equal(got, want) {
		t.Errorf("recognised variables:\n got %v\nwant those of CLI-010, %v", got, want)
	}
}

// Spec: CLI-010
func TestEnvironment_Values(t *testing.T) {
	tests := []struct {
		variable string
		value    string
		// wantCause is a part of the cause of the error; it is empty for a
		// value that is accepted.
		wantCause string
	}{
		{variable: "STARSHIFT_OUTPUT", value: "text"},
		{variable: "STARSHIFT_OUTPUT", value: "xml", wantCause: "the value is neither text nor json"},
		{variable: "STARSHIFT_OUTPUT", value: "JSON", wantCause: "the value is neither text nor json"},
		{variable: "STARSHIFT_OUTPUT", value: " json", wantCause: "the value is neither text nor json"},

		{variable: "STARSHIFT_LOG_FILES", value: "on"},
		{variable: "STARSHIFT_LOG_FILES", value: "off"},
		{variable: "STARSHIFT_LOG_FILES", value: "OFF", wantCause: "the value is neither on nor off"},
		{variable: "STARSHIFT_LOG_FILES", value: "0", wantCause: "the value is neither on nor off"},
		{variable: "STARSHIFT_LOG_FILES", value: "false", wantCause: "the value is neither on nor off"},

		{variable: "STARSHIFT_LOG_DIR", value: "/var/log/starshift"},
		{variable: "STARSHIFT_LOG_DIR", value: "/"},
		{variable: "STARSHIFT_LOG_DIR", value: "logs", wantCause: "the value is not an absolute path"},
		{variable: "STARSHIFT_LOG_DIR", value: "./logs", wantCause: "the value is not an absolute path"},
		{variable: "STARSHIFT_LOG_DIR", value: "~/logs", wantCause: "the value is not an absolute path"},

		{variable: "STARSHIFT_LOG_MAX_FILES", value: "1"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "100"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "0", wantCause: "the value is not a whole number from 1"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "-1", wantCause: "the value is not a whole number from 1"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "ten", wantCause: "the value is not a whole number from 1"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "1.5", wantCause: "the value is not a whole number from 1"},
		{variable: "STARSHIFT_LOG_MAX_FILES", value: "99999999999999999999", wantCause: "the number is too large"},

		{variable: "STARSHIFT_LOG_MAX_AGE_DAYS", value: "1"},
		{variable: "STARSHIFT_LOG_MAX_AGE_DAYS", value: "30"},
		{variable: "STARSHIFT_LOG_MAX_AGE_DAYS", value: "0", wantCause: "the value is not a whole number from 1"},
		{variable: "STARSHIFT_LOG_MAX_AGE_DAYS", value: "30d", wantCause: "the value is not a whole number from 1"},

		{variable: "STARSHIFT_SSH_PROFILE", value: "operator"},
		{variable: "STARSHIFT_SSH_PROFILE", value: "isolated"},
		{variable: "STARSHIFT_SSH_PROFILE", value: "ci", wantCause: "the value is neither operator nor isolated"},

		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "ERROR"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "VERBOSE"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "DEBUG1"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "DEBUG2"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "DEBUG3"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "DEBUG", wantCause: "the value is none of ERROR, VERBOSE, DEBUG1, DEBUG2 and DEBUG3"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "debug1", wantCause: "the value is none of ERROR, VERBOSE, DEBUG1, DEBUG2 and DEBUG3"},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", value: "INFO", wantCause: "the value is none of ERROR, VERBOSE, DEBUG1, DEBUG2 and DEBUG3"},

		{variable: "STARSHIFT_VERSION", value: "3f9a2c1"},
		{variable: "STARSHIFT_VERSION", value: "v1.4.2-rc.1"},
		{variable: "STARSHIFT_VERSION", value: "_"},
		{variable: "STARSHIFT_VERSION", value: strings.Repeat("a", 128)},
		{variable: "STARSHIFT_VERSION", value: strings.Repeat("a", 129), wantCause: "the value does not match"},
		{variable: "STARSHIFT_VERSION", value: ".hidden", wantCause: "the value does not match"},
		{variable: "STARSHIFT_VERSION", value: "-1", wantCause: "the value does not match"},
		{variable: "STARSHIFT_VERSION", value: "feature/login", wantCause: "the value does not match"},
		{variable: "STARSHIFT_VERSION", value: "1.4.2+build", wantCause: "the value does not match"},
		{variable: "STARSHIFT_VERSION", value: "1.4.2 ", wantCause: "the value does not match"},

		// Every value of these variables is accepted when the invocation starts.
		{variable: "STARSHIFT_CONFIG", value: "missing.yaml"},
		{variable: "STARSHIFT_KNOWN_HOSTS", value: "not a known hosts line"},
		{variable: "NO_COLOR", value: "0"},

		// The value of a conventional variable is never an error.
		{variable: "CI", value: "maybe"},
		{variable: "TERM", value: "no-such-terminal"},
		{variable: "XDG_STATE_HOME", value: "relative/state"},
		{variable: "XDG_RUNTIME_DIR", value: "relative/run"},
		{variable: "XDG_CACHE_HOME", value: "relative/cache"},
		{variable: "SSH_AUTH_SOCK", value: "no/such/socket"},
		{variable: "PATH", value: "relative"},
		{variable: "HOME", value: "relative"},
		{variable: "USER", value: "no such account"},
		{variable: "LOGNAME", value: "no such account"},
		{variable: "TMPDIR", value: "relative/tmp"},

		// A variable that starshift gives to hooks is no error either,
		// and one of the two alone marks nothing.
		{variable: "STARSHIFT_HOOK", value: "no-such-hook-point"},
		{variable: "STARSHIFT_OPERATION_ID", value: "not an identifier"},
	}
	recognised := map[string]bool{}
	for _, v := range variables() {
		recognised[v.name] = true
	}
	tested := map[string]bool{}
	baseline := run(t, nil, "version")
	for _, tt := range tests {
		tested[tt.variable] = true
		t.Run(tt.variable+"_"+label(tt.value), func(t *testing.T) {
			if !recognised[tt.variable] {
				t.Fatalf("variable %s: got a name that is not recognised, want a variable of the table", tt.variable)
			}
			got := run(t, map[string]string{tt.variable: tt.value}, "version")
			if tt.wantCause == "" {
				if !same(got, baseline) {
					t.Errorf("result: got %+v, want the result without the variable, %+v", got, baseline)
				}
				return
			}
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			if code := codeOf(got.err); code != "usage.invalid_environment_variable" {
				t.Errorf("error code: got %q, want %q", code, "usage.invalid_environment_variable")
			}
			e := structured(got.err)
			if !strings.Contains(e.Message, "the environment variable "+tt.variable+" ") {
				t.Errorf("message: got %q, want it to name %s", e.Message, tt.variable)
			}
			if !strings.Contains(e.Cause, tt.wantCause) {
				t.Errorf("cause: got %q, want it to contain %q", e.Cause, tt.wantCause)
			}
			if len(e.Next) != 1 || !strings.HasPrefix(e.Next[0].Action, "set "+tt.variable+" to ") {
				t.Errorf("next actions: got %v, want one that names %s", e.Next, tt.variable)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want it empty", got.stdout)
			}
			if !strings.Contains(got.stderr, tt.variable) {
				t.Errorf("standard error: got %q, want it to name %s", got.stderr, tt.variable)
			}
		})
	}
	for _, v := range variables() {
		t.Run(v.name+"_is_tested", func(t *testing.T) {
			if !tested[v.name] {
				t.Errorf("values of %s in the test: got none, want one or more", v.name)
			}
		})
		t.Run(v.name+"_empty", func(t *testing.T) {
			if got := run(t, map[string]string{v.name: ""}, "version"); !same(got, baseline) {
				t.Errorf("result with the empty value: got %+v, want the result without the variable, %+v", got, baseline)
			}
		})
	}
}

// Spec: CLI-010
// Spec: CLI-030
func TestEnvironment_EveryInvalidValueIsReported(t *testing.T) {
	env := map[string]string{
		"STARSHIFT_LOG_FILES":   "maybe",
		"STARSHIFT_SSH_PROFILE": "isolated",
		"STARSHIFT_VERSION":     "feature/login",
	}
	tests := []struct {
		name      string
		args      []string
		wantCodes []string
		wantUsage string
	}{
		{
			name:      "two_variables",
			args:      []string{"version", "--output", "json"},
			wantCodes: []string{"usage.invalid_environment_variable", "usage.invalid_environment_variable"},
			wantUsage: "Usage: starshift version [--short] [--output text|json]\n",
		},
		{
			name:      "two_variables_and_the_command_line",
			args:      []string{"--output", "json", "versoin"},
			wantCodes: []string{"usage.invalid_environment_variable", "usage.invalid_environment_variable", "usage.unknown_command"},
			wantUsage: "Usage: starshift [global options] <command> [options] [arguments]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, env, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			doc := decode(t, got.stdout)
			errs, _ := doc["errors"].([]any)
			var codes []string
			var want string
			for _, entry := range errs {
				element, ok := entry.(map[string]any)
				if !ok {
					t.Fatalf("error of the document: got %v, want an object", entry)
				}
				code, _ := element["code"].(string)
				codes = append(codes, code)
				want += layout(t, element)
			}
			if !slices.Equal(codes, tt.wantCodes) {
				t.Errorf("codes of the document: got %v, want %v", codes, tt.wantCodes)
			}
			if doc["exit_class"] != float64(2) || doc["outcome"] != "usage_error" {
				t.Errorf("exit class and outcome of the document: got %v and %v, want 2 and usage_error", doc["exit_class"], doc["outcome"])
			}
			want += tt.wantUsage
			if got.stderr != want {
				t.Errorf("standard error:\n got %q\nwant every error of the document and the synopsis once, %q", got.stderr, want)
			}
			for _, variable := range []string{"STARSHIFT_LOG_FILES", "STARSHIFT_VERSION"} {
				if !strings.Contains(got.stderr, "the environment variable "+variable+" ") {
					t.Errorf("standard error: got %q, want it to name %s", got.stderr, variable)
				}
			}
		})
	}
}

// Spec: CLI-002
// Spec: CLI-010
func TestEnvironment_HelpTakesPrecedence(t *testing.T) {
	env := map[string]string{"STARSHIFT_OUTPUT": "xml", "STARSHIFT_LOG_FILES": "maybe", "STARSHIFT_LOG_MAX_FILES": "0"}
	tests := []struct {
		name string
		args []string
	}{
		{name: "overview", args: []string{"--help"}},
		{name: "command", args: []string{"version", "-h"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, want := run(t, env, tt.args...), run(t, nil, tt.args...)
			if !same(got, want) || got.class != exit.Success {
				t.Errorf("result: got %+v, want the help as without the variables, %+v", got, want)
			}
		})
	}
}

// Spec: CLI-011
func TestEnvironment_VerboseNamesTheVariable(t *testing.T) {
	const note = "The form of the result, json, is set by the environment variable STARSHIFT_OUTPUT.\n"
	// These variables are valid and supply no setting that version uses.
	others := map[string]string{
		"STARSHIFT_SSH_PROFILE": "isolated", "STARSHIFT_LOG_FILES": "off", "STARSHIFT_LOG_DIR": "/var/log/starshift",
		"STARSHIFT_CONFIG": "deploy/app.yaml", "STARSHIFT_VERSION": "3f9a2c1", "NO_COLOR": "1", "CI": "true",
	}
	tests := []struct {
		name       string
		output     string
		args       []string
		wantStderr string
	}{
		{name: "verbose", output: "json", args: []string{"version", "--verbose"}, wantStderr: note},
		{name: "verbose_short_form", output: "json", args: []string{"-v", "version"}, wantStderr: note},
		{name: "verbose_twice", output: "json", args: []string{"version", "-vv"}, wantStderr: note},
		{name: "text_from_the_variable", output: "text", args: []string{"version", "-v"}, wantStderr: "The form of the result, text, is set by the environment variable STARSHIFT_OUTPUT.\n"},
		{name: "not_verbose", output: "json", args: []string{"version"}},
		{name: "quiet", output: "json", args: []string{"version", "--quiet"}},
		{name: "option_on_the_command_line", output: "json", args: []string{"version", "-v", "--output", "json"}},
		{name: "other_value_on_the_command_line", output: "json", args: []string{"version", "-v", "--output", "text"}},
		{name: "variable_not_set", output: "", args: []string{"version", "-v"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := maps.Clone(others)
			env["STARSHIFT_OUTPUT"] = tt.output
			got := run(t, env, tt.args...)
			if got.class != exit.Success {
				t.Errorf("exit class: got %d, want 0", got.class)
			}
			if got.stderr != tt.wantStderr {
				t.Errorf("standard error: got %q, want %q", got.stderr, tt.wantStderr)
			}
		})
	}
}

// commandLines returns command lines that succeed and command lines that
// fail, for the tests that compare runs in different environments. The
// command lines that read a configuration name the files of the project
// of the tests, which inProject provides.
func commandLines() [][]string {
	lines := [][]string{
		{"version"},
		{"version", "--short"},
		{"version", "--output", "json"},
		{"version", "--verbose"},
		{"version", "--quiet", "--no-color"},
		{"--help"},
		{"version", "--help"},
		{"config", "--help"},
		{"config", "validate", "--help"},
		{"config", "validate"},
		{"config", "validate", "--output", "json"},
		{"config", "validate", "--environment", "staging", "--strict", "--allow-unset"},
		{"config", "validate", "--config", "broken.yaml"},
		{"config", "validate", "--config", "broken.yaml", "--output", "json"},
		{"config", "validate", "--config", "missing.yaml"},
		{"config", "show", "--help"},
		{"config", "show"},
		{"config", "show", "--output", "json"},
		{"config", "show", "services.web", "--environment", "staging", "--output", "json"},
		{"config", "show", "services.web.port", "--quiet"},
		{"config", "show", "--config", "broken.yaml"},
		{"config", "show", "--config", "broken.yaml", "--output", "json"},
	}
	for _, f := range failures() {
		if f.env == nil && f.files == nil && f.remote == nil && !f.stdoutFailsOnce {
			lines = append(lines, f.args)
		}
	}
	return lines
}

// variableOf returns the name that a variable would have if it stood for
// the option.
func variableOf(optionName string) string {
	return "STARSHIFT_" + strings.ToUpper(strings.ReplaceAll(optionName, "-", "_"))
}

// Spec: CLI-012
func TestEnvironment_NoVariableStandsForAnOption(t *testing.T) {
	// The defaults that the table of the global options states.
	defaults := map[string]string{
		optionConfig:     "STARSHIFT_CONFIG",
		optionOutput:     "STARSHIFT_OUTPUT",
		optionSSHProfile: "STARSHIFT_SSH_PROFILE",
	}
	recognised := map[string]variable{}
	for _, v := range variables() {
		recognised[v.name] = v
	}

	options := globalOptions()
	for _, cmd := range commands() {
		options = append(options, cmd.options...)
	}
	// Options of the specification that confirm, grant trust, state an
	// outcome, skip a check or select what a command acts on, and that no
	// command of this version has.
	for _, name := range []string{"hooks", "skip-hook", "update-stateful", "allow-dirty", "skip-capacity-check", "apply", "release"} {
		options = append(options, option{name: name})
	}
	for _, opt := range options {
		t.Run(opt.name, func(t *testing.T) {
			name := variableOf(opt.name)
			v, isRecognised := recognised[name]
			wantName, isDefault := defaults[opt.name]
			switch {
			case isDefault:
				if !isRecognised || name != wantName || v.option != opt.name {
					t.Errorf("default of --%s: got the variable %q for the option %q, want %s", opt.name, v.name, v.option, wantName)
				}
			case opt.name == optionVersion:
				// STARSHIFT_VERSION is the version to build (CLI-010,
				// IMG-010). It does not stand for --version of deploy,
				// which names an existing version and skips the build.
				if isRecognised && v.option != "" {
					t.Errorf("variable %s: got it as the default of --%s, want a variable that stands for no option", name, v.option)
				}
			case isRecognised:
				t.Errorf("variable %s: got it recognised, want no variable that stands for --%s", name, opt.name)
			}
		})
	}
	for _, v := range variables() {
		t.Run(v.name, func(t *testing.T) {
			if v.option != "" && defaults[v.option] != v.name {
				t.Errorf("variable %s: got it as the default of --%s, want it to stand for no option", v.name, v.option)
			}
		})
	}

	// Variables that are named after options, set to values that the
	// options would take, change nothing.
	env := map[string]string{"STARSHIFT_FORMAT": "json", "STARSHIFT_JSON": "1", "STARSHIFT_DEBUG": "1"}
	for _, opt := range options {
		if _, isDefault := defaults[opt.name]; isDefault {
			continue
		}
		value := "1"
		if opt.kind.takesValue() {
			value = use(opt)[1]
		}
		env[variableOf(opt.name)] = value
	}
	env["STARSHIFT_ENVIRONMENT"] = "production"
	inProject(t)
	for _, args := range commandLines() {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			got, want := run(t, env, args...), run(t, nil, args...)
			if !same(got, want) {
				t.Errorf("result with the variables: got %+v, want the result without them, %+v", got, want)
			}
		})
	}
}

// validEnvironment returns a valid value for every recognised variable.
func validEnvironment() map[string]string {
	return map[string]string{
		"STARSHIFT_CONFIG":           "deploy/app.yaml",
		"STARSHIFT_OUTPUT":           "json",
		"STARSHIFT_LOG_FILES":        "off",
		"STARSHIFT_LOG_DIR":          "/var/log/starshift",
		"STARSHIFT_LOG_MAX_FILES":    "10",
		"STARSHIFT_LOG_MAX_AGE_DAYS": "7",
		"STARSHIFT_SSH_PROFILE":      "isolated",
		"STARSHIFT_KNOWN_HOSTS":      "web-1.example.org ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA",
		"STARSHIFT_SSH_LOG_LEVEL":    "DEBUG1",
		"STARSHIFT_VERSION":          "3f9a2c1",
		"NO_COLOR":                   "1",
		"CI":                         "true",
		"TERM":                       "dumb",
		"XDG_STATE_HOME":             "/home/operator/.local/state",
		"XDG_RUNTIME_DIR":            "/run/user/1000",
		"XDG_CACHE_HOME":             "/home/operator/.cache",
		"SSH_AUTH_SOCK":              "/run/user/1000/ssh-agent.socket",
		"PATH":                       "/usr/bin:/bin",
		"HOME":                       "/home/operator",
		"USER":                       "operator",
		"LOGNAME":                    "operator",
		"TMPDIR":                     "/tmp",
		"STARSHIFT_HOOK":             "pre-deploy",
		"STARSHIFT_OPERATION_ID":     "5c1e9a0b-3f9a-4c2d-8b1f-4e7a0d4e5f6c",
	}
}

// Spec: CLI-004
// Spec: CLI-010
// Spec: CLI-015
func TestEnvironment_ReadsOnlyRecognisedVariables(t *testing.T) {
	valid := validEnvironment()
	for _, v := range variables() {
		t.Run(v.name, func(t *testing.T) {
			value, ok := valid[v.name]
			if !ok {
				t.Fatalf("valid value of %s in the test: got none, want one", v.name)
			}
			if v.check != nil && v.check(value) != "" {
				t.Errorf("value %q of %s in the test: got it rejected, want a valid value", value, v.name)
			}
		})
	}
	sources := []struct {
		name   string
		getenv func(name string) string
	}{
		{name: "nothing_set", getenv: func(string) string { return "" }},
		{name: "everything_set", getenv: func(name string) string {
			if value, ok := valid[name]; ok {
				return value
			}
			// A variable that is not recognised is set as well, such as
			// the variables by which a CI product is known.
			return "true"
		}},
	}
	inProject(t)
	for _, source := range sources {
		for _, args := range commandLines() {
			t.Run(source.name+"_starshift_"+strings.Join(args, "_"), func(t *testing.T) {
				read := map[string]bool{}
				invoke(t, func(name string) string {
					read[name] = true
					return source.getenv(name)
				}, &bytes.Buffer{}, args...)
				for name := range read {
					if _, ok := valid[name]; !ok {
						t.Errorf("variable read: got %s, want only the recognised variables", name)
					}
				}
			})
		}
	}
}

// Spec: CLI-015
func TestEnvironment_SameResultOnAWorkstationAndInCI(t *testing.T) {
	workstation := map[string]string{"TERM": "xterm-256color", "HOME": "/home/operator", "PATH": "/usr/bin:/bin"}
	runners := []struct {
		name string
		env  map[string]string
	}{
		{name: "ci_true", env: map[string]string{"CI": "true"}},
		{name: "ci_one", env: map[string]string{"CI": "1"}},
		{name: "ci_false", env: map[string]string{"CI": "false"}},
		{name: "dumb_terminal", env: map[string]string{"TERM": "dumb"}},
		{name: "no_terminal_type", env: map[string]string{"TERM": ""}},
		{name: "github_actions", env: map[string]string{"CI": "true", "GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "1", "RUNNER_OS": "Linux"}},
		{name: "gitlab", env: map[string]string{"CI": "true", "GITLAB_CI": "true", "CI_JOB_ID": "1"}},
		{name: "jenkins", env: map[string]string{"JENKINS_URL": "https://ci.example.org/", "BUILD_NUMBER": "1"}},
		{name: "buildkite", env: map[string]string{"CI": "true", "BUILDKITE": "true"}},
		{name: "circleci", env: map[string]string{"CI": "true", "CIRCLECI": "true"}},
		{name: "azure_pipelines", env: map[string]string{"TF_BUILD": "True"}},
		{name: "teamcity", env: map[string]string{"TEAMCITY_VERSION": "2026.1"}},
	}
	inProject(t)
	for _, runner := range runners {
		for _, args := range commandLines() {
			t.Run(runner.name+"_starshift_"+strings.Join(args, "_"), func(t *testing.T) {
				env := maps.Clone(workstation)
				maps.Copy(env, runner.env)
				got, want := run(t, env, args...), run(t, workstation, args...)
				if got.stdout != want.stdout {
					t.Errorf("standard output:\n got %q\nwant the result on a workstation, %q", got.stdout, want.stdout)
				}
				if got.class != want.class || codeOf(got.err) != codeOf(want.err) {
					t.Errorf("exit class and error code: got %d and %q, want those on a workstation, %d and %q", got.class, codeOf(got.err), want.class, codeOf(want.err))
				}
			})
		}
	}
}

// Spec: CLI-010
func FuzzEnvironment(f *testing.F) {
	f.Add("json", "off", "/var/log/starshift", "100", "30", "isolated", "DEBUG1", "3f9a2c1")
	f.Add("", "", "", "", "", "", "", "")
	f.Add("xml", "maybe", "logs", "0", "-1", "ci", "debug", "feature/login")
	f.Add("text", "on", "/", "1", "99999999999999999999", "operator", "ERROR", ".hidden")
	f.Add("JSON", "ON", "~/logs", "007", "1e3", "Operator", "VERBOSE ", strings.Repeat("a", 129))
	f.Add("\x00", "\n", "\xff", "٣", " 1", "operator\n", "DEBUG4", "v1.4.2-rc.1")

	// The rules of the values, stated independently of the checks.
	words := func(values ...string) func(string) bool {
		return func(value string) bool { return slices.Contains(values, value) }
	}
	digits := regexp.MustCompile(`^[0-9]+$`)
	number := func(value string) bool {
		n, ok := new(big.Int).SetString(value, 10)
		return ok && digits.MatchString(value) && n.Sign() > 0 && n.IsInt64()
	}
	rules := []struct {
		variable string
		valid    func(string) bool
	}{
		{variable: "STARSHIFT_OUTPUT", valid: words("text", "json")},
		{variable: "STARSHIFT_LOG_FILES", valid: words("on", "off")},
		{variable: "STARSHIFT_LOG_DIR", valid: func(value string) bool { return strings.HasPrefix(value, "/") }},
		{variable: "STARSHIFT_LOG_MAX_FILES", valid: number},
		{variable: "STARSHIFT_LOG_MAX_AGE_DAYS", valid: number},
		{variable: "STARSHIFT_SSH_PROFILE", valid: words("operator", "isolated")},
		{variable: "STARSHIFT_SSH_LOG_LEVEL", valid: words("ERROR", "VERBOSE", "DEBUG1", "DEBUG2", "DEBUG3")},
		{variable: "STARSHIFT_VERSION", valid: regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`).MatchString},
	}
	f.Fuzz(func(t *testing.T, output, logFiles, logDir, maxFiles, maxAge, profile, logLevel, version string) {
		values := []string{output, logFiles, logDir, maxFiles, maxAge, profile, logLevel, version}
		env := map[string]string{}
		var invalid []string
		for i, rule := range rules {
			env[rule.variable] = values[i]
			if values[i] != "" && !rule.valid(values[i]) {
				invalid = append(invalid, rule.variable)
			}
		}
		got := run(t, env, "version")
		if len(invalid) == 0 {
			if got.class != exit.Success {
				t.Fatalf("exit class with %q: got %d and %v, want 0", env, got.class, got.err)
			}
			return
		}
		if got.class != exit.Usage || codeOf(got.err) != "usage.invalid_environment_variable" {
			t.Fatalf("result with %q: got the exit class %d and the code %q, want 2 and usage.invalid_environment_variable", env, got.class, codeOf(got.err))
		}
		if count := strings.Count(got.stderr, "(usage.invalid_environment_variable)\n"); count != len(invalid) {
			t.Errorf("errors on standard error with %q: got %d, want one for each of %v", env, count, invalid)
		}
		for _, variable := range invalid {
			if !strings.Contains(got.stderr, "the environment variable "+variable+" has an invalid value") {
				t.Errorf("standard error with %q: got %q, want it to name %s", env, got.stderr, variable)
			}
		}
	})
}

// Case CLI-010-9: the error for an invalid value names the variable and
// the values that it takes, and never the value itself. A value that was
// put into the wrong variable, such as a credential, then reaches neither
// the terminal nor the JSON document, and so no log of a CI system.
//
// Spec: CLI-010
func TestEnvironment_InvalidValueIsNotRepeated(t *testing.T) {
	const marker = "made-up-credential-7Qx2"
	variables := []string{
		"STARSHIFT_OUTPUT", "STARSHIFT_LOG_FILES", "STARSHIFT_LOG_DIR", "STARSHIFT_LOG_MAX_FILES",
		"STARSHIFT_LOG_MAX_AGE_DAYS", "STARSHIFT_SSH_PROFILE", "STARSHIFT_SSH_LOG_LEVEL", "STARSHIFT_VERSION",
	}
	for _, variable := range variables {
		for _, args := range [][]string{{"version"}, {"version", "--output", "json"}} {
			t.Run(variable+"_"+args[len(args)-1], func(t *testing.T) {
				// The value is invalid for every variable: it holds a space.
				got := run(t, map[string]string{variable: marker + " x"}, args...)
				if got.class != exit.Usage || codeOf(got.err) != "usage.invalid_environment_variable" {
					t.Fatalf("result: got the exit class %d and the code %q, want 2 and usage.invalid_environment_variable", got.class, codeOf(got.err))
				}
				if !strings.Contains(got.stderr, "the environment variable "+variable+" has an invalid value") {
					t.Errorf("standard error: got %q, want it to name %s", got.stderr, variable)
				}
				if !strings.Contains(got.stderr, "set "+variable+" to ") {
					t.Errorf("standard error: got %q, want the values that %s takes as the next action", got.stderr, variable)
				}
				for stream, text := range map[string]string{"standard error": got.stderr, "standard output": got.stdout} {
					if strings.Contains(text, marker) {
						t.Errorf("%s: got %q, want no part of the value of %s", stream, text, variable)
					}
				}
			})
		}
	}
}
