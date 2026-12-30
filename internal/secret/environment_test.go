package secret

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: SCT-002
func TestResolve_Environment_ValueUnchanged(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "plain", value: "s3cr3t-value"},
		// SCT-002-1: nothing is removed from the value of a variable.
		{name: "trailing_line_feed", value: "s3cr3t-value\n"},
		{name: "two_trailing_line_feeds", value: "s3cr3t-value\n\n"},
		{name: "carriage_return_and_line_feed", value: "s3cr3t-value\r\n"},
		{name: "spaces_around", value: "  s3cr3t value\t"},
		{name: "several_lines", value: "first-line\nsecond-line\n"},
		{name: "not_ascii", value: "pässwörd-für-tests"},
		{name: "one_space", value: " "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.set("MYAPP_API_KEY", tt.value)
			r := p.resolver(Definition{Name: "api_key", Kind: SourceEnvironment, Source: "MYAPP_API_KEY"})
			wantValue(t, r, "api_key", []byte(tt.value))
		})
	}
}

// Spec: SCT-002, SCT-014
func TestResolve_Environment_Failures(t *testing.T) {
	tests := []struct {
		name string
		set  bool
		code exit.Code
	}{
		// SCT-002-2: a variable that is not set.
		{name: "not_set", code: exit.SecretSourceMissing},
		// SCT-002-3: a variable that is set to the empty string.
		{name: "empty", set: true, code: exit.SecretEmpty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			if tt.set {
				p.set("MYAPP_API_KEY", "")
			}
			r := p.resolver(Definition{Name: "api_key", Kind: SourceEnvironment, Source: "MYAPP_API_KEY"})
			wantFailure(t, r, "api_key", tt.code, "environment variable", "MYAPP_API_KEY")
		})
	}
}

// The value is the one that the variable has when the secret is resolved,
// and a later change of the variable changes nothing.
//
// Spec: SCT-002, SCT-011
func TestResolve_Environment_ReadWhenResolved(t *testing.T) {
	p := newProject(t)
	p.set("MYAPP_API_KEY", "value-before-the-resolver")
	r := p.resolver(Definition{Name: "api_key", Kind: SourceEnvironment, Source: "MYAPP_API_KEY"})
	if slices.Contains(p.lookedUp(), "MYAPP_API_KEY") {
		t.Fatalf("lookups before Resolve: got one of MYAPP_API_KEY, want none")
	}
	p.set("MYAPP_API_KEY", "value-at-the-resolution")
	wantValue(t, r, "api_key", []byte("value-at-the-resolution"))
	p.set("MYAPP_API_KEY", "value-after-the-resolution")
	wantValue(t, r, "api_key", []byte("value-at-the-resolution"))
	p.unset("MYAPP_API_KEY")
	wantValue(t, r, "api_key", []byte("value-at-the-resolution"))
}

// environmentOf runs a secret command that prints its environment and
// returns the variables.
func environmentOf(t *testing.T, p *project, command Definition, others ...Definition) map[string]string {
	t.Helper()
	command.Name, command.Kind, command.Source = "printed", SourceCommand, "env"
	r := p.resolver(append([]Definition{command}, others...)...)
	value, failure := resolveOne(t, r, "printed")
	if failure != nil {
		t.Fatalf("the command env: got the failure %v, want its output", failure)
	}
	variables := map[string]string{}
	for _, line := range strings.Split(string(value.Reveal()), "\n") {
		if name, content, found := strings.Cut(line, "="); found {
			variables[name] = content
		}
	}
	return variables
}

// ofShell returns the names of the variables that a shell sets itself.
func ofShell() []string {
	return []string{"PWD", "OLDPWD", "SHLVL", "_"}
}

