// Command speccheck checks the link between the requirements of the
// specification and the tests.
//
// It reads the requirement identifiers and tiers from docs/spec, the
// comments of the form "// Spec: XXX-000" from the test files, and the list
// of Core requirements that are not complete yet. It fails when a comment
// names no requirement, when a Core requirement has no test and is not
// listed, and when the list does not match the tests. With -base it also
// fails when the list grew since the given commit.
//
// With -tests XXX-000 it checks nothing and lists the test and fuzz functions
// that name the requirement: those whose doc comment or body holds a "// Spec:"
// comment with its identifier. Each line holds the folder of the package,
// the name of the test and, for a file that needs the build tag
// "integration", the word "integration". The release workflow runs the
// tests of SEC-027 from this list.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	specDir     = "docs/spec"
	pendingFile = "internal/tools/speccheck/pending.txt"

	tierCore     = "Core"
	tierRelease1 = "Release 1"

	gitTimeout = 30 * time.Second
)

// problem is one finding, with the place it concerns.
type problem struct {
	file    string
	line    int
	message string
}

func (p problem) String() string {
	if p.line > 0 {
		return fmt.Sprintf("%s:%d: %s", p.file, p.line, p.message)
	}
	return fmt.Sprintf("%s: %s", p.file, p.message)
}

// state is what the check compares: the tier of every requirement, the
// places of the tests of each requirement, and the list of requirements
// that are not complete, with true for an entry marked partial.
type state struct {
	tiers   map[string]string
	tests   map[string][]string
	pending map[string]bool
}

func main() {
	root := flag.String("root", ".", "root directory of the repository")
	base := flag.String("base", "", "commit to compare the list with: the list must not have grown since")
	tests := flag.String("tests", "", "a requirement whose test functions are listed instead of a check")
	flag.Parse()

	if *tests != "" {
		found, err := listTests(os.DirFS(*root), *tests)
		if err != nil {
			fmt.Fprintln(os.Stderr, "speccheck:", err)
			os.Exit(2)
		}
		for _, test := range found {
			fmt.Println(test)
		}
		return
	}

	problems, summary, err := run(context.Background(), *root, *base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "speccheck:", err)
		os.Exit(2)
	}
	fmt.Println(summary)
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		fmt.Fprintf(os.Stderr, "speccheck: %d problems\n", len(problems))
		os.Exit(1)
	}
}

// run checks the repository at root and returns the problems found and a
// summary line.
func run(ctx context.Context, root, base string) ([]problem, string, error) {
	current, problems, err := readState(os.DirFS(root))
	if err != nil {
		return nil, "", err
	}
	problems = append(problems, check(current)...)
	summary := summarise(current)

	if base != "" {
		baseState, found, err := readBase(ctx, root, base)
		if err != nil {
			return nil, "", err
		}
		if found {
			problems = append(problems, compare(baseState, current)...)
		} else {
			summary += "\nThe base commit has no list; the list is not compared."
		}
	}
	return problems, summary, nil
}

// readState reads the requirements, the tests and the list from a file tree.
func readState(tree fs.FS) (state, []problem, error) {
	var problems []problem
	tiers, found, err := readRequirements(tree)
	if err != nil {
		return state{}, nil, err
	}
	problems = append(problems, found...)

	tests, found, err := readTests(tree)
	if err != nil {
		return state{}, nil, err
	}
	problems = append(problems, found...)

	pending := map[string]bool{}
	content, err := fs.ReadFile(tree, pendingFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Without a list, every Core requirement needs a test.
	case err != nil:
		return state{}, nil, fmt.Errorf("read the list: %w", err)
	default:
		pending, found = parsePending(content)
		problems = append(problems, found...)
	}
	return state{tiers: tiers, tests: tests, pending: pending}, problems, nil
}

// readRequirements reads the identifier and tier of every requirement
// from the documents of the specification.
func readRequirements(tree fs.FS) (map[string]string, []problem, error) {
	names, err := fs.Glob(tree, specDir+"/*.md")
	if err != nil {
		return nil, nil, fmt.Errorf("list the specification: %w", err)
	}
	if len(names) == 0 {
		return nil, nil, fmt.Errorf("no specification document found in %s", specDir)
	}
	tiers := map[string]string{}
	var problems []problem
	for _, name := range names {
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return nil, nil, fmt.Errorf("read the specification: %w", err)
		}
		problems = append(problems, parseRequirements(name, content, tiers)...)
	}
	return tiers, problems, nil
}

