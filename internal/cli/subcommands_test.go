package cli

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
)

// started records which command of a tree ran and what its options held.
type started struct {
	name string
	// values holds the values of each global option that takes one, as
	// the tree read them.
	values map[string][]string
	// uses holds how often each global option without a value was given.
	// A switch that was given counts once.
	uses map[string]int
}

// record returns the action of a command of the tests: it notes in into
// that the command ran and what the tree read for the global options.
func record(into *started, name string) func(*app, *cobra.Command) error {
	return func(_ *app, c *cobra.Command) error {
		if into == nil {
			return nil
		}
		into.name = name
		into.values, into.uses = map[string][]string{}, map[string]int{}
		for _, opt := range globalOptions() {
			switch opt.kind {
			case kindValue, kindList:
				// The values are read as the flag holds them: an empty
				// value is one value.
				flag := c.Flags().Lookup(opt.name)
				if flag == nil {
					return fmt.Errorf("the tree has no option --%s", opt.name)
				}
				values, ok := flag.Value.(interface{ GetSlice() []string })
				if !ok {
					return fmt.Errorf("the option --%s of the tree holds no list of values", opt.name)
				}
				if flag.Changed {
					into.values[opt.name] = values.GetSlice()
				}
			case kindCounter:
				count, err := c.Flags().GetCount(opt.name)
				if err != nil {
					return err
				}
				into.uses[opt.name] = count
			case kindSwitch:
				given, err := c.Flags().GetBool(opt.name)
				if err != nil {
					return err
				}
				if given {
					into.uses[opt.name] = 1
				}
			}
		}
		return nil
	}
}

// treeCommands returns commands for the tests of the grammar: one command
// that takes no argument, and one command with two subcommands, of which
// the first takes one argument. Each accepts every global option and
// records in into that it ran.
func treeCommands(into *started) []command {
	var globals []string
	for _, opt := range globalOptions() {
		globals = append(globals, opt.name)
	}
	return []command{
		{name: "probe", synopsis: "starshift probe [global options]", globals: globals, run: record(into, "probe")},
		{
			name: "set show", synopsis: "starshift set show [<key-path>]", purpose: "Print a part", globals: globals, maxArguments: 1,
			options: []option{{name: "plain", kind: kindSwitch, def: "off", meaning: "Print without a heading"}},
			run:     record(into, "set show"),
		},
		{name: "set check", synopsis: "starshift set check", purpose: "Check every part", globals: globals, run: record(into, "set check")},
	}
}

