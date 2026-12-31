package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// specDir is the folder of the specification, seen from this package.
const specDir = "../../docs/spec"

// readSpec returns the lines of one document of the specification.
func readSpec(t *testing.T, name string) []string {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(specDir), name)
	if err != nil {
		t.Fatalf("read the specification: got error %v, want the document %s", err, name)
	}
	return strings.Split(string(content), "\n")
}

// tableOf returns the rows of the first table that follows a line with the
// given start, each as its cells. The header and its rule are left out.
func tableOf(t *testing.T, lines []string, start string) [][]string {
	t.Helper()
	var rows [][]string
	found := false
	for _, line := range lines {
		switch {
		case !found:
			found = strings.HasPrefix(line, start)
		case strings.HasPrefix(line, "|"):
			cells := strings.Split(strings.Trim(line, "|"), " | ")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			rows = append(rows, cells)
		case len(rows) > 0:
			return rows[2:]
		}
	}
	if len(rows) < 3 {
		t.Fatalf("table after %q: got %d lines, want a header, a rule and rows", start, len(rows))
	}
	return rows[2:]
}

// leadingKeys returns the key paths at the start of a cell: the parts in
// backquotes that are separated by commas, up to the first part that is
// prose.
func leadingKeys(cell string) []string {
	var keys []string
	for part := range strings.SplitSeq(cell, ", ") {
		if !strings.HasPrefix(part, "`") || !strings.HasSuffix(part, "`") || strings.Count(part, "`") != 2 {
			break
		}
		keys = append(keys, strings.Trim(part, "`"))
	}
	return keys
}

// ownersOf returns the identifiers of the owning requirements of a cell of
// the index: those before the first semicolon, after which the cell names
// the requirement of the use or the effect of a key.
func ownersOf(cell string) string {
	owners, _, _ := strings.Cut(cell, ";")
	return strings.Join(regexp.MustCompile(`[A-Z]{3}-[0-9]{3}`).FindAllString(owners, -1), ", ")
}

// laterOf returns the requirement by whose rule the index marks a key as
// one of the Release 1 tier, or the empty string for a cell without the
// mark.
func laterOf(cell string) string {
	m := regexp.MustCompile(`; Release 1, by its rule ([A-Z]{3}-[0-9]{3})$`).FindStringSubmatch(cell)
	if m == nil {
		return ""
	}
	return m[1]
}

// specLater reads the marks of the index of the specification: for every
// key path that it marks as one of the Release 1 tier, the requirement
// that states the rule of the key.
func specLater(t *testing.T) map[string]string {
	t.Helper()
	marks := map[string]string{}
	for _, row := range tableOf(t, readSpec(t, "01-configuration.md"), "### CFG-047 ") {
		if later := laterOf(row[len(row)-1]); later != "" {
			for _, path := range leadingKeys(row[0]) {
				marks[path] = later
			}
		}
	}
	return marks
}

// specIndex reads the index of configuration keys of the specification:
// the owner of every key path.
func specIndex(t *testing.T) map[string]string {
	t.Helper()
	owners := map[string]string{}
	for _, row := range tableOf(t, readSpec(t, "01-configuration.md"), "### CFG-047 ") {
		if len(row) != 2 {
			t.Fatalf("row of the index: got %d cells in %q, want 2", len(row), row)
		}
		keys := leadingKeys(row[0])
		if len(keys) == 0 || ownersOf(row[1]) == "" {
			t.Fatalf("row of the index: got keys %v and owners %q in %q, want both", keys, ownersOf(row[1]), row)
		}
		for _, path := range keys {
			if _, twice := owners[path]; twice {
				t.Errorf("index of the specification: got %s twice, want it once", path)
			}
			owners[path] = ownersOf(row[1])
		}
	}
	return owners
}

// specTiers reads the tier of every requirement of the specification.
func specTiers(t *testing.T) map[string]string {
	t.Helper()
	documents, err := filepath.Glob(filepath.Join(specDir, "*.md"))
	if err != nil || len(documents) == 0 {
		t.Fatalf("list the specification: got %d documents and error %v, want the documents", len(documents), err)
	}
	heading := regexp.MustCompile(`^### ([A-Z]{3}-[0-9]{3}) `)
	tiers := map[string]string{}
	for _, document := range documents {
		lines := readSpec(t, filepath.Base(document))
		for i, line := range lines {
			if m := heading.FindStringSubmatch(line); m != nil && i+1 < len(lines) {
				tiers[m[1]] = strings.TrimSpace(strings.TrimPrefix(lines[i+1], "**Tier:**"))
			}
		}
	}
	return tiers
}

// Spec: CFG-047
func TestIndex_HasTheKeysAndOwnersOfTheSpecification(t *testing.T) {
	spec := specIndex(t)
	code := map[string]string{}
	for _, k := range index() {
		if !k.implied {
			code[k.path] = k.owner
		}
	}
	if len(spec) < 200 {
		t.Fatalf("index of the specification: got %d keys, want the whole index", len(spec))
	}
	paths := make([]string, 0, len(spec)+len(code))
	for path := range spec {
		paths = append(paths, path)
	}
	for path := range code {
		if _, listed := spec[path]; !listed {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			want, inSpec := spec[path]
			got, inCode := code[path]
			switch {
			case !inCode:
				t.Errorf("index of the code: got no key %s, want it with the owner %s as the specification lists it", path, want)
			case !inSpec:
				t.Errorf("index of the code: got the key %s, want none: the specification does not list it", path)
			case got != want:
				t.Errorf("owner of %s: got %q, want %q", path, got, want)
			}
		})
	}
}