// parseRequirements adds the requirements of one document to tiers. A
// requirement is a heading "### XXX-000 Title" outside a code block,
// followed by the line "**Tier:** Core" or "**Tier:** Release 1".
func parseRequirements(name string, content []byte, tiers map[string]string) []problem {
	heading := regexp.MustCompile(`^### ([A-Z]{3}-[0-9]{3}) \S`)
	tier := regexp.MustCompile(`^\*\*Tier:\*\* (.+?)\s*$`)

	var problems []problem
	inCodeBlock := false
	awaiting, awaitingLine := "", 0
	for number, line := range strings.Split(string(content), "\n") {
		number++
		if strings.HasPrefix(line, "```") {
			inCodeBlock = !inCodeBlock
			continue
		}
		if inCodeBlock {
			continue
		}
		if awaiting != "" {
			if strings.TrimSpace(line) == "" {
				continue
			}
			m := tier.FindStringSubmatch(line)
			switch {
			case m == nil:
				problems = append(problems, problem{name, awaitingLine, fmt.Sprintf("requirement %s has no tier line", awaiting)})
			case m[1] != tierCore && m[1] != tierRelease1:
				problems = append(problems, problem{name, number, fmt.Sprintf("requirement %s has the unknown tier %q", awaiting, m[1])})
			default:
				tiers[awaiting] = m[1]
			}
			awaiting = ""
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			if _, exists := tiers[m[1]]; exists {
				problems = append(problems, problem{name, number, fmt.Sprintf("requirement %s is defined more than once", m[1])})
				continue
			}
			awaiting, awaitingLine = m[1], number
		}
	}
	if awaiting != "" {
		problems = append(problems, problem{name, awaitingLine, fmt.Sprintf("requirement %s has no tier line", awaiting)})
	}
	return problems
}

// readTests reads the "// Spec:" comments of every test file and returns,
// for each identifier, the places that name it.
func readTests(tree fs.FS) (map[string][]string, []problem, error) {
	tests := map[string][]string{}
	var problems []problem
	err := walkTestFiles(tree, func(name string, content []byte) error {
		found, err := parseTestFile(name, content, tests)
		if err != nil {
			return err
		}
		problems = append(problems, found...)
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("read the test files: %w", err)
	}
	return tests, problems, nil
}

// walkTestFiles calls visit for every test file of the tree, outside the
// folders that hold no tests of the module.
func walkTestFiles(tree fs.FS, visit func(name string, content []byte) error) error {
	return fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name != "." && (strings.HasPrefix(entry.Name(), ".") || slices.Contains([]string{"bin", "testdata", "vendor"}, entry.Name())) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, "_test.go") {
			return nil
		}
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		return visit(name, content)
	})
}

// listTests returns the test and fuzz functions that name a requirement in a
// "// Spec:" comment of their doc comment or their body, in the order of
// the packages and names, each as "<folder> <name>", with " integration"
// for a file that needs the build tag "integration". It fails when a
// comment names the requirement outside a test function, whose test the
// list would then miss.
func listTests(tree fs.FS, id string) ([]string, error) {
	if !regexp.MustCompile(`^[A-Z]{3}-[0-9]{3}$`).MatchString(id) {
		return nil, fmt.Errorf("-tests: %q is no requirement identifier", id)
	}
	var found []string
	err := walkTestFiles(tree, func(name string, content []byte) error {
		files := token.NewFileSet()
		file, err := parser.ParseFile(files, name, content, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", name, err)
		}
		integration := false
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if constraint, ok := strings.CutPrefix(comment.Text, "//go:build "); ok && comment.Pos() < file.Package {
					integration = regexp.MustCompile(`(^|[^!\w])integration\b`).MatchString(constraint)
				}
			}
		}
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if !namesRequirement(comment.Text, id) {
					continue
				}
				test := enclosingTest(file, comment.Pos())
				if test == "" {
					return fmt.Errorf("%s:%d: the comment names %s outside a test function", name, files.Position(comment.Pos()).Line, id)
				}
				line := "./" + path.Dir(name) + " " + test
				if integration {
					line += " integration"
				}
				if !slices.Contains(found, line) {
					found = append(found, line)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the test files: %w", err)
	}
	slices.Sort(found)
	return found, nil
}