// Spec: SCT-005
func TestCommand_Environment_Rows(t *testing.T) {
	// A variable of the process that runs the tests, which no row of the
	// table names.
	t.Setenv("STARSHIFT_TEST_PROBE_OF_THE_PROCESS", "probe-of-the-process")

	p := newProject(t)
	fixed := map[string]string{
		"PATH": p.bin + ":/usr/bin:/bin", "HOME": p.home, "USER": "tester", "LOGNAME": "tester", "SHELL": "/bin/sh",
		"LANG": "C", "LC_ALL": "C", "LC_CTYPE": "C", "TZ": "UTC", "TMPDIR": p.home,
		"XDG_CONFIG_HOME": p.home + "/config", "XDG_DATA_HOME": p.home + "/data", "XDG_STATE_HOME": p.home + "/state",
		"XDG_CACHE_HOME": p.home + "/cache", "XDG_RUNTIME_DIR": p.home + "/run", "CI": "true",
	}
	if len(fixed) != len(inherited()) {
		t.Fatalf("variables of the first row in the test: got %d, want %d", len(fixed), len(inherited()))
	}
	for name, value := range fixed {
		p.set(name, value)
	}
	// SCT-005-1: one token is passed on, the other is not.
	p.set("SECRET_STORE_TOKEN", "token-of-the-store")
	p.set("GITHUB_TOKEN", "token-that-stays")
	p.set("AWS_REGION", "eu-test-1")
	p.set("AWS_PROFILE", "")
	p.set("AWSOME", "not-selected")
	p.set("STARSHIFT_CONFIG", "of-the-process")
	p.set("STARSHIFT_HOOK", "of-an-outer-invocation")
	p.set("STORE_ADDRESS", "store.test")

	got := environmentOf(t, p, Definition{
		PassEnvironment: []string{"SECRET_STORE_TOKEN", "AWS_*", "NOT_SET_ANYWHERE", "STAR*", "*", "STORE_ADDRESS", "STORE_ADDRESS"},
	})

	want := map[string]string{
		"STARSHIFT_PROJECT": "shop", "STARSHIFT_ENVIRONMENT": "staging",
		"STARSHIFT_HOOK": "secret", "STARSHIFT_OPERATION_ID": "0123456789abcdef0123456789abcdef",
		"SECRET_STORE_TOKEN": "token-of-the-store", "AWS_REGION": "eu-test-1", "AWS_PROFILE": "", "STORE_ADDRESS": "store.test",
	}
	for name, value := range fixed {
		want[name] = value
	}
	for name, value := range want {
		if content, set := got[name]; !set || content != value {
			t.Errorf("variable %s of the command: got %q (set: %t), want %q", name, content, set, value)
		}
	}
	for name := range got {
		if _, wanted := want[name]; !wanted && !slices.Contains(ofShell(), name) {
			t.Errorf("variable %s of the command: got it, want only the variables of the table of SCT-005", name)
		}
	}
}

// A variable of the first row is passed on only if it is set.
//
// Spec: SCT-005
func TestCommand_Environment_OnlyIfSet(t *testing.T) {
	p := newProject(t)
	got := environmentOf(t, p, Definition{PassEnvironment: []string{"SECRET_STORE_TOKEN", "AWS_*"}})
	for _, name := range inherited() {
		_, set := got[name]
		if want := name == "PATH" || name == "HOME"; set != want {
			t.Errorf("variable %s of the command: got set %t, want %t, because the test sets PATH and HOME only", name, set, want)
		}
	}
	for _, name := range []string{"SECRET_STORE_TOKEN", "AWS_REGION"} {
		if _, set := got[name]; set {
			t.Errorf("variable %s of the command: got it, want none, because it is not set", name)
		}
	}
}

// SCT-005-7 and the rule behind SCT-005-5 and SCT-005-6: a variable that
// a defined secret names as its source reaches no command, whether the
// first row or pass_environment would supply it.
//
// Spec: SCT-005
func TestCommand_Environment_SourceOfASecretIsLeftOut(t *testing.T) {
	p := newProject(t)
	p.set("TZ", "Europe/Zurich")
	p.set("DB_PASSWORD", "password-of-the-database")
	p.set("DB_HOST", "db.test")
	p.set("LANG", "C")
	got := environmentOf(t, p,
		Definition{PassEnvironment: []string{"DB_PASSWORD", "DB_*"}},
		Definition{Name: "zone", Kind: SourceEnvironment, Source: "TZ"},
		Definition{Name: "db_password", Kind: SourceEnvironment, Source: "DB_PASSWORD"},
	)
	for _, name := range []string{"TZ", "DB_PASSWORD"} {
		if content, set := got[name]; set {
			t.Errorf("variable %s of the command: got %q, want none, because a defined secret names it as its source", name, content)
		}
	}
	for name, value := range map[string]string{"DB_HOST": "db.test", "LANG": "C"} {
		if got[name] != value {
			t.Errorf("variable %s of the command: got %q, want %q", name, got[name], value)
		}
	}
}

// SCT-005-2: the command of a secret that runs after another secret was
// resolved does not receive the value of that secret.
//
// Spec: SCT-005
func TestCommand_Environment_HoldsNoOtherSecret(t *testing.T) {
	const first = "value-of-the-first-secret-7b1e"
	p := newProject(t)
	p.set("FROM_VARIABLE", "value-of-the-variable-secret-55aa")
	p.write("from_file", []byte("value-of-the-file-secret-91c3"), 0o600)
	r := p.resolver(
		Definition{Name: "a", Kind: SourceCommand, Source: "printf '%s' '" + first + "'"},
		Definition{Name: "v", Kind: SourceEnvironment, Source: "FROM_VARIABLE"},
		Definition{Name: "f", Kind: SourceFile, Source: "from_file"},
		Definition{Name: "b", Kind: SourceCommand, Source: "env", PassEnvironment: []string{"FROM_*", "A", "a"}},
	)
	for _, name := range []string{"a", "v", "f"} {
		if _, failure := resolveOne(t, r, name); failure != nil {
			t.Fatalf("Resolve(%s): got the failure %v, want a value", name, failure)
		}
	}
	value, failure := resolveOne(t, r, "b")
	if failure != nil {
		t.Fatalf("Resolve(b): got the failure %v, want the environment of its command", failure)
	}
	environment := string(value.Reveal())
	for _, other := range []string{first, "value-of-the-variable-secret-55aa", "value-of-the-file-secret-91c3"} {
		if strings.Contains(environment, other) {
			t.Errorf("environment of the command of b: got the value of another secret in it, want none")
		}
	}
}

