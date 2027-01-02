package cli

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

// commandsFile is the published reference of the commands and options.
const commandsFile = moduleRoot + "/docs/reference/commands.md"

// The reference of the commands (DST-036) is a Markdown document that is
// built from the definitions that the help output is built from.

// commandsHead is the text before the commands.
const commandsHead = `# Commands and options

Every command of ` + "`starshift`" + ` with its options, its examples and its exit classes. The list is written from the definitions of the help output, so ` + "`starshift <command> --help`" + ` prints the same. [15-cli-and-output.md](../spec/15-cli-and-output.md) states the rules that hold for every command, [error-codes.md](error-codes.md) lists the error codes, and [configuration.md](configuration.md) the keys of the configuration.
`

// referenceOfCommands returns the reference of the commands as a Markdown
// document that ends with a line feed.
func referenceOfCommands() string {
	all := commands()
	var b strings.Builder
	p := &printer{w: &b}
	p.printf("%s\n```\n%s\n```\n\nEvery command accepts these global options. The tables of the commands list the further global options that a command accepts.\n\n", commandsHead, rootSynopsis)
	var everywhere []option
	for _, opt := range globalOptions() {
		if opt.everywhere {
			everywhere = append(everywhere, opt)
		}
	}
	optionTable(p, everywhere)
	for group, title := range groupTitles() {
		p.printf("\n## %s\n", title)
		for _, cmd := range all {
			if cmd.group != group {
				continue
			}
			p.printf("\n### `%s`\n\n%s.\n\n```\n%s\n```\n\n%s", cmd.name, cmd.purpose, cmd.synopsis, proseOf(cmd.description))
			if len(cmd.options) > 0 {
				p.printf("\nOptions:\n\n")
				optionTable(p, cmd.options)
			}
			var globals []option
			for _, opt := range cmd.acceptedGlobals() {
				if !opt.everywhere {
					globals = append(globals, opt)
				}
			}
			if len(globals) > 0 {
				p.printf("\nGlobal options:\n\n")
				optionTable(p, globals)
			}
			p.printf("\nExamples:\n\n```\n%s\n```\n\n| Exit class | When |\n|---|---|\n", strings.Join(cmd.examples, "\n"))
			for _, note := range cmd.classes {
				p.printf("| %d | %s |\n", note.class, cellText(note.when))
			}
		}
	}
	return b.String()
}

// optionTable writes the table of options.
func optionTable(p *printer, options []option) {
	p.printf("| Option | Meaning | Default |\n|---|---|---|\n")
	for _, opt := range options {
		p.printf("| `%s` | %s | %s |\n", strings.ReplaceAll(opt.form(), "|", `\|`), cellText(opt.meaning), cellText(opt.def))
	}
}

// proseOf returns a description, whose lines are broken for a terminal, as
// paragraphs of one line each. A paragraph with indented lines, such as a
// list, is kept as it is.
func proseOf(description string) string {
	var b strings.Builder
	for i, paragraph := range strings.Split(strings.TrimSpace(description), "\n\n") {
		if i > 0 {
			b.WriteString("\n")
		}
		if strings.HasPrefix(paragraph, " ") || strings.Contains(paragraph, "\n ") {
			b.WriteString("```\n" + paragraph + "\n```\n")
			continue
		}
		b.WriteString(plain(strings.ReplaceAll(paragraph, "\n", " ")) + "\n")
	}
	return b.String()
}

// plain returns a text with the characters as they are that have a meaning
// in Markdown.
func plain(text string) string {
	return strings.NewReplacer("<", `\<`, "*", `\*`, "[", `\[`).Replace(text)
}

// cellText returns a text for the cell of a table.
func cellText(text string) string {
	return strings.ReplaceAll(plain(text), "|", `\|`)
}

// Case DST-036-1, for the reference of the commands.
//
// Spec: DST-036
func TestReferenceOfCommands_File(t *testing.T) {
	want := referenceOfCommands()
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.WriteFile(commandsFile, []byte(want), 0o600); err != nil {
			t.Fatalf("write the reference: got error %v, want none", err)
		}
	}
	got, err := os.ReadFile(commandsFile)
	if err != nil {
		t.Fatalf("read the reference: got error %v, want the file; run the test with -update to write it", err)
	}
	if string(got) != want {
		t.Errorf("%s is stale: it differs from what the definitions of the commands generate; run go test ./internal/cli -run TestReferenceOfCommands_File -update", commandsFile)
	}
}

// The section of every command holds its synopsis, every option that it
// accepts and every exit class that it states.
//
// Spec: DST-036
func TestReferenceOfCommands_ListsEveryOption(t *testing.T) {
	document := referenceOfCommands()
	common, _, _ := strings.Cut(document, "\n## ")
	for _, cmd := range commands() {
		_, section, found := strings.Cut(document, "\n### `"+cmd.name+"`\n")
		if !found {
			t.Errorf("command %s: got no section, want one", cmd.name)
			continue
		}
		section, _, _ = strings.Cut(section, "\n## ")
		section, _, _ = strings.Cut(section, "\n### ")
		if !strings.Contains(section, cmd.synopsis) {
			t.Errorf("command %s: got no synopsis, want %q", cmd.name, cmd.synopsis)
		}
		for _, opt := range cmd.allOptions() {
			row := "| `--" + opt.name
			listed := strings.Contains(section, row) || opt.everywhere && strings.Contains(common, row)
			if !listed {
				t.Errorf("command %s: got no row of --%s, want one", cmd.name, opt.name)
			}
		}
		for _, note := range cmd.classes {
			if !strings.Contains(section, fmt.Sprintf("\n| %d | ", note.class)) {
				t.Errorf("command %s: got no row of the exit class %d, want one", cmd.name, note.class)
			}
		}
	}
}
