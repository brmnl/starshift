package subprocess

import (
	"slices"
	"testing"
)

// parentOf returns the environment of a starshift process of a test: the
// given variables, and the given names withheld. The names that were
// looked up are appended to looked.
func parentOf(variables map[string]string, withheld []string, looked *[]string) Parent {
	return Parent{
		Lookup: func(name string) (string, bool) {
			if looked != nil {
				*looked = append(*looked, name)
			}
			value, set := variables[name]
			return value, set
		},
		Environ: func() []string {
			var entries []string
			for name, value := range variables {
				entries = append(entries, name+"="+value)
			}
			return entries
		},
		Withheld: func(name string) bool { return slices.Contains(withheld, name) },
	}
}

// The first row of the tables of HKS-006 and SCT-005.
//
// Spec: HKS-006, SCT-005
func TestInherited(t *testing.T) {
	want := []string{
		"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "CI",
	}
	if got := Inherited(); !slices.Equal(got, want) {
		t.Errorf("Inherited: got %q, want %q", got, want)
	}
}

// Spec: HKS-006, SCT-005
func TestEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		variables map[string]string
		withheld  []string
		// build puts the environment together.
		build func(e *Environment)
		want  []string
	}{
		{
			name:  "nothing_added",
			build: func(*Environment) {},
			want:  []string{},
		},
		{
			name:      "nothing_of_the_process_without_a_call",
			variables: map[string]string{"PATH": "/usr/bin", "HOME": "/home/tester", "GITHUB_TOKEN": "token-that-stays"},
			build:     func(e *Environment) { e.Set("OWN", "value") },
			want:      []string{"OWN=value"},
		},
		{
			name:      "first_row_in_the_order_of_the_table_and_only_if_set",
			variables: map[string]string{"CI": "1", "PATH": "/usr/bin", "LANG": "", "OTHER": "x"},
			build:     func(e *Environment) { e.Inherit() },
			want:      []string{"PATH=/usr/bin", "LANG=", "CI=1"},
		},
		{
			name:      "selections_in_their_order_and_each_name_once",
			variables: map[string]string{"B_TWO": "2", "B_ONE": "1", "A": "a", "PATH": "/bin", "BASH_FUNC_x%%": "() { :; }"},
			build: func(e *Environment) {
				e.Inherit()
				e.Pass([]string{"B_*", "A", "B_ONE", "PATH", "BASH_*", "NOT_SET_ANYWHERE"})
			},
			want: []string{"PATH=/bin", "B_ONE=1", "B_TWO=2", "A=a", "BASH_FUNC_x%%=() { :; }"},
		},
		{
			name:      "reserved_names_are_never_passed",
			variables: map[string]string{"STARSHIFT_PROJECT": "other", "STARSHIFT_TOKEN": "t", "S": "s", "STAR": "star"},
			build:     func(e *Environment) { e.Pass([]string{"S*", "STARSHIFT_TOKEN", "STARSHIFT_*", "STAR*"}) },
			want:      []string{"S=s", "STAR=star"},
		},
		{
			name:      "withheld_names_are_never_passed",
			variables: map[string]string{"SOURCE": "of-a-secret", "HOME": "/home/of-a-secret", "SOURCE_OTHER": "o", "TZ": "UTC"},
			withheld:  []string{"SOURCE", "HOME"},
			build: func(e *Environment) {
				e.Inherit()
				e.Pass([]string{"SOURCE", "SOURCE*", "HOME", "H*"})
			},
			want: []string{"TZ=UTC", "SOURCE_OTHER=o"},
		},
		{
			name:      "selections_that_are_no_names_select_nothing",
			variables: map[string]string{"A": "a", "B": "b"},
			build:     func(e *Environment) { e.Pass([]string{"*", "", "A B", "1A", "A=*", "**", "B"}) },
			want:      []string{"B=b"},
		},
		{
			name:      "what_is_set_later_wins_and_keeps_its_place",
			variables: map[string]string{"PATH": "/usr/bin", "TZ": "UTC", "api_key": "of-the-process"},
			build: func(e *Environment) {
				e.Inherit()
				e.Pass([]string{"api_key"})
				e.Set("api_key", "of-the-secret")
				e.Set("PATH", "/replaced")
				e.Set("STARSHIFT_HOOK", "first")
				e.Set("STARSHIFT_HOOK", "second")
			},
			want: []string{"PATH=/replaced", "TZ=UTC", "api_key=of-the-secret", "STARSHIFT_HOOK=second"},
		},
		{
			name:      "a_variable_that_was_set_is_not_taken_from_the_process",
			variables: map[string]string{"PATH": "/usr/bin", "A": "of-the-process"},
			build: func(e *Environment) {
				e.Set("PATH", "/set-before")
				e.Set("A", "set-before")
				e.Inherit()
				e.Pass([]string{"A", "A*"})
			},
			want: []string{"PATH=/set-before", "A=set-before"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := NewEnvironment(parentOf(tt.variables, tt.withheld, nil))
			tt.build(e)
			got := e.Entries()
			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("Entries: got %q, want %q", got, tt.want)
			}
		})
	}
}

// A variable that is withheld or reserved is not even looked up, and the
// names of the process are read only for a selection that ends with "*".
//
// Spec: HKS-006, SCT-005
func TestEnvironment_Lookups(t *testing.T) {
	var looked []string
	environed := 0
	parent := parentOf(map[string]string{"SOURCE": "of-a-secret", "STARSHIFT_HOOK": "outer", "A": "a"}, []string{"SOURCE"}, &looked)
	environ := parent.Environ
	parent.Environ = func() []string {
		environed++
		return environ()
	}
	e := NewEnvironment(parent)
	e.Pass([]string{"SOURCE", "STARSHIFT_HOOK", "A"})
	if !slices.Equal(looked, []string{"A"}) {
		t.Errorf("lookups: got %q, want only A", looked)
	}
	if environed != 0 {
		t.Errorf("reads of the names of the process without a selection that ends with *: got %d, want 0", environed)
	}
	e.Pass([]string{"S*", "A*", "Z*"})
	if environed != 1 {
		t.Errorf("reads of the names of the process for three such selections: got %d, want 1", environed)
	}
	if got, want := e.Entries(), []string{"A=a"}; !slices.Equal(got, want) {
		t.Errorf("Entries: got %q, want %q", got, want)
	}
}

// Without the functions of the caller no variable of the process is set,
// and the result is an environment without a variable, never a nil one.
//
// Spec: HKS-006, SCT-005
func TestEnvironment_WithoutFunctions(t *testing.T) {
	e := NewEnvironment(Parent{})
	e.Inherit()
	e.Pass([]string{"PATH", "A*"})
	if got := e.Entries(); got == nil || len(got) != 0 {
		t.Errorf("Entries: got %q, want an empty list that is not nil", got)
	}
}

// The result of Entries is a copy.
func TestEnvironment_EntriesAreACopy(t *testing.T) {
	e := NewEnvironment(Parent{})
	e.Set("A", "a")
	first := e.Entries()
	first[0] = "A=changed"
	if got, want := e.Entries(), []string{"A=a"}; !slices.Equal(got, want) {
		t.Errorf("Entries after a change of an earlier result: got %q, want %q", got, want)
	}
}

// Spec: HKS-006, SCT-005
func TestIsName(t *testing.T) {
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
			if got := IsName(tt.text); got != tt.want {
				t.Errorf("IsName(%q): got %t, want %t", tt.text, got, tt.want)
			}
		})
	}
}
