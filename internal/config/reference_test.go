package config

import (
	"flag"
	"os"
	"strings"
	"testing"
)

// referenceFile is the published reference of the configuration keys.
const referenceFile = "../../docs/reference/configuration.md"

// The reference of the configuration format (DST-036) is a Markdown
// document that lists every key. It is built from what the published schema
// is built from: the forms that the validator uses, the table of built-in
// defaults and the table of descriptions.

// referenceHead is the text before the tables. A reader of the document
// finds there what a row does not repeat.
const referenceHead = `# Configuration keys

Every key of the configuration format, version 1, with its type, its default, the values that it accepts and its meaning. The list is written from the definitions with which ` + "`starshift config validate`" + ` checks a file; the JSON Schema of the same definitions is [config-v1.schema.json](schemas/config-v1.schema.json). [01-configuration.md](../spec/01-configuration.md) describes the format itself: the merging of environments, variables, template files and the notations of durations and sizes.

- A key path joins the names of the maps with full stops. A part in angle brackets stands for a name that the file chooses, and ` + "`[]`" + ` for each item of a list.
- The column "Accepted" holds a dash where every value of the type is accepted. A condition on another key stands under "Meaning".
- The column "Default" states what applies without the key. It holds a dash for an item of a list and for an entry under a name, which exist only where the file writes them.
- A key that has the form of another key takes the keys that are listed below that one.
- A key can be valid although the installed version does not act on it yet. A command that would have to act on it then refuses the configuration, and ` + "`starshift deploy --dry-run`" + ` lists such a feature as not planned.
`

// referenceOfKeys returns the reference of the configuration format as a Markdown
// document that ends with a line feed: one section for each key of the top
// level, with one row for it and for every key below it.
func referenceOfKeys() string {
	p := newPublisher()
	forms := make(map[string]*form, len(p.schema.paths))
	for f, path := range p.schema.paths {
		forms[path] = f
	}
	rows := map[string]*key{}
	for i := range p.schema.keys {
		rows[p.schema.keys[i].path] = &p.schema.keys[i]
	}
	var b strings.Builder
	b.WriteString(referenceHead)
	section := ""
	for _, m := range inSections(meanings()) {
		if top := topOf(m.path); top != section {
			section = top
			b.WriteString("\n## `" + top + "`\n\n| Key | Type | Default | Accepted | Meaning |\n|---|---|---|---|---|\n")
		}
		f := forms[m.path]
		absent := strings.TrimPrefix(p.absent(f, m.path), prefixDefault)
		text := m.text
		if row := rows[m.path]; row != nil && row.like != "" && row.like != topLevel {
			text += " It has the form of `" + row.like + "`"
			if len(row.except) > 0 {
				text += ", without " + enumerate(row.except)
			}
			text += "."
		}
		b.WriteString("| `" + m.path + "`")
		for _, cell := range []string{f.typeWords(), strings.TrimSuffix(absent, "."), p.accepted(f), text} {
			b.WriteString(" | " + inCell(cell))
		}
		b.WriteString(" |\n")
	}
	return b.String()
}

// enumerate joins key names as code.
func enumerate(names []string) string {
	return "`" + strings.Join(names, "`, `") + "`"
}

// topOf returns the key of the top level that a key path begins with.
func topOf(path string) string {
	top, _, _ := strings.Cut(path, ".")
	return strings.TrimSuffix(top, itemSuffix)
}

// inSections returns the rows with those of one key of the top level
// together, in the order in which the table names these keys first. The rows
// of one section keep their order.
func inSections(rows []meaning) []meaning {
	var order []string
	sections := map[string][]meaning{}
	for _, row := range rows {
		top := topOf(row.path)
		if _, begun := sections[top]; !begun {
			order = append(order, top)
		}
		sections[top] = append(sections[top], row)
	}
	sorted := make([]meaning, 0, len(rows))
	for _, top := range order {
		sorted = append(sorted, sections[top]...)
	}
	return sorted
}

// inCell returns a text for the cell of a Markdown table: a dash for an
// empty one, and the characters with a meaning in Markdown as they are.
func inCell(text string) string {
	if text == "" {
		return "-"
	}
	// Text between backticks is code and is not changed, except that a
	// vertical bar ends a cell there as well.
	parts := strings.Split(text, "`")
	for i := range parts {
		if i%2 == 0 {
			parts[i] = strings.NewReplacer("<", `\<`, "*", `\*`, "[", `\[`).Replace(parts[i])
		}
		parts[i] = strings.ReplaceAll(parts[i], "|", `\|`)
	}
	return strings.Join(parts, "`")
}

// typeWords names the types of the ways in which a value is written.
func (f *form) typeWords() string {
	var words []string
	for _, alternative := range f.alternatives() {
		words = append(words, map[formKind]string{
			formString: "string", formBoolean: "boolean", formInteger: "integer", formDecimal: "number", formDuration: "duration",
			formSize: "size", formMap: "map", formList: "list", formReference: "secret reference", formAny: "any",
		}[alternative.kind])
	}
	return strings.Join(words, " or ")
}

// accepted returns the condition of a value, or an empty string where every
// value of the type is accepted.
func (p *publisher) accepted(f *form) string {
	accepted := strings.TrimSuffix(accepts(f), ".")
	names := f.alternative(formMap)
	if names == nil || names.names == nil {
		return accepted
	}
	if accepted != "" {
		accepted += ". "
	}
	return accepted + "Each key is " + names.names.accepted
}

// Case DST-036-1, for the reference of the configuration format.
//
// Spec: DST-036
func TestReference_File(t *testing.T) {
	want := referenceOfKeys()
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.WriteFile(referenceFile, []byte(want), 0o600); err != nil {
			t.Fatalf("write the reference: got error %v, want none", err)
		}
	}
	got, err := os.ReadFile(referenceFile)
	if err != nil {
		t.Fatalf("read the reference: got error %v, want the file; run the test with -update to write it", err)
	}
	if string(got) != want {
		t.Errorf("%s is stale: it differs from what the definitions of the configuration generate; run go test ./internal/config -run TestReference_File -update", referenceFile)
	}
}

// Every key has one row with five cells, of which none is empty.
//
// Spec: DST-036
func TestReference_ListsEveryKey(t *testing.T) {
	rows := map[string]int{}
	for line := range strings.Lines(referenceOfKeys()) {
		rest, isRow := strings.CutPrefix(line, "| `")
		if !isRow {
			continue
		}
		path, _, _ := strings.Cut(rest, "`")
		rows[path]++
		cells := strings.Split(strings.ReplaceAll(strings.TrimSpace(line), `\|`, ""), "|")
		if len(cells) != 7 {
			t.Errorf("row of %s: got %d cells, want 5", path, len(cells)-2)
			continue
		}
		for _, cell := range cells[1:6] {
			if strings.TrimSpace(cell) == "" {
				t.Errorf("row of %s: got the empty cell in %q, want none", path, line)
			}
		}
	}
	for _, path := range newSchema().paths {
		if path != topLevel && rows[path] != 1 {
			t.Errorf("key %s: got %d rows, want one", path, rows[path])
		}
		delete(rows, path)
	}
	for path := range rows {
		t.Errorf("row of %s: got one, want none, because there is no such key", path)
	}
}