// Spec: SCT-005
func TestCommandEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		variables map[string]string
		passed    []string
		sources   []string
		want      []string
	}{
		{
			name: "nothing_set",
			want: []string{"STARSHIFT_PROJECT=shop", "STARSHIFT_ENVIRONMENT=staging", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID=0123456789abcdef0123456789abcdef"},
		},
		{
			name:      "first_row_in_the_order_of_the_table",
			variables: map[string]string{"CI": "1", "PATH": "/usr/bin", "LANG": "", "OTHER": "x"},
			want: []string{
				"PATH=/usr/bin", "LANG=", "CI=1",
				"STARSHIFT_PROJECT=shop", "STARSHIFT_ENVIRONMENT=staging", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID=0123456789abcdef0123456789abcdef",
			},
		},
		{
			name:      "selections_in_their_order_and_each_name_once",
			variables: map[string]string{"B_TWO": "2", "B_ONE": "1", "A": "a", "PATH": "/bin", "BASH_FUNC_x%%": "() { :; }"},
			passed:    []string{"B_*", "A", "B_ONE", "PATH", "BASH_*"},
			want: []string{
				"PATH=/bin",
				"STARSHIFT_PROJECT=shop", "STARSHIFT_ENVIRONMENT=staging", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID=0123456789abcdef0123456789abcdef",
				"B_ONE=1", "B_TWO=2", "A=a", "BASH_FUNC_x%%=() { :; }",
			},
		},
		{
			name:      "reserved_names_and_sources_are_never_passed",
			variables: map[string]string{"STARSHIFT_PROJECT": "other", "STARSHIFT_TOKEN": "t", "S": "s", "SOURCE": "of-a-secret", "HOME": "/home/of-a-secret"},
			passed:    []string{"S*", "STARSHIFT_TOKEN", "SOURCE", "HOME"},
			sources:   []string{"SOURCE", "HOME"},
			want: []string{
				"STARSHIFT_PROJECT=shop", "STARSHIFT_ENVIRONMENT=staging", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID=0123456789abcdef0123456789abcdef",
				"S=s",
			},
		},
		{
			name:      "selections_that_are_no_names_select_nothing",
			variables: map[string]string{"A": "a", "B": "b"},
			passed:    []string{"*", "", "A B", "1A", "A=*", "**", "B"},
			want: []string{
				"STARSHIFT_PROJECT=shop", "STARSHIFT_ENVIRONMENT=staging", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID=0123456789abcdef0123456789abcdef",
				"B=b",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.variables = tt.variables
			definitions := []Definition{{Name: "own", Kind: SourceCommand, Source: "true", PassEnvironment: tt.passed}}
			for _, variable := range tt.sources {
				definitions = append(definitions, Definition{Name: "from_" + strings.ToLower(variable), Kind: SourceEnvironment, Source: variable})
			}
			r := p.resolver(definitions...)
			got := r.commandEnvironment(definitions[0])
			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("commandEnvironment: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Without the functions of the caller no variable is set.
//
// Spec: SCT-002, SCT-005
func TestResolver_WithoutLookup(t *testing.T) {
	definition := Definition{Name: "own", Kind: SourceCommand, Source: "true", PassEnvironment: []string{"A*", "PATH"}}
	r := NewResolver(Options{Definitions: []Definition{definition, {Name: "api_key", Kind: SourceEnvironment, Source: "PATH"}}})
	got := r.commandEnvironment(definition)
	want := []string{"STARSHIFT_PROJECT=", "STARSHIFT_ENVIRONMENT=", "STARSHIFT_HOOK=secret", "STARSHIFT_OPERATION_ID="}
	if !slices.Equal(got, want) {
		t.Errorf("commandEnvironment: got %q, want %q", got, want)
	}
	wantFailure(t, r, "api_key", exit.SecretSourceMissing, "PATH")
}

func TestIsVariableName(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{name: "one_letter", text: "A", want: true},
		{name: "underscore", text: "_", want: true},
		{name: "lower_case_and_digit", text: "a_1", want: true},
		{name: "upper_case", text: "MYAPP_API_KEY", want: true},
		{name: "empty", text: ""},
		{name: "digit_first", text: "1A"},
		{name: "hyphen", text: "A-B"},
		{name: "space", text: "A B"},
		{name: "equals_sign", text: "A="},
		{name: "not_ascii", text: "Ä"},
		{name: "asterisk", text: "A*"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isVariableName(tt.text); got != tt.want {
				t.Errorf("isVariableName(%q): got %t, want %t", tt.text, got, tt.want)
			}
		})
	}
}
