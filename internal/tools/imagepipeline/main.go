// Command imagepipeline makes the decisions of the image pipeline of the
// ingress (.github/workflows/ingress-image.yml; DST-043, DST-044) that
// depend on the repository alone. The workflow asks the registry itself
// and passes what it finds to this command.
//
//	imagepipeline plan [-repo DIR]
//	imagepipeline tag -tag caddy/v<version> [-repo DIR] [-main REF]
//	imagepipeline line -line <n> -withdrawn FILE < tags
//	imagepipeline pins -base REV -head REV [-repo DIR]
//
// "plan" states the image of the commit HEAD: the Caddy version, the
// version and the line of the switch module, the commit that last changed
// what the image is built from, its time, and the precise tag. It also
// states whether the tag caddy/v<version> of the module exists. The output
// has one line "key=value" for each value, the form of the file that
// GITHUB_OUTPUT names.
//
// "tag" checks a tag caddy/v<version>: it names a commit of the main branch,
// and the switch module of that commit has that version.
//
// "line" reads the tags of the registry, one on each line, and prints the
// precise tag that the tag of the line names: the newest image of the line
// whose precise tag the list of withdrawn images does not name.
//
// "pins" checks that a change, from the commit where REV-base and REV-head
// meet to REV-head, changes only pinned versions below caddy/: the
// requirements of the module file, the checksums, and the base images of the
// build file.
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
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// gitTimeout bounds one run of git.
	gitTimeout = time.Minute

	// versionFile holds the constant Version of the switch module.
	versionFile = "caddy/trafficswitch/handler.go"
	// moduleFile is the module file of the switch module, which names the
	// Caddy version.
	moduleFile = "caddy/go.mod"
	// caddyModule is the Go module of Caddy.
	caddyModule = "github.com/caddyserver/caddy/v2"
	// tagPrefix begins the tag of a version of the switch module, which
	// the Go tools need for a module in a folder.
	tagPrefix = "caddy/v"
	// timeLayout is the form of the time in a precise tag, in UTC.
	timeLayout = "20060102T1504Z"
)

// testPaths leave tests and their data out of a list of paths: the file
// .dockerignore keeps them out of the build context, and they are no part of
// the module that a program links.
func testPaths() []string {
	return []string{":(exclude,glob)caddy/**/*_test.go", ":(exclude,glob)caddy/**/testdata/**"}
}

// contentPaths returns the paths of what the image is built from: the build
// file and what it copies into the image.
func contentPaths() []string {
	return append([]string{
		"caddy/Dockerfile", "caddy/Caddyfile", "caddy/go.mod", "caddy/go.sum",
		"caddy/cmd", "caddy/internal", "caddy/trafficswitch",
	}, testPaths()...)
}

// modulePaths returns the paths of the source of the switch module: its
// packages, without the program of the image.
func modulePaths() []string {
	return append([]string{"caddy/internal", "caddy/trafficswitch"}, testPaths()...)
}

