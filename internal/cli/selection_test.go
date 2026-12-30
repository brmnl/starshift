package cli

import "testing"

// Spec: CLI-006
// Spec: CLI-010
// Spec: CLI-011
func TestSelectConfig(t *testing.T) {
	accepting := probeCommands()[0]
	other := command{name: "other", synopsis: "starshift other"}
	tests := []struct {
		name         string
		command      command
		args         []string
		variable     string
		want         string
		wantSupplied bool
	}{
		{name: "neither", command: accepting, args: []string{"probe"}},
		{name: "option", command: accepting, args: []string{"probe", "--config", "deploy/app.yaml"}, want: "deploy/app.yaml"},
		{name: "option_before_the_command", command: accepting, args: []string{"--config=deploy/app.yaml", "probe"}, want: "deploy/app.yaml"},
		{name: "variable", command: accepting, args: []string{"probe"}, variable: "a.yaml", want: "a.yaml", wantSupplied: true},
		{name: "option_takes_precedence", command: accepting, args: []string{"probe", "--config", "b.yaml"}, variable: "a.yaml", want: "b.yaml"},
		{name: "empty_variable_counts_as_not_set", command: accepting, args: []string{"probe"}, variable: ""},
		{name: "command_that_reads_no_configuration", command: other, args: []string{"other"}, variable: "a.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := scan(tt.args, []command{tt.command})
			if err != nil {
				t.Fatalf("scan(%q): got error %v, want none", tt.args, err)
			}
			var read []string
			a := &app{line: ln, inv: Invocation{Getenv: func(name string) string {
				read = append(read, name)
				if name == "STARSHIFT_CONFIG" {
					return tt.variable
				}
				return ""
			}}}
			a.selectConfig()
			if a.configFile != tt.want {
				t.Errorf("configuration file: got %q, want %q", a.configFile, tt.want)
			}
			named := len(a.supplied) == 1 && a.supplied[0].variable == "STARSHIFT_CONFIG" && a.supplied[0].value == tt.variable
			if named != tt.wantSupplied || len(a.supplied) > 1 {
				t.Errorf("settings that a variable supplied: got %+v, want STARSHIFT_CONFIG named: %t", a.supplied, tt.wantSupplied)
			}
			for _, name := range read {
				if name != "STARSHIFT_CONFIG" {
					t.Errorf("variable read: got %s, want STARSHIFT_CONFIG alone", name)
				}
			}
		})
	}
}
