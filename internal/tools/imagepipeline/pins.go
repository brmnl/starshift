package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// The files whose pinned versions an automatic update may change (gate G2 of
// DST-044).
const (
	moduleFileName   = "caddy/go.mod"
	sumFileName      = "caddy/go.sum"
	buildFileName    = "caddy/Dockerfile"
	buildkitFileName = "caddy/buildkit.Dockerfile"
)

var (
	// requirementLine is a requirement of a module file: the module, its
	// version, and the mark of an indirect requirement.
	requirementLine = regexp.MustCompile(`^(?:require\s+)?([^\s()]+)\s+(v[0-9][^\s]*)(\s+//\s+indirect)?$`)
	// checksumLine is a line of a file go.sum.
	checksumLine = regexp.MustCompile(`^([^\s]+)\s+v[0-9][^\s]*?(?:/go\.mod)?\s+h1:[A-Za-z0-9+/]+=*$`)
	// baseImageLine is a line FROM of the build file: the platform, the
	// image, its tag, its digest and the name of the stage.
	baseImageLine = regexp.MustCompile(`^FROM\s+(--platform=\S+\s+)?([^\s:@]+):([^\s@]+)@(sha256:[0-9a-f]{64})(\s+[Aa][Ss]\s+\S+)?$`)
)

// directiveWords are the words of a module file that begin a line other
// than a requirement.
func directiveWords() []string {
	return []string{"module", "go", "toolchain", "godebug", "require", "replace", "exclude", "retract", "tool", "ignore"}
}

func runPins(ctx context.Context, out io.Writer, repo, base, head string) error {
	if base == "" || head == "" {
		return errors.New("-base and -head are needed")
	}
	for _, argument := range []string{repo, base, head} {
		if err := refuseOption(argument); err != nil {
			return err
		}
	}
	start, err := git(ctx, repo, "merge-base", base, head)
	if err != nil {
		return err
	}
	from := strings.TrimSpace(string(start))
	names, err := git(ctx, repo, "diff", "--no-color", "--no-renames", "--name-status", from, head)
	if err != nil {
		return err
	}
	diff, err := git(ctx, repo, "diff", "--no-color", "--no-renames", "--no-ext-diff", "--unified=0", from, head)
	if err != nil {
		return err
	}
	baseSum, err := git(ctx, repo, "show", from+":"+sumFileName)
	if err != nil {
		return err
	}
	problems := checkPins(string(names), string(diff), string(baseSum))
	if len(problems) > 0 {
		return fmt.Errorf("left to a person: the change does more than change pinned versions below caddy/:\n  %s", strings.Join(problems, "\n  "))
	}
	_, err = fmt.Fprintln(out, "The change changes only the versions of listed modules and the tags and digests of the base images below caddy/.")
	return err
}

// changedLines are the lines that a change removes from a file and adds to
// it.
type changedLines struct {
	removed []string
	added   []string
}

// checkPins returns what a change does beyond the changes that an automatic
// update may make. names is the output of "git diff --name-status", diff
// that of "git diff --unified=0" for the same commits, and baseSum the file
// go.sum of the base.
//
// The module file may change only the version of a module that it lists
// already; the file go.sum may change only lines of modules that it lists
// already; the build file and the file that names BuildKit may change only
// the tag and the digest of a line FROM, with the image, the platform and
// the stage unchanged.
func checkPins(names, diff, baseSum string) []string {
	var problems []string
	changed := 0
	for line := range strings.Lines(names) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		changed++
		if len(fields) != 2 || fields[0] != "M" || !slices.Contains([]string{moduleFileName, sumFileName, buildFileName, buildkitFileName}, fields[1]) {
			problems = append(problems, "a file outside the allowed list: "+strings.Join(fields[1:], " ")+" ("+fields[0]+")")
		}
	}
	if changed == 0 {
		problems = append(problems, "the change changes no file")
	}
	files := map[string]*changedLines{}
	file := ""
	for line := range strings.Lines(diff) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			file = ""
		case strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "--- "):
			if file == "" {
				// A deleted file names itself only here.
				file = strings.TrimPrefix(strings.TrimPrefix(line, "--- "), "a/")
			}
		case strings.HasPrefix(line, "@@"):
		case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
			if files[file] == nil {
				files[file] = &changedLines{}
			}
			text := strings.TrimSpace(line[1:])
			if line[0] == '+' {
				files[file].added = append(files[file].added, text)
			} else {
				files[file].removed = append(files[file].removed, text)
			}
		}
	}
	if lines := files[moduleFileName]; lines != nil {
		problems = append(problems, checkModuleFile(lines)...)
	}
	if lines := files[sumFileName]; lines != nil {
		problems = append(problems, checkSumFile(lines, baseSum)...)
	}
	for _, name := range []string{buildFileName, buildkitFileName} {
		if lines := files[name]; lines != nil {
			problems = append(problems, checkBuildFile(name, lines)...)
		}
	}
	return problems
}