var (
	// releaseVersion is a version of a release: no pseudo-version, whose
	// suffix holds a second dash.
	releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.]+)?$`)
	// moduleVersion is a version of the switch module.
	moduleVersion = regexp.MustCompile(`^([0-9]+)\.[0-9]+\.[0-9]+$`)
	// preciseTag is the precise tag of an image: the Caddy version, the
	// version of the module and the time.
	preciseTag = regexp.MustCompile(`^(.+)-([0-9]+\.[0-9]+\.[0-9]+)-([0-9]{8}T[0-9]{4}Z)$`)
	// dateField is the date of a line of the list of withdrawn images.
	dateField = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	ctx := context.Background()
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	repo := flags.String("repo", ".", "directory of the repository")
	switch os.Args[1] {
	case "plan":
		parse(flags)
		err = runPlan(ctx, os.Stdout, *repo)
	case "tag":
		name := flags.String("tag", "", "the tag caddy/v<version>")
		mainBranch := flags.String("main", "refs/remotes/origin/main", "the main branch")
		parse(flags)
		err = runTag(ctx, os.Stdout, *repo, *name, *mainBranch)
	case "line":
		line := flags.Int("line", 0, "the line")
		withdrawn := flags.String("withdrawn", "", "file with the withdrawn images")
		parse(flags)
		err = runLine(os.Stdin, os.Stdout, *line, *withdrawn)
	case "pins":
		base := flags.String("base", "", "the base of the change")
		head := flags.String("head", "", "the head of the change")
		parse(flags)
		err = runPins(ctx, os.Stdout, *repo, *base, *head)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "imagepipeline:", err)
		os.Exit(1)
	}
}

func parse(flags *flag.FlagSet) {
	if err := flags.Parse(os.Args[2:]); err != nil || flags.NArg() != 0 {
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: imagepipeline plan|tag|line|pins [options]; the package comment names the options")
	os.Exit(2)
}

// image is what "plan" states of the image of a commit.
type image struct {
	caddy  string
	module string
	line   int
	// revision is the commit that last changed what the image is built
	// from, and created its time.
	revision string
	created  time.Time
	// moduleTag is the tag of the version of the module, and moduleTagFound
	// states whether it exists.
	moduleTag      string
	moduleTagFound bool
}

// tag is the precise tag of the image.
func (i image) tag() string {
	return i.caddy + "-" + i.module + "-" + i.created.UTC().Format(timeLayout)
}

func runPlan(ctx context.Context, out io.Writer, repo string) error {
	i, err := plan(ctx, repo)
	if err != nil {
		return err
	}
	state := "waiting"
	if i.moduleTagFound {
		state = "ready"
	}
	_, err = fmt.Fprintf(out, "caddy=%s\nmodule=%s\nline=%d\nrevision=%s\ncreated=%s\ntag=%s\nmodule-tag=%s\nmodule-tag-state=%s\n",
		i.caddy, i.module, i.line, i.revision, i.created.UTC().Format(time.RFC3339), i.tag(), i.moduleTag, state)
	return err
}

// plan states the image of the commit HEAD of the repository. The tag of the
// version of the module must name a commit before HEAD whose module source
// is that of HEAD; a missing tag is stated, not refused.
func plan(ctx context.Context, repo string) (image, error) {
	var i image
	if err := refuseOption(repo); err != nil {
		return i, err
	}
	content, err := git(ctx, repo, "show", "HEAD:"+moduleFile)
	if err != nil {
		return i, err
	}
	if i.caddy, err = caddyVersion(content); err != nil {
		return i, fmt.Errorf("%s: %w", moduleFile, err)
	}
	if content, err = git(ctx, repo, "show", "HEAD:"+versionFile); err != nil {
		return i, err
	}
	if i.module, i.line, err = switchModuleVersion(content); err != nil {
		return i, fmt.Errorf("%s: %w", versionFile, err)
	}
	last, err := git(ctx, repo, append([]string{"log", "-1", "--format=%H %ct", "HEAD", "--"}, contentPaths()...)...)
	if err != nil {
		return i, err
	}
	fields := strings.Fields(string(last))
	if len(fields) != 2 {
		return i, errors.New("no commit changed what the image is built from")
	}
	seconds, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return i, fmt.Errorf("time of the commit %s: %w", fields[0], err)
	}
	i.revision, i.created = fields[0], time.Unix(seconds, 0).UTC()

	i.moduleTag = tagPrefix + i.module
	commit, found, err := resolveTag(ctx, repo, i.moduleTag)
	if err != nil || !found {
		return i, err
	}
	i.moduleTagFound = true
	before, err := gitStatus(ctx, repo, "merge-base", "--is-ancestor", commit, "HEAD")
	if err != nil {
		return i, err
	}
	if !before {
		return i, fmt.Errorf("the tag %s names the commit %s, which is not in the history of HEAD", i.moduleTag, commit)
	}
	same, err := gitStatus(ctx, repo, append([]string{"diff", "--quiet", commit, "HEAD", "--"}, modulePaths()...)...)
	if err != nil {
		return i, err
	}
	if !same {
		return i, fmt.Errorf("the switch module changed after the tag %s: its version is raised and the new version is tagged before an image is built", i.moduleTag)
	}
	return i, nil
}

func runTag(ctx context.Context, out io.Writer, repo, name, mainBranch string) error {
	for _, argument := range []string{repo, name, mainBranch} {
		if err := refuseOption(argument); err != nil {
			return err
		}
	}
	version, found := strings.CutPrefix(name, tagPrefix)
	if !found || !moduleVersion.MatchString(version) {
		return fmt.Errorf("the tag %q is not of the form %s<major>.<minor>.<patch>", name, tagPrefix)
	}
	commit, found, err := resolveTag(ctx, repo, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("the tag %s does not exist", name)
	}
	onMain, err := gitStatus(ctx, repo, "merge-base", "--is-ancestor", commit, mainBranch)
	if err != nil {
		return err
	}
	if !onMain {
		return fmt.Errorf("the tag %s names the commit %s, which is not a commit of %s", name, commit, mainBranch)
	}
	content, err := git(ctx, repo, "show", commit+":"+versionFile)
	if err != nil {
		return err
	}
	got, _, err := switchModuleVersion(content)
	if err != nil {
		return fmt.Errorf("%s at %s: %w", versionFile, commit, err)
	}
	if got != version {
		return fmt.Errorf("the tag %s names the commit %s, whose switch module has the version %s", name, commit, got)
	}
	_, err = fmt.Fprintf(out, "The tag %s names the commit %s of the main branch, whose switch module has the version %s.\n", name, commit, version)
	return err
}

func runLine(in io.Reader, out io.Writer, line int, withdrawnFile string) error {
	if line < 1 || withdrawnFile == "" {
		return errors.New("-line and -withdrawn are needed")
	}
	content, err := os.ReadFile(withdrawnFile) //nolint:gosec // The path is an argument of the workflow that runs the command.
	if err != nil {
		return err
	}
	withdrawn, err := parseWithdrawn(content)
	if err != nil {
		return fmt.Errorf("%s: %w", withdrawnFile, err)
	}
	tags, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	target, err := lineTarget(strings.Fields(string(tags)), line, withdrawn)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, target)
	return err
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
	problems := checkPins(string(names), string(diff))
	if len(problems) > 0 {
		return fmt.Errorf("the change does more than raise pinned versions below caddy/:\n  %s", strings.Join(problems, "\n  "))
	}
	_, err = fmt.Fprintln(out, "The change raises pinned versions below caddy/ only.")
	return err
}

// caddyVersion returns the version of Caddy that a module file requires,
// without its "v".
func caddyVersion(content []byte) (string, error) {
	for line := range strings.Lines(string(content)) {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(fields) < 2 || fields[0] != caddyModule {
			continue
		}
		version := strings.TrimPrefix(fields[1], "v")
		if !strings.HasPrefix(fields[1], "v") || !releaseVersion.MatchString(version) {
			return "", fmt.Errorf("the requirement of %s names %s, not a version of a release", caddyModule, fields[1])
		}
		return version, nil
	}
	return "", fmt.Errorf("no requirement of %s", caddyModule)
}

// switchModuleVersion returns the constant Version of a Go source file, and
// the line that its first number names.
func switchModuleVersion(content []byte) (string, int, error) {
	file, err := parser.ParseFile(token.NewFileSet(), versionFile, content, parser.SkipObjectResolution)
	if err != nil {
		return "", 0, err
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for index, name := range value.Names {
				if name.Name != "Version" || index >= len(value.Values) {
					continue
				}
				literal, ok := value.Values[index].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return "", 0, errors.New("the constant Version is no string literal")
				}
				version, err := strconv.Unquote(literal.Value)
				if err != nil {
					return "", 0, err
				}
				match := moduleVersion.FindStringSubmatch(version)
				if match == nil {
					return "", 0, fmt.Errorf("the constant Version is %q, not <major>.<minor>.<patch>", version)
				}
				line, err := strconv.Atoi(match[1])
				if err != nil || line < 1 {
					return "", 0, fmt.Errorf("the constant Version is %q, whose line is not 1 or higher", version)
				}
				return version, line, nil
			}
		}
	}
	return "", 0, errors.New("no constant Version")
}

// precise is a precise tag, read into its parts.
type precise struct {
	tag     string
	line    int
	created time.Time
}

// parsePrecise reads a precise tag. ok is false for any other tag.
func parsePrecise(tag string) (p precise, ok bool) {
	match := preciseTag.FindStringSubmatch(tag)
	if match == nil || !releaseVersion.MatchString(match[1]) {
		return p, false
	}
	module := moduleVersion.FindStringSubmatch(match[2])
	created, err := time.Parse(timeLayout, match[3])
	if module == nil || err != nil {
		return p, false
	}
	line, err := strconv.Atoi(module[1])
	if err != nil {
		return p, false
	}
	return precise{tag: tag, line: line, created: created}, true
}

// parseWithdrawn reads the list of withdrawn images: on each line a precise
// tag, the date of the withdrawal and the reason. A line that begins with
// "#" is a comment.
func parseWithdrawn(content []byte) (map[string]bool, error) {
	withdrawn := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for number := 1; scanner.Scan(); number++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !dateField.MatchString(fields[1]) {
			return nil, fmt.Errorf("line %d: want a precise tag, a date and a reason", number)
		}
		if _, ok := parsePrecise(fields[0]); !ok {
			return nil, fmt.Errorf("line %d: %q is no precise tag of an image", number, fields[0])
		}
		if _, err := time.Parse(time.DateOnly, fields[1]); err != nil {
			return nil, fmt.Errorf("line %d: the date is no date of the calendar", number)
		}
		if withdrawn[fields[0]] {
			return nil, fmt.Errorf("line %d: %s is listed twice", number, fields[0])
		}
		withdrawn[fields[0]] = true
	}
	return withdrawn, scanner.Err()
}

// lineTarget returns the precise tag that the tag of a line names: of the
// precise tags of the line that are not withdrawn, the one with the latest
// time, and of two with the same time the greater. Tags of another form are
// passed over: the registry also holds the tags of the signatures.
func lineTarget(tags []string, line int, withdrawn map[string]bool) (string, error) {
	var candidates []precise
	for _, tag := range tags {
		p, ok := parsePrecise(tag)
		if ok && p.line == line && !withdrawn[tag] {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("no image of line %d is published that is not withdrawn", line)
	}
	newest := slices.MaxFunc(candidates, func(a, b precise) int {
		if c := a.created.Compare(b.created); c != 0 {
			return c
		}
		return strings.Compare(a.tag, b.tag)
	})
	return newest.tag, nil
}

// pinCheck returns the check of a changed line of a file whose pinned
// versions a change may raise, and nil for any other file.
func pinCheck(file string) func(string) bool {
	switch file {
	case "caddy/go.mod":
		return isRequirement
	case "caddy/go.sum":
		return isChecksum
	case "caddy/Dockerfile":
		return isBaseImage
	default:
		return nil
	}
}

var (
	requirement = regexp.MustCompile(`^(?:require\s+)?([^\s()]+)\s+v[0-9][^\s]*(?:\s+//\s+indirect)?$`)
	checksum    = regexp.MustCompile(`^[^\s]+\s+v[0-9][^\s]*\s+h1:[A-Za-z0-9+/]+=*$`)
	baseImage   = regexp.MustCompile(`^FROM\s+\S`)
)