// namesRequirement reports whether a comment is a "// Spec:" comment that
// names the requirement.
func namesRequirement(text, id string) bool {
	rest, ok := strings.CutPrefix(text, "// Spec: ")
	if !ok {
		return false
	}
	for _, named := range strings.Split(rest, ",") {
		if strings.TrimSpace(named) == id {
			return true
		}
	}
	return false
}

// enclosingTest returns the name of the test or fuzz function whose doc
// comment or body holds the position, or the empty string. "go test -run"
// selects both kinds by name.
func enclosingTest(file *ast.File, at token.Pos) string {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || (!strings.HasPrefix(fn.Name.Name, "Test") && !strings.HasPrefix(fn.Name.Name, "Fuzz")) {
			continue
		}
		begin := fn.Pos()
		if fn.Doc != nil {
			begin = fn.Doc.Pos()
		}
		if begin <= at && at < fn.End() {
			return fn.Name.Name
		}
	}
	return ""
}

// parseTestFile adds the "// Spec:" comments of one test file to tests.
// Only comments count; the same text inside a string does not.
func parseTestFile(name string, content []byte, tests map[string][]string) ([]problem, error) {
	marker := regexp.MustCompile(`(?i)^//\s*spec\s*:`)
	identifier := regexp.MustCompile(`^[A-Z]{3}-[0-9]{3}$`)

	files := token.NewFileSet()
	file, err := parser.ParseFile(files, name, content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	var problems []problem
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if !marker.MatchString(comment.Text) {
				continue
			}
			line := files.Position(comment.Pos()).Line
			rest, ok := strings.CutPrefix(comment.Text, "// Spec: ")
			if !ok {
				problems = append(problems, problem{name, line, fmt.Sprintf("comment %q does not have the form \"// Spec: XXX-000\"", comment.Text)})
				continue
			}
			for _, id := range strings.Split(rest, ",") {
				id = strings.TrimSpace(id)
				if !identifier.MatchString(id) {
					problems = append(problems, problem{name, line, fmt.Sprintf("comment %q does not have the form \"// Spec: XXX-000\"", comment.Text)})
					continue
				}
				tests[id] = append(tests[id], fmt.Sprintf("%s:%d", name, line))
			}
		}
	}
	return problems, nil
}

// parsePending reads the list of Core requirements that are not complete:
// one identifier per line, in ascending order, with the word "partial"
// after the identifier of a requirement that has tests and is not complete.
// Empty lines and lines that start with "#" are ignored.
func parsePending(content []byte) (map[string]bool, []problem) {
	entry := regexp.MustCompile(`^([A-Z]{3}-[0-9]{3})( partial)?$`)

	pending := map[string]bool{}
	var problems []problem
	previous := ""
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for number := 1; scanner.Scan(); number++ {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := entry.FindStringSubmatch(line)
		if m == nil {
			problems = append(problems, problem{pendingFile, number, fmt.Sprintf("line %q is neither \"XXX-000\" nor \"XXX-000 partial\"", line)})
			continue
		}
		if m[1] <= previous {
			problems = append(problems, problem{pendingFile, number, fmt.Sprintf("%s is not in ascending order or is listed twice", m[1])})
		}
		previous = m[1]
		pending[m[1]] = m[2] != ""
	}
	return pending, problems
}