// checkModuleFile allows a change of the version of a module that the file
// lists, and nothing else.
func checkModuleFile(lines *changedLines) []string {
	var problems []string
	read := func(texts []string) map[string]string {
		byModule := map[string]string{}
		for _, text := range texts {
			match := requirementLine.FindStringSubmatch(text)
			if match == nil || slices.Contains(directiveWords(), match[1]) {
				problems = append(problems, fmt.Sprintf("%s: the line %q is no requirement of a module", moduleFileName, text))
				continue
			}
			if _, twice := byModule[match[1]]; twice {
				problems = append(problems, fmt.Sprintf("%s: the module %s changes in two lines", moduleFileName, match[1]))
			}
			// The line without its version.
			byModule[match[1]] = match[1] + match[3]
		}
		return byModule
	}
	removed, added := read(lines.removed), read(lines.added)
	for module, line := range added {
		before, found := removed[module]
		switch {
		case !found:
			problems = append(problems, fmt.Sprintf("%s: the module %s is not listed before the change", moduleFileName, module))
		case before != line:
			problems = append(problems, fmt.Sprintf("%s: the requirement of %s changes beyond its version", moduleFileName, module))
		}
	}
	for module := range removed {
		if _, found := added[module]; !found {
			problems = append(problems, fmt.Sprintf("%s: the module %s is removed", moduleFileName, module))
		}
	}
	slices.Sort(problems)
	return problems
}

// checkSumFile allows a change of the lines of modules that the file go.sum
// of the base lists.
func checkSumFile(lines *changedLines, baseSum string) []string {
	listed := map[string]bool{}
	for line := range strings.Lines(baseSum) {
		if fields := strings.Fields(line); len(fields) > 0 {
			listed[fields[0]] = true
		}
	}
	var problems []string
	for _, text := range append(slices.Clone(lines.removed), lines.added...) {
		match := checksumLine.FindStringSubmatch(text)
		switch {
		case match == nil:
			problems = append(problems, fmt.Sprintf("%s: the line %q is no checksum of a module", sumFileName, text))
		case !listed[match[1]]:
			problems = append(problems, fmt.Sprintf("%s: the module %s is not listed before the change", sumFileName, match[1]))
		}
	}
	return problems
}

// checkBuildFile allows a change of the tag and the digest of a line FROM of
// the build file or of the file that names BuildKit, with the image, its
// platform and the name of its stage unchanged.
func checkBuildFile(name string, lines *changedLines) []string {
	if len(lines.removed) != len(lines.added) {
		return []string{fmt.Sprintf("%s: %d lines are removed and %d added, not the same lines FROM with new tags and digests", name, len(lines.removed), len(lines.added))}
	}
	var problems []string
	for index := range lines.removed {
		before := baseImageLine.FindStringSubmatch(lines.removed[index])
		after := baseImageLine.FindStringSubmatch(lines.added[index])
		switch {
		case before == nil:
			problems = append(problems, fmt.Sprintf("%s: the line %q is no line FROM of an image by tag and digest", name, lines.removed[index]))
		case after == nil:
			problems = append(problems, fmt.Sprintf("%s: the line %q is no line FROM of an image by tag and digest", name, lines.added[index]))
		case before[1] != after[1] || before[2] != after[2] || before[5] != after[5]:
			problems = append(problems, fmt.Sprintf("%s: the line %q changes more than the tag and the digest of %q", name, lines.added[index], lines.removed[index]))
		}
	}
	return problems
}
