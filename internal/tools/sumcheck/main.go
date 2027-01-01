// Command sumcheck checks the recorded checksums of the dependencies of one
// Go module against the public checksum database of Go (SEC-031).
//
// The Go command asks the database only for a module that the file go.sum
// does not name yet. A line that a change adds to the file by hand is
// therefore never compared with the database. This command makes that
// comparison: it lets the Go command work out the checksums in a folder
// without a file go.sum, in which every checksum has to come from the
// database, and compares the result with the file. It fails when a
// checksum differs, and when it could not check a line of the file.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// checkTimeout bounds one run of the check.
	checkTimeout = 10 * time.Minute
	// database is the public checksum database, whose key the Go command
	// holds.
	database = "sum.golang.org"
)

func main() {
	module := flag.String("module", "", "directory of the Go module to check")
	flag.Parse()
	if *module == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: sumcheck -module DIR")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Stdout, *module); err != nil {
		fmt.Fprintln(os.Stderr, "sumcheck:", err)
		os.Exit(1)
	}
}

// key names one line of a file go.sum: a module, and its version with
// "/go.mod" at the end for the checksum of the module file alone.
type key struct {
	path    string
	version string
}

func (k key) String() string { return k.path + " " + k.version }

func run(ctx context.Context, out io.Writer, module string) (err error) {
	recordedText, err := os.ReadFile(filepath.Join(module, "go.sum")) //nolint:gosec // The path is an argument of the person who runs the check.
	if err != nil {
		return err
	}
	recorded, err := parseSums(recordedText)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Join(module, "go.sum"), err)
	}
	requirements, err := os.ReadFile(filepath.Join(module, "go.mod")) //nolint:gosec // The path is an argument of the person who runs the check.
	if err != nil {
		return err
	}
	folder, err := os.MkdirTemp("", "sumcheck-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(folder)) }()
	if err := os.WriteFile(filepath.Join(folder, "go.mod"), requirements, 0o600); err != nil { //nolint:gosec // The file lies in the folder that the check created.
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	// The module graph needs the module file of each module in it. The Go
	// command checks each of them and records its checksum. The first of
	// the two commands creates the file go.sum, without which the second
	// records nothing.
	for _, arguments := range [][]string{{"mod", "download"}, {"list", "-m", "all"}} {
		if _, err := goCommand(ctx, folder, arguments...); err != nil {
			return err
		}
	}
	graph, err := os.ReadFile(filepath.Join(folder, "go.sum")) //nolint:gosec // The file lies in the folder that the check created.
	if err != nil {
		return err
	}
	public, err := parseSums(graph)
	if err != nil {
		return fmt.Errorf("checksums of the module graph: %w", err)
	}
	// The content of a module, and its module file with it.
	arguments := []string{"mod", "download", "-json"}
	for k := range recorded {
		if !strings.HasSuffix(k.version, "/go.mod") {
			arguments = append(arguments, k.path+"@"+k.version)
		}
	}
	if len(arguments) > 3 {
		slices.Sort(arguments[3:])
		downloaded, err := goCommand(ctx, folder, arguments...)
		if err != nil {
			return err
		}
		if err := addDownloads(public, downloaded); err != nil {
			return fmt.Errorf("output of go mod download: %w", err)
		}
	}
	if problems := compare(recorded, public); len(problems) > 0 {
		return fmt.Errorf("%s: %d of %d lines are not confirmed by %s:\n%s",
			filepath.Join(module, "go.sum"), len(problems), len(recorded), database, strings.Join(problems, "\n"))
	}
	_, err = fmt.Fprintf(out, "%s: %s confirms the %d recorded checksums\n", module, database, len(recorded))
	return err
}

// environment returns the environment of the Go command: the given one, in
// which no setting excludes a module from the database. The Go command
// takes an empty variable for one that is not set and then reads the file
// of "go env -w", which could exclude modules without a word. Each variable
// therefore holds a pattern that matches no module.
func environment(given []string) []string {
	const nothing = "none.invalid"
	return append(slices.Clone(given), "GOFLAGS=-mod=mod", "GOWORK=off", "GOSUMDB="+database,
		"GONOSUMDB="+nothing, "GOPRIVATE="+nothing, "GONOPROXY="+nothing, "GOINSECURE="+nothing)
}

// goCommand runs the Go command in a folder without a file go.sum of its
// own. It sends the names and versions of modules to the proxy and to the
// database, and nothing else of the project. An error of it, also one of
// the network, means that the checksums were not confirmed.
func goCommand(ctx context.Context, folder string, arguments ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", arguments...) //nolint:gosec // The program is fixed, and each argument is a constant or a module of the file go.sum, whose path and version parseSums checked.
	cmd.Dir = folder
	cmd.Env = environment(os.Environ())
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the checksums are not confirmed, because a command failed that asks the module proxy and %s, which have to be reachable: go %s: %w\n%s%s",
			database, strings.Join(arguments[:2], " "), err, stderr.Bytes(), output)
	}
	return output, nil
}

// parseSums reads the text of a file go.sum.
func parseSums(text []byte) (map[key]string, error) {
	sums := map[key]string{}
	for number, line := range strings.Split(string(text), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 || strings.HasPrefix(fields[0], "-") || !strings.HasPrefix(fields[1], "v") || !strings.HasPrefix(fields[2], "h1:") {
			return nil, fmt.Errorf("line %d: want a module, a version and an h1 checksum", number+1)
		}
		k := key{path: fields[0], version: fields[1]}
		if _, twice := sums[k]; twice {
			return nil, fmt.Errorf("line %d: %s is recorded twice", number+1, k)
		}
		sums[k] = fields[2]
	}
	return sums, nil
}

// addDownloads adds the checksums that "go mod download -json" reports.
func addDownloads(sums map[key]string, output []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var module struct {
			Path, Version, Sum, GoModSum, Error string
		}
		err := decoder.Decode(&module)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if module.Error != "" {
			return errors.New(module.Error)
		}
		sums[key{module.Path, module.Version}] = module.Sum
		sums[key{module.Path, module.Version + "/go.mod"}] = module.GoModSum
	}
}

// compare returns one line for each recorded checksum that the database
// does not confirm, in the order of their modules.
func compare(recorded, public map[key]string) []string {
	var problems []string
	for k, sum := range recorded {
		switch confirmed, found := public[k]; {
		case !found:
			problems = append(problems, k.String()+": no checksum was found to compare with")
		case confirmed != sum:
			problems = append(problems, k.String()+": recorded "+sum+", the database holds "+confirmed)
		}
	}
	slices.Sort(problems)
	return problems
}