// Spec: CLI-001
// Spec: CLI-003
func TestScan_Subcommands(t *testing.T) {
	const (
		ofShow  = "starshift set show [<key-path>]"
		ofCheck = "starshift set check"
		ofSet   = "starshift [global options] set <subcommand> [options] [arguments]"
	)
	tests := []struct {
		name          string
		args          []string
		wantCommand   string
		wantGroup     string
		wantArguments []string
		wantCode      string
		wantMessage   string
		wantSynopsis  string
	}{
		{name: "subcommand", args: []string{"set", "show"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "other_subcommand", args: []string{"set", "check"}, wantCommand: "set check", wantGroup: "set", wantSynopsis: ofCheck},
		{name: "global_option_before_the_command", args: []string{"--quiet", "set", "show"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "global_option_before_the_subcommand", args: []string{"set", "--environment", "staging", "show"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "global_option_after_the_subcommand", args: []string{"set", "show", "-v"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "value_that_is_the_name_of_a_subcommand", args: []string{"set", "--environment", "check", "show"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "value_that_is_the_name_of_the_command", args: []string{"--config", "set", "set", "check"}, wantCommand: "set check", wantGroup: "set", wantSynopsis: ofCheck},
		{name: "option_of_the_subcommand", args: []string{"set", "show", "--plain"}, wantCommand: "set show", wantGroup: "set", wantSynopsis: ofShow},
		{name: "argument", args: []string{"set", "show", "services.web"}, wantCommand: "set show", wantGroup: "set", wantArguments: []string{"services.web"}, wantSynopsis: ofShow},
		{name: "argument_that_is_the_name_of_a_subcommand", args: []string{"set", "show", "check"}, wantCommand: "set show", wantGroup: "set", wantArguments: []string{"check"}, wantSynopsis: ofShow},
		{name: "argument_after_the_end_of_options", args: []string{"set", "show", "--", "--plain"}, wantCommand: "set show", wantGroup: "set", wantArguments: []string{"--plain"}, wantSynopsis: ofShow},
		{
			name: "no_subcommand", args: []string{"set"}, wantGroup: "set", wantCode: "usage.missing_command",
			wantMessage: "set needs a subcommand", wantSynopsis: ofSet,
		},
		{
			name: "no_subcommand_with_an_option", args: []string{"set", "--quiet"}, wantGroup: "set", wantCode: "usage.missing_command",
			wantMessage: "set needs a subcommand", wantSynopsis: ofSet,
		},
		{
			name: "subcommand_after_the_end_of_options", args: []string{"set", "--", "show"}, wantGroup: "set", wantArguments: []string{"show"}, wantCode: "usage.missing_command",
			wantMessage: "set needs a subcommand", wantSynopsis: ofSet,
		},
		{
			name: "unknown_subcommand_with_a_close_name", args: []string{"set", "shwo"}, wantGroup: "set", wantCode: "usage.unknown_command",
			wantMessage: `"shwo" is not a subcommand of set; the closest subcommand is "show"`, wantSynopsis: ofSet,
		},
		{
			name: "unknown_subcommand_without_a_close_name", args: []string{"set", "render"}, wantGroup: "set", wantCode: "usage.unknown_command",
			wantMessage: `"render" is not a subcommand of set`, wantSynopsis: ofSet,
		},
		{
			name: "abbreviated_subcommand", args: []string{"set", "sho"}, wantGroup: "set", wantCode: "usage.unknown_command",
			wantMessage: `"sho" is not a subcommand of set; the closest subcommand is "show"`, wantSynopsis: ofSet,
		},
		{
			name: "subcommand_in_upper_case", args: []string{"set", "Show"}, wantGroup: "set", wantCode: "usage.unknown_command",
			wantMessage: `"Show" is not a subcommand of set; the closest subcommand is "show"`, wantSynopsis: ofSet,
		},
		{
			name: "command_as_a_subcommand", args: []string{"set", "probe"}, wantGroup: "set", wantCode: "usage.unknown_command",
			wantMessage: `"probe" is not a subcommand of set`, wantSynopsis: ofSet,
		},
		{
			name: "subcommand_without_its_command", args: []string{"show"}, wantCode: "usage.unknown_command",
			wantMessage: `"show" is not a command`, wantSynopsis: rootSynopsis,
		},
		{
			name: "command_with_a_close_name", args: []string{"sett", "show"}, wantArguments: []string{"show"}, wantCode: "usage.unknown_command",
			wantMessage: `"sett" is not a command; the closest command is "set"`, wantSynopsis: rootSynopsis,
		},
		{
			name: "both_words_as_one", args: []string{"set show"}, wantCode: "usage.unknown_command",
			wantMessage: `"set show" is not a command`, wantSynopsis: rootSynopsis,
		},
		{
			name: "option_of_the_subcommand_before_it", args: []string{"set", "--plain", "show"}, wantCommand: "set show", wantGroup: "set", wantCode: "usage.unknown_option",
			wantMessage: "--plain is not an option before the command", wantSynopsis: ofShow,
		},
		{
			name: "more_arguments_than_the_subcommand_takes", args: []string{"set", "show", "services.web", "servers"}, wantCommand: "set show", wantGroup: "set",
			wantArguments: []string{"services.web", "servers"}, wantCode: "usage.unexpected_argument",
			wantMessage: "set show takes at most 1 argument", wantSynopsis: ofShow,
		},
		{
			name: "argument_for_a_subcommand_without_arguments", args: []string{"set", "check", "services.web"}, wantCommand: "set check", wantGroup: "set",
			wantArguments: []string{"services.web"}, wantCode: "usage.unexpected_argument",
			wantMessage: "set check takes no argument", wantSynopsis: ofCheck,
		},
		{
			name: "subcommand_twice", args: []string{"set", "check", "check"}, wantCommand: "set check", wantGroup: "set",
			wantArguments: []string{"check"}, wantCode: "usage.unexpected_argument",
			wantMessage: "set check takes no argument", wantSynopsis: ofCheck,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := scan(tt.args, treeCommands(nil))
			if code := codeOfScan(err); code != tt.wantCode {
				t.Fatalf("error code: got %q, want %q", code, tt.wantCode)
			}
			name := ""
			if ln.command != nil {
				name = ln.command.name
			}
			if name != tt.wantCommand || ln.group != tt.wantGroup {
				t.Errorf("command: got %q with the command of the subcommands %q, want %q with %q", name, ln.group, tt.wantCommand, tt.wantGroup)
			}
			if !slices.Equal(ln.arguments, tt.wantArguments) {
				t.Errorf("arguments: got %q, want %q", ln.arguments, tt.wantArguments)
			}
			if got := ln.synopsis(); got != tt.wantSynopsis {
				t.Errorf("synopsis of a usage error: got %q, want %q", got, tt.wantSynopsis)
			}
			if err == nil {
				return
			}
			if err.Class != exit.Usage {
				t.Errorf("class: got %d, want 2", err.Class)
			}
			if !strings.Contains(err.Message, tt.wantMessage) {
				t.Errorf("message: got %q, want it to contain %q", err.Message, tt.wantMessage)
			}
			if err.Cause == "" || err.Observed == "" || len(err.Next) != 1 || !strings.HasSuffix(err.Next[0].Command, " --help") {
				t.Errorf("error: got %+v, want a cause, what was observed and the command line that prints the help", err)
			}
		})
	}
}

// Spec: CLI-003
func TestScan_ErrorOfASubcommandNamesTheHelpOfItsCommand(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantNext string
	}{
		{name: "no_subcommand", args: []string{"set"}, wantNext: "starshift set --help"},
		{name: "unknown_subcommand", args: []string{"set", "shwo"}, wantNext: "starshift set --help"},
		{name: "unknown_option_of_a_subcommand", args: []string{"set", "show", "--plian"}, wantNext: "starshift set show --help"},
		{name: "argument_that_is_not_taken", args: []string{"set", "check", "all"}, wantNext: "starshift set check --help"},
		{name: "unknown_command", args: []string{"sett"}, wantNext: "starshift --help"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := scan(tt.args, treeCommands(nil))
			if err == nil || len(err.Next) != 1 || err.Next[0].Command != tt.wantNext {
				t.Fatalf("scan(%q): got the error %+v, want one whose next action is %q", tt.args, err, tt.wantNext)
			}
		})
	}
}

// Spec: CLI-002
func TestScan_HelpOfASubcommand(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantCommand string
		wantGroup   string
	}{
		{name: "after_the_subcommand", args: []string{"set", "show", "--help"}, wantCommand: "set show", wantGroup: "set"},
		{name: "short_form", args: []string{"set", "check", "-h"}, wantCommand: "set check", wantGroup: "set"},
		{name: "before_the_command", args: []string{"--help", "set", "show"}, wantCommand: "set show", wantGroup: "set"},
		{name: "between_the_command_and_the_subcommand", args: []string{"set", "--help", "show"}, wantCommand: "set show", wantGroup: "set"},
		{name: "after_the_command_without_a_subcommand", args: []string{"set", "--help"}, wantGroup: "set"},
		{name: "after_a_word_that_is_no_subcommand", args: []string{"set", "shwo", "--help"}, wantGroup: "set"},
		{name: "after_a_word_that_is_no_command", args: []string{"sett", "--help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, _ := scan(tt.args, treeCommands(nil))
			if !ln.help {
				t.Fatalf("scan(%q): got no request for help, want one", tt.args)
			}
			name := ""
			if ln.command != nil {
				name = ln.command.name
			}
			if name != tt.wantCommand || ln.group != tt.wantGroup {
				t.Errorf("help of: got the command %q and the command of the subcommands %q, want %q and %q", name, ln.group, tt.wantCommand, tt.wantGroup)
			}
		})
	}
}

// Spec: CLI-002
func TestWriteGroupHelp(t *testing.T) {
	var got bytes.Buffer
	if err := writeGroupHelp(&got, "set", "Print and check the parts", treeCommands(nil)); err != nil {
		t.Fatalf("writeGroupHelp: got error %v, want none", err)
	}
	want := "Print and check the parts\n" +
		"\n" +
		"Usage:\n" +
		"  starshift [global options] set <subcommand> [options] [arguments]\n" +
		"\n" +
		"Subcommands:\n" +
		"  show   Print a part\n" +
		"  check  Check every part\n" +
		"\n" +
		"Global options:\n" +
		"  --help, -h  Print help. Default: off.\n" +
		"\n" +
		"Run \"starshift set <subcommand> --help\" for the help of a subcommand.\n"
	if got.String() != want {
		t.Errorf("writeGroupHelp:\n got %q\nwant %q", got.String(), want)
	}
}

// Spec: CLI-002
// Spec: CLI-042
func TestWriteOverview_ListsASubcommandWithItsCommand(t *testing.T) {
	var got bytes.Buffer
	if err := writeOverview(&got, treeCommands(nil), nil); err != nil {
		t.Fatalf("writeOverview: got error %v, want none", err)
	}
	for _, want := range []string{"\n  set show   Print a part\n", "\n  set check  Check every part\n"} {
		if !strings.Contains(got.String(), want) {
			t.Errorf("writeOverview:\n got %q\nwant it to contain %q", got.String(), want)
		}
	}
}

// Spec: CLI-042
func TestCommands_NamesAndCommandsWithSubcommands(t *testing.T) {
	purposes := parentPurposes()
	all := commands()
	var parents []string
	for _, cmd := range all {
		t.Run(label(cmd.name), func(t *testing.T) {
			words := cmd.words()
			if len(words) < 1 || len(words) > 2 || strings.Join(words, " ") != cmd.name {
				t.Fatalf("name: got %q, want one word, or the word of a command and the word of its subcommand with one space between", cmd.name)
			}
			parent := cmd.parent()
			if parent == "" {
				return
			}
			parents = append(parents, parent)
			if purposes[parent] == "" {
				t.Errorf("purpose of %s: got none, want one line for its help", parent)
			}
			if _, isCommand := commandNamed(all, parent); isCommand {
				t.Errorf("command %s: got a command that also has subcommands, want one of the two", parent)
			}
		})
	}
	for parent := range purposes {
		t.Run("purpose_of_"+parent, func(t *testing.T) {
			if !slices.Contains(parents, parent) {
				t.Errorf("purpose of %s: got one for a name without subcommands, want purposes for commands with subcommands only", parent)
			}
		})
	}
}

// runTree builds the command tree of the commands of the tests and runs a
// command line on it. It returns what the command that ran recorded.
func runTree(t *testing.T, args []string) (started, error) {
	t.Helper()
	var got started
	a := &app{inv: Invocation{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}}
	root := a.newRoot(treeCommands(&got))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return got, err
}

// checkTree checks that the command tree starts the command that the scan
// of the command line names, with the values of the global options that
// the scan read.
func checkTree(t *testing.T, args []string, ln line) {
	t.Helper()
	got, err := runTree(t, args)
	if err != nil {
		t.Fatalf("command tree with %q: got error %v, want the command %q started", args, err, ln.command.name)
	}
	if got.name != ln.command.name {
		t.Fatalf("command that the tree started with %q: got %q, want the command of the scan, %q", args, got.name, ln.command.name)
	}
	for _, opt := range globalOptions() {
		given := ln.given[opt.name]
		switch opt.kind {
		case kindValue, kindList:
			if !slices.Equal(got.values[opt.name], given) {
				t.Errorf("values of --%s with %q: got %q in the tree, want those of the scan, %q", opt.name, args, got.values[opt.name], given)
			}
		case kindSwitch, kindCounter:
			want := len(given)
			if opt.kind == kindSwitch {
				want = min(want, 1)
			}
			if got.uses[opt.name] != want {
				t.Errorf("uses of --%s with %q: got %d in the tree, want that of the scan, %d", opt.name, args, got.uses[opt.name], want)
			}
		}
	}
}

// Spec: CLI-001
func TestTree_StartsTheCommandOfTheScan(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "command", args: []string{"probe"}},
		{name: "subcommand", args: []string{"set", "show"}},
		{name: "other_subcommand", args: []string{"set", "check"}},
		{name: "options_at_every_place", args: []string{"-v", "set", "--environment", "staging", "show", "--servers", "web-1,web-2", "-v"}},
		{name: "value_before_the_command_that_is_its_name", args: []string{"--config", "set", "set", "check"}},
		{name: "value_before_the_subcommand_that_is_a_subcommand", args: []string{"set", "--environment", "check", "show"}},
		{name: "value_after_an_equals_sign", args: []string{"set", "--environment=show", "check"}},
		{name: "value_that_starts_with_a_hyphen", args: []string{"set", "--servers", "-db-1", "show"}},
		{name: "argument_that_is_the_name_of_a_subcommand", args: []string{"set", "show", "check"}},
		{name: "argument_that_is_the_name_of_the_command", args: []string{"set", "show", "set"}},
		{name: "argument_after_the_end_of_options", args: []string{"set", "show", "--", "--plain"}},
		{name: "argument_before_an_option", args: []string{"set", "show", "services.web", "--plain", "--quiet"}},
		{name: "short_forms_in_one_group", args: []string{"set", "-vv", "check", "-y"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ln, err := scan(tt.args, treeCommands(nil))
			if err != nil {
				t.Fatalf("scan(%q): got error %v, want none", tt.args, err)
			}
			checkTree(t, tt.args, ln)
		})
	}
}

// FuzzTree checks that the command tree and the scan of the command line
// agree: a command line that the scan accepts starts the command that the
// scan names, and the tree reads the values of the global options as the
// scan does.
//
// Spec: CLI-001
func FuzzTree(f *testing.F) {
	for _, seed := range []string{
		"probe", "set show", "set check -vv", "set --environment check show", "--config set set check",
		"set show check", "set show -- --plain", "set --servers -db-1,web-1 show --servers web-2", "set", "set shwo",
		"set show a b", "set check --timeout 1m30s --output=json", "set show --plain --plain", "-q set show", "set -h",
		"set show --environment=", "set show --config --quiet", "probe --lock-wait 5s -y",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, commandLine string) {
		args := strings.Fields(commandLine)
		ln, err := scan(args, treeCommands(nil))
		if err != nil || ln.help {
			return
		}
		checkTree(t, args, ln)
	})
}
