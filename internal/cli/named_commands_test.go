package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// notBuiltCommands returns the commands that a text of the program names
// and that this version does not hold yet, each with the requirement that
// brings it. The list only shrinks: the change that builds a command
// removes its entry, and before the first release the list is empty, or
// the texts name other commands.
func notBuiltCommands() map[string]string {
	return map[string]string{
		"ingress hash-password": "TLS-020",
		"ingress remove":        "ING-046",
		"ingress setup":         "ING-041",
		"ingress upgrade":       "ING-042",
		"lock unfreeze":         "STA-018",
		"secrets check":         "SCT-031",
		"service start":         "SVC-053",
		"service stop":          "SVC-052",
		"service update":        "DAT-011",
	}
}

// namedCommand is one command line that a text of the program names.
type namedCommand struct {
	// place is the file and the line of the text.
	place string
	// name is the command, one word or two, and options are the long
	// options that the text gives it.
	name    string
	options []string
}

// The forms of a command line in a text. Between backquotes, and as the
// value of the field Command of an error, the program name always begins a
// command line. Elsewhere it can also be the subject of a sentence.
var (
	quotedLine = regexp.MustCompile("`starshift ([^`]*)`")
	proseLine  = regexp.MustCompile(`\bstarshift ([a-z][a-z-]*)(?: ([a-z][a-z-]*))?`)
	lineWord   = regexp.MustCompile(`^[a-z][a-z-]*$`)
	lineOption = regexp.MustCompile(`^--([a-z][a-z-]*)`)
)

// unknownPart stands for the part of a text that is not known before the
// program runs. It is no word of a command.
const unknownPart = "<value>"

// textOf returns the text of an expression that joins literals and values:
// every value is unknownPart. The second result is false for an expression
// without a literal.
func textOf(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			text, err := strconv.Unquote(e.Value)
			return text, err == nil
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			left, first := textOf(e.X)
			right, second := textOf(e.Y)
			return left + right, first || second
		}
	case *ast.CallExpr:
		// The format of a call such as fmt.Sprintf.
		if len(e.Args) > 0 {
			if called, is := e.Fun.(*ast.SelectorExpr); is && called.Sel.Name == "Sprintf" {
				return textOf(e.Args[0])
			}
		}
	}
	return unknownPart, false
}

// commandLine reads the words after the program name: the name of the
// command, which has two words where the first one is a parent, and its
// options. A name that begins with an unknown part is empty.
func commandLine(line string, parents []string) (name string, options []string) {
	words := strings.Fields(line)
	if len(words) == 0 || !lineWord.MatchString(words[0]) {
		return "", nil
	}
	name = words[0]
	if slices.Contains(parents, name) && len(words) > 1 && lineWord.MatchString(words[1]) {
		name += " " + words[1]
	}
	for _, word := range words[1:] {
		if word == "--" {
			// What follows belongs to another program.
			break
		}
		if option := lineOption.FindStringSubmatch(word); option != nil {
			options = append(options, option[1])
		}
	}
	return name, options
}

// namedIn returns the commands that the texts of a file name. known holds
// the names of every command that the specification defines.
func namedIn(fset *token.FileSet, file *ast.File, known []string) []namedCommand {
	var parents []string
	for _, name := range known {
		if first, _, two := strings.Cut(name, " "); two {
			parents = append(parents, first)
		}
	}
	var found []namedCommand
	add := func(at ast.Node, name string, options []string) {
		if name != "" {
			found = append(found, namedCommand{place: fset.Position(at.Pos()).String(), name: name, options: options})
		}
	}
	seen := map[ast.Node]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if field, is := n.(*ast.KeyValueExpr); is {
			if key, named := field.Key.(*ast.Ident); named && key.Name == "Command" {
				if text, literal := textOf(field.Value); literal {
					if line, command := strings.CutPrefix(text, "starshift "); command {
						name, options := commandLine(line, parents)
						add(field, name, options)
						ast.Inspect(field.Value, func(part ast.Node) bool { seen[part] = true; return true })
						return false
					}
				}
			}
		}
		e, is := n.(ast.Expr)
		if !is || seen[n] {
			return true
		}
		switch e.(type) {
		case *ast.BasicLit, *ast.BinaryExpr:
		default:
			return true
		}
		text, literal := textOf(e)
		if !literal {
			return true
		}
		ast.Inspect(e, func(part ast.Node) bool { seen[part] = true; return true })
		for _, line := range quotedLine.FindAllStringSubmatch(text, -1) {
			name, options := commandLine(line[1], parents)
			add(e, name, options)
		}
		for _, words := range proseLine.FindAllStringSubmatch(quotedLine.ReplaceAllString(text, ""), -1) {
			if two := words[1] + " " + words[2]; slices.Contains(known, two) {
				add(e, two, nil)
			} else if slices.Contains(known, words[1]) {
				add(e, words[1], nil)
			}
		}
		return true
	})
	return found
}