// isRequirement reports whether a line of a module file is a requirement. The
// words of the other directives begin no requirement.
func isRequirement(line string) bool {
	match := requirement.FindStringSubmatch(line)
	directives := []string{"module", "go", "toolchain", "godebug", "require", "replace", "exclude", "retract", "tool", "ignore"}
	return match != nil && !slices.Contains(directives, match[1])
}

func isChecksum(line string) bool { return checksum.MatchString(line) }

func isBaseImage(line string) bool { return baseImage.MatchString(line) }

// checkPins returns what a change does beyond raising pinned versions. names
// is the output of "git diff --name-status", diff that of "git diff
// --unified=0" for the same commits.
func checkPins(names, diff string) []string {
	var problems []string
	changed := 0
	for line := range strings.Lines(names) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		changed++
		if len(fields) != 2 || fields[0] != "M" || pinCheck(fields[1]) == nil {
			problems = append(problems, "the file "+strings.Join(fields[1:], " ")+" is changed ("+fields[0]+"), which holds no pinned version that the change may raise")
		}
	}
	if changed == 0 {
		problems = append(problems, "the change changes no file")
	}
	file := ""
	for line := range strings.Lines(diff) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			file = ""
		case strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "@@"):
		case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
			check := pinCheck(file)
			if check == nil {
				continue // Named above.
			}
			if text := strings.TrimSpace(line[1:]); !check(text) {
				problems = append(problems, fmt.Sprintf("%s: the line %q is no pinned version", file, text))
			}
		}
	}
	return problems
}

// resolveTag returns the commit that a tag names, and whether it exists.
func resolveTag(ctx context.Context, repo, name string) (string, bool, error) {
	output, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/tags/"+name+"^{commit}")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(output) == 0 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(string(output)), true, nil
}

// gitStatus runs git for a question that it answers with the status 0 for
// yes and 1 for no.
func gitStatus(ctx context.Context, repo string, args ...string) (bool, error) {
	_, err := git(ctx, repo, args...)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, err
	}
}

// git runs git in the repository and returns its output.
func git(ctx context.Context, repo string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...) //nolint:gosec // The program is fixed; the repository and the revisions are arguments of the workflow, refused when they begin with a dash.
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return output, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return output, nil
}

// refuseOption refuses an argument that git would read as an option.
func refuseOption(argument string) error {
	if strings.HasPrefix(argument, "-") {
		return fmt.Errorf("the argument %q begins with a dash", argument)
	}
	return nil
}