// check compares the requirements, the tests and the list.
func check(s state) []problem {
	var problems []problem
	for _, id := range sortedKeys(s.tests) {
		if _, exists := s.tiers[id]; !exists {
			for _, place := range s.tests[id] {
				problems = append(problems, problem{file: place, message: fmt.Sprintf("the comment names %s, which is no requirement", id)})
			}
		}
	}
	for _, id := range sortedKeys(s.pending) {
		switch s.tiers[id] {
		case tierCore:
		case tierRelease1:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s is a Release 1 requirement; the list holds Core requirements only", id)})
		default:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s is no requirement", id)})
		}
	}
	for _, id := range sortedKeys(s.tiers) {
		if s.tiers[id] != tierCore {
			continue
		}
		partial, listed := s.pending[id]
		tested := len(s.tests[id]) > 0
		switch {
		case !listed && !tested:
			problems = append(problems, problem{file: specDir, message: fmt.Sprintf("Core requirement %s has no test and is not listed in %s", id, pendingFile)})
		case listed && !partial && tested:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s has a test (%s): mark it \"partial\", or remove it when all its cases are covered", id, s.tests[id][0])})
		case listed && partial && !tested:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s is marked \"partial\" and has no test", id)})
		}
	}
	return problems
}

// compare checks that the list did not grow since the base: no entry was
// added for a requirement that was a Core requirement at the base, and no
// entry lost its mark "partial".
func compare(base, current state) []problem {
	var problems []problem
	for _, id := range sortedKeys(current.pending) {
		wasPartial, wasListed := base.pending[id]
		switch {
		case !wasListed && base.tiers[id] == tierCore:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s was added to the list; the list only shrinks", id)})
		case wasListed && wasPartial && !current.pending[id]:
			problems = append(problems, problem{file: pendingFile, message: fmt.Sprintf("%s lost its mark \"partial\"; the list only shrinks", id)})
		}
	}
	return problems
}

// summarise returns the counts of requirements by tier and state.
func summarise(s state) string {
	var core, complete, partial, pending, release1, release1Tested int
	for id, tier := range s.tiers {
		tested := len(s.tests[id]) > 0
		if tier != tierCore {
			release1++
			if tested {
				release1Tested++
			}
			continue
		}
		core++
		isPartial, listed := s.pending[id]
		switch {
		case listed && isPartial:
			partial++
		case listed || !tested:
			pending++
		default:
			complete++
		}
	}
	return fmt.Sprintf("Core: %d requirements, %d complete, %d partial, %d without a test.\nRelease 1: %d requirements, %d with a test.",
		core, complete, partial, pending, release1, release1Tested)
}

// readBase reads the requirements and the list of a commit. It reports
// false when the commit has no list.
func readBase(ctx context.Context, root, revision string) (state, bool, error) {
	if strings.HasPrefix(revision, "-") {
		return state{}, false, fmt.Errorf("%q is not a commit", revision)
	}
	resolved, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", revision+"^{commit}")
	if err != nil {
		return state{}, false, fmt.Errorf("resolve the base commit %q: %w", revision, err)
	}
	commit := strings.TrimSpace(string(resolved))

	listing, err := git(ctx, root, "ls-tree", "-r", "--name-only", commit, "--", specDir, pendingFile)
	if err != nil {
		return state{}, false, fmt.Errorf("list the files of the base commit: %w", err)
	}
	base := state{tiers: map[string]string{}, pending: map[string]bool{}}
	found := false
	for _, name := range strings.Split(strings.TrimSpace(string(listing)), "\n") {
		isSpec := path.Dir(name) == specDir && strings.HasSuffix(name, ".md")
		if !isSpec && name != pendingFile {
			continue
		}
		content, err := git(ctx, root, "cat-file", "blob", commit+":"+name)
		if err != nil {
			return state{}, false, fmt.Errorf("read %s of the base commit: %w", name, err)
		}
		if isSpec {
			// Problems of the base are not problems of this change.
			_ = parseRequirements(name, content, base.tiers)
			continue
		}
		base.pending, _ = parsePending(content)
		found = true
	}
	return base, found, nil
}

// git runs one git command in the repository at root and returns its
// output. The command gets no variable of the environment that starts with
// "GIT_": such a variable, which git sets for a hook and for a command of
// a rebase, would point the command at another repository than root.
func git(ctx context.Context, root string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...) //nolint:gosec // The arguments are fixed, except a commit that was checked and file names that git listed.
	cmd.Env = withoutGitVariables(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return output, nil
}

// withoutGitVariables returns the environment without the variables whose
// names start with "GIT_".
func withoutGitVariables(environment []string) []string {
	kept := make([]string, 0, len(environment))
	for _, variable := range environment {
		if !strings.HasPrefix(variable, "GIT_") {
			kept = append(kept, variable)
		}
	}
	return kept
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
