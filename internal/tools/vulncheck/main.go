// Command vulncheck runs the vulnerability check of the Go project for one
// module and compares its findings with a list of accepted findings.
//
// It starts govulncheck for the module and reads its findings. A finding
// counts when the check traces it to a function that the code of the module
// calls, which is the condition under which govulncheck itself fails. The
// command fails when such a finding is not on the list, and when the list
// names a finding that the check no longer reports, so that the list never
// holds more than what is found.
//
// The list has one finding on each line: the identifier of the vulnerability
// database, the date of acceptance and the reason. A line that begins with
// "#" is a comment.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// checkTimeout bounds one run of govulncheck.
const checkTimeout = 15 * time.Minute

// accepted is one line of the list.
type accepted struct {
	id     string
	date   string
	reason string
}

// finding is what the check reports for one vulnerability that the code of
// the module calls.
type finding struct {
	id      string
	module  string
	version string
	fixed   string
}

var (
	idPattern   = regexp.MustCompile(`^GO-[0-9]{4}-[0-9]+$`)
	datePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

func main() {
	module := flag.String("module", "", "directory of the Go module to check")
	list := flag.String("accepted", "", "file with the accepted findings")
	modfile := flag.String("modfile", "tools/go.mod", "module file that holds govulncheck as a tool")
	flag.Parse()
	if *module == "" || *list == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: vulncheck -module DIR -accepted FILE [-modfile FILE]")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Stdout, *module, *list, *modfile); err != nil {
		fmt.Fprintln(os.Stderr, "vulncheck:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer, module, list, modfile string) error {
	// An argument that begins with a dash would be read as an option by
	// the programs that receive it.
	for _, argument := range []string{module, list, modfile} {
		if strings.HasPrefix(argument, "-") {
			return fmt.Errorf("the argument %q begins with a dash", argument)
		}
	}
	content, err := os.ReadFile(list) //nolint:gosec // The path is an argument of the person who runs the check.
	if err != nil {
		return err
	}
	entries, err := parseAccepted(content)
	if err != nil {
		return fmt.Errorf("%s: %w", list, err)
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	// The output is the stream of JSON objects of govulncheck. In this
	// format the check ends with the status 0 whatever it finds.
	cmd := exec.CommandContext(ctx, "go", "tool", "-modfile="+modfile, "govulncheck", "-C", module, "-format", "json", "./...") //nolint:gosec // The program is fixed, and the two paths are arguments of the person who runs the check, refused when they begin with a dash.
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 10 * time.Second
	stream, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("govulncheck for %s: %w", module, err)
	}
	found, err := parseFindings(bytes.NewReader(stream))
	if err != nil {
		return fmt.Errorf("output of govulncheck for %s: %w", module, err)
	}
	report, err := compare(module, list, entries, found)
	if _, writeErr := io.WriteString(out, report); writeErr != nil {
		return writeErr
	}
	return err
}

// parseAccepted reads the list of accepted findings.
func parseAccepted(content []byte) ([]accepted, error) {
	var entries []accepted
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for number := 1; scanner.Scan(); number++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !idPattern.MatchString(fields[0]) || !datePattern.MatchString(fields[1]) {
			return nil, fmt.Errorf("line %d: want an identifier, a date and a reason", number)
		}
		if _, err := time.Parse(time.DateOnly, fields[1]); err != nil {
			return nil, fmt.Errorf("line %d: the date is no date of the calendar", number)
		}
		if slices.ContainsFunc(entries, func(e accepted) bool { return e.id == fields[0] }) {
			return nil, fmt.Errorf("line %d: %s is listed twice", number, fields[0])
		}
		entries = append(entries, accepted{id: fields[0], date: fields[1], reason: strings.Join(fields[2:], " ")})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// message is one object of the output of govulncheck. Only the findings are
// read.
type message struct {
	Finding *struct {
		OSV          string `json:"osv"`
		FixedVersion string `json:"fixed_version"`
		Trace        []struct {
			Module   string `json:"module"`
			Version  string `json:"version"`
			Function string `json:"function"`
		} `json:"trace"`
	} `json:"finding"`
}

// parseFindings returns the vulnerabilities that the check traces to a
// called function, one for each identifier, in the order of the identifiers.
func parseFindings(stream io.Reader) ([]finding, error) {
	byID := map[string]finding{}
	decoder := json.NewDecoder(stream)
	for {
		var m message
		err := decoder.Decode(&m)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		f := m.Finding
		// The first frame of a trace is the place of the vulnerability. It
		// names a function only when the check found a call that reaches it.
		if f == nil || len(f.Trace) == 0 || f.Trace[0].Function == "" {
			continue
		}
		if !idPattern.MatchString(f.OSV) {
			return nil, fmt.Errorf("a finding has the identifier %q", f.OSV)
		}
		byID[f.OSV] = finding{id: f.OSV, module: f.Trace[0].Module, version: f.Trace[0].Version, fixed: f.FixedVersion}
	}
	found := make([]finding, 0, len(byID))
	for _, f := range byID {
		found = append(found, f)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].id < found[j].id })
	return found, nil
}

// compare returns the report of the accepted findings, and an error when the
// findings and the list differ.
func compare(module, list string, entries []accepted, found []finding) (string, error) {
	var report strings.Builder
	var unlisted, gone []string
	for _, f := range found {
		index := slices.IndexFunc(entries, func(e accepted) bool { return e.id == f.id })
		fixed := f.fixed
		if fixed == "" {
			fixed = "no fixed version"
		}
		if index < 0 {
			unlisted = append(unlisted, fmt.Sprintf("%s in %s %s (%s)", f.id, f.module, f.version, fixed))
			continue
		}
		fmt.Fprintf(&report, "accepted on %s: %s in %s %s (%s): %s\n", entries[index].date, f.id, f.module, f.version, fixed, entries[index].reason)
	}
	for _, e := range entries {
		if !slices.ContainsFunc(found, func(f finding) bool { return f.id == e.id }) {
			gone = append(gone, e.id)
		}
	}
	switch {
	case len(unlisted) > 0:
		return report.String(), fmt.Errorf("the code of %s reaches vulnerabilities that %s does not accept:\n  %s", module, list, strings.Join(unlisted, "\n  "))
	case len(gone) > 0:
		return report.String(), fmt.Errorf("%s accepts findings that the check no longer reports for %s; remove them: %s", list, module, strings.Join(gone, ", "))
	}
	fmt.Fprintf(&report, "%s: %d findings, all accepted in %s\n", module, len(found), list)
	return report.String(), nil
}