// The tier of a key is that of its first owner. Where the index of the
// specification marks a key as one of the Release 1 tier, the key has that
// tier, and the requirement that the mark names has it too.
//
// Spec: CFG-047
func TestIndex_TierOfAKeyIsThatOfItsFirstOwner(t *testing.T) {
	tiers := specTiers(t)
	marks := specLater(t)
	if len(marks) == 0 {
		t.Fatalf("marks of the Release 1 tier in the index of the specification: got none, want them")
	}
	counts := map[tier]int{}
	for _, k := range index() {
		if k.implied {
			continue
		}
		counts[k.tier]++
		t.Run(k.path, func(t *testing.T) {
			first, _, _ := strings.Cut(k.owner, ", ")
			want, found := tiers[first]
			if !found {
				t.Fatalf("owner of %s: got %s, want a requirement of the specification", k.path, first)
			}
			if k.later != marks[k.path] {
				t.Errorf("requirement of the rule of %s: got %q, want %q as the index of the specification marks the key", k.path, k.later, marks[k.path])
			}
			if k.later != "" {
				if want != core.String() || tiers[k.later] != release1.String() {
					t.Errorf("mark of %s: got the first owner %s of the tier %s and the rule %s of the tier %s, want a Core owner and a Release 1 rule", k.path, first, want, k.later, tiers[k.later])
				}
				want = release1.String()
			}
			if got := k.tier.String(); got != want {
				t.Errorf("tier of %s: got %s, want %s", k.path, got, want)
			}
		})
	}
	if counts[core] == 0 || counts[release1] == 0 {
		t.Errorf("keys by tier: got %d of the Core tier and %d of the Release 1 tier, want keys of both", counts[core], counts[release1])
	}
}

// Spec: CFG-047
func TestIndex_IsWellFormed(t *testing.T) {
	s := newSchema()
	t.Run("every_row_has_its_place", func(t *testing.T) {
		if len(s.faults) != 0 {
			t.Errorf("faults of the index: got %v, want none", s.faults)
		}
	})
	t.Run("an_implied_row_holds_a_listed_key", func(t *testing.T) {
		for _, k := range s.keys {
			if !k.implied {
				continue
			}
			holds := slices.ContainsFunc(s.keys, func(other key) bool {
				return !other.implied && (strings.HasPrefix(other.path, k.path+".") || strings.HasPrefix(other.path, k.path+itemSuffix))
			})
			if !holds {
				t.Errorf("implied row %s: got no listed key below it, want one: only the index of the specification adds keys", k.path)
			}
		}
	})
	t.Run("every_form_states_what_it_takes", func(t *testing.T) {
		seen := map[*form]bool{}
		var walk func(path string, f *form)
		walk = func(path string, f *form) {
			if f == nil || seen[f] {
				return
			}
			seen[f] = true
			if f.kind == 0 || f.accepted == "" {
				t.Errorf("form of %s: got kind %d and the description %q, want both", path, f.kind, f.accepted)
			}
			if f.kind == formMap && len(f.members) == 0 && f.named == nil && f.extension == nil {
				t.Errorf("form of %s: got a map without keys, want keys or names", path)
			}
			if f.kind == formList && f.element == nil {
				t.Errorf("form of %s: got a list without a form of its items, want one", path)
			}
			for _, m := range f.members {
				walk(path+"."+m.name, m.form)
			}
			for _, alternative := range f.or {
				walk(path, alternative)
			}
			walk(path+".<name>", f.named)
			walk(path+"[]", f.element)
		}
		walk("", s.top)
	})
}

// overviewKeys returns the keys of a table of section 8 of the overview:
// every part in backquotes of the first cell of each row.
func overviewKeys(t *testing.T, start string) []string {
	t.Helper()
	var keys []string
	for _, row := range tableOf(t, readSpec(t, "00-overview.md"), start) {
		keys = append(keys, leadingKeys(row[0])...)
	}
	sort.Strings(keys)
	return keys
}

// Spec: CFG-047
func TestIndex_HasTheKeysOfTheOverview(t *testing.T) {
	s := newSchema()
	tests := []struct {
		name string
		// start is the line before the table of the overview.
		start string
		got   func() []string
	}{
		{
			name: "top_level_keys", start: "The configuration is one YAML file.",
			got: func() []string { return append(s.top.memberNames(), "x-<name>") },
		},
		{
			name: "keys_of_a_service", start: "Keys of a service, each with one meaning everywhere:",
			got: func() []string { return s.top.member("services").named.memberNames() },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, want := tt.got(), overviewKeys(t, tt.start)
			sort.Strings(got)
			if !slices.Equal(got, want) {
				t.Errorf("keys:\n got %v\nwant %v", got, want)
			}
		})
	}
}

// Spec: CFG-026
func TestIndex_EntryOfAnEnvironmentTakesTheOverrideKeys(t *testing.T) {
	s := newSchema()
	entry := s.top.member(keyEnvironments).named
	got := entry.memberNames()
	var want []string
	for _, name := range s.top.memberNames() {
		if notPerEnvironment(name) == "" {
			want = append(want, name)
		}
	}
	want = append(want, keyConfirm)
	if !slices.Equal(got, want) {
		t.Errorf("keys of an entry:\n got %v\nwant %v", got, want)
	}
	for _, name := range want[:len(want)-1] {
		if entry.member(name) != s.top.member(name) {
			t.Errorf("form of %s in an entry: got another form, want that of the top-level key", name)
		}
	}
}