// specifiedCommands returns the commands that the table of CLI-042
// defines, which are all commands that a version can hold, each with the
// text of the table that names its requirement.
func specifiedCommands(t *testing.T) map[string]string {
	t.Helper()
	content, err := os.ReadFile("../../docs/spec/15-cli-and-output.md")
	if err != nil {
		t.Fatalf("read the specification: got error %v, want none", err)
	}
	_, section, found := strings.Cut(string(content), "### CLI-042 ")
	if !found {
		t.Fatal("specification: got no requirement CLI-042, want the index of the commands")
	}
	names := map[string]string{}
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "#") {
			break
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(cells[1], -1) {
			names[name[1]] = cells[2]
		}
	}
	return names
}

// Every command that an error, a repair or another text of the program
// names is a command of this version, with the options that the text gives
// it, or is listed as one that is not built yet. A repair with a command
// that does not exist leaves the reader without a next action.
//
// Spec: CLI-030, CLI-042
func TestTexts_NameCommandsThatExist(t *testing.T) {
	t.Parallel()
	specified, built, waiting := specifiedCommands(t), commands(), notBuiltCommands()
	known := slices.Sorted(maps.Keys(specified))
	if len(known) < len(built) {
		t.Fatalf("commands of CLI-042: got %d, want at least the %d that are built", len(known), len(built))
	}
	// The development tools are programs of their own. The lines of the
	// scripts for the servers, such as "starshift audit 0 15", are read by
	// the program and not by a person.
	skipped := []string{"../../internal/tools", "../../internal/script"}
	named := map[string]bool{}
	checked := 0
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case entry.IsDir() && (entry.Name() == "testdata" || slices.Contains(skipped, filepath.ToSlash(path))):
				return fs.SkipDir
			case entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, c := range namedIn(fset, file, known) {
				checked++
				named[c.name] = true
				cmd, exists := findWords(built, strings.Fields(c.name))
				if !exists {
					// A parent without its subcommand, such as "starshift
					// server", names the group of its commands.
					if _, listed := waiting[c.name]; !listed && !slices.Contains(firstWords(built), c.name) {
						t.Errorf("%s: the text names the command %q, which this version does not hold and notBuiltCommands does not list", c.place, c.name)
					}
					continue
				}
				for _, given := range c.options {
					if !slices.ContainsFunc(cmd.allOptions(), func(o option) bool { return o.name == given }) {
						t.Errorf("%s: the text gives the command %q the option --%s, which it does not accept", c.place, c.name, given)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("read the sources under %s: got error %v, want none", root, err)
		}
	}
	if checked < 100 {
		t.Errorf("commands in the texts: got %d, want the many that the program names: the search finds too little", checked)
	}
	for name, requirement := range waiting {
		switch _, exists := findWords(built, strings.Fields(name)); {
		case exists:
			t.Errorf("notBuiltCommands: the command %q of %s is built now: remove its entry", name, requirement)
		case !slices.Contains(known, name):
			t.Errorf("notBuiltCommands: the table of CLI-042 has no command %q", name)
		case !strings.Contains(specified[name], requirement):
			t.Errorf("notBuiltCommands: the table of CLI-042 does not name %s for the command %q, but%s", requirement, name, specified[name])
		case !named[name]:
			t.Errorf("notBuiltCommands: no text names the command %q any more: remove its entry", name)
		}
	}
}

// The search finds a command in every form in which a text names one, and
// takes no sentence about the program for a command.
func TestNamedIn(t *testing.T) {
	t.Parallel()
	known := []string{"deploy", "remove", "service start", "server check"}
	tests := []struct{ name, source, want string }{
		{"field", `exit.Action{Command: "starshift service start " + name}`, "service start"},
		{"field_with_options", `exit.Action{Command: "starshift remove --servers " + a + " --services " + b}`, "remove --servers --services"},
		{"field_with_an_unknown_command", `exit.Action{Command: "starshift mend"}`, "mend"},
		{"field_with_a_format", `exit.Action{Command: fmt.Sprintf("starshift server check --servers %s", a)}`, "server check --servers"},
		{"field_of_another_program", `exit.Action{Command: "docker container stop " + name}`, ""},
		{"field_with_a_command_that_is_a_value", `exit.Action{Command: "starshift " + name}`, ""},
		{"arguments_of_a_task", `exit.Action{Command: "starshift deploy -- tool --force"}`, "deploy"},
		{"backquotes", "x(\"run `starshift mend --all` and `starshift deploy`\")", "mend --all; deploy"},
		{"sentence", `x("repeat starshift deploy, then starshift service start")`, "deploy; service start"},
		{"sentence_about_the_program", `x("starshift does not deploy; starshift server does not exist")`, ""},
		{"joined_text", `x("run starshift service " + "start")`, "service start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "sample.go", "package sample\n\nvar _ = "+tt.source+"\n", 0)
			if err != nil {
				t.Fatalf("parse the source: got error %v, want none", err)
			}
			var got []string
			for _, c := range namedIn(fset, file, known) {
				line := c.name
				for _, option := range c.options {
					line += " --" + option
				}
				got = append(got, line)
			}
			if strings.Join(got, "; ") != tt.want {
				t.Errorf("commands: got %q, want %q", strings.Join(got, "; "), tt.want)
			}
		})
	}
}
