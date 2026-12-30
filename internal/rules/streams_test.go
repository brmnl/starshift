package rules

import (
	"fmt"
	"go/ast"
	"slices"
	"testing"
)

// streamSite is one function of product code that names the standard
// output or the standard error of the process.
type streamSite struct {
	pkg      string
	function string
	reason   string
}

// streamSites returns the functions that may name os.Stdout and
// os.Stderr.
func streamSites() []streamSite {
	return []streamSite{
		{
			pkg: "cmd/starshift", function: "main",
			reason: "the main function hands the streams of the process to the invocation; every other code writes to the streams that it is given",
		},
	}
}

// loggerMembers returns the members of the package log that do not use
// its default logger, which writes to the standard error of the process
// and whose Fatal functions end the process.
func loggerMembers() []string {
	return []string{"LUTC", "Ldate", "Llongfile", "Lmicroseconds", "Lmsgprefix", "Logger", "Lshortfile", "LstdFlags", "Ltime", "New"}
}

// defaultLoggerMembers returns the members of the package log/slog that
// use or replace its default logger.
func defaultLoggerMembers() []string {
	return []string{
		"Debug", "DebugContext", "Default", "Error", "ErrorContext", "Info", "InfoContext", "Log", "LogAttrs",
		"SetDefault", "SetLogLoggerLevel", "Warn", "WarnContext", "With",
	}
}

func streamRule() rule {
	return rule{
		text: "results go to the standard output of the invocation and diagnostics to its standard error: only the main function names os.Stdout and os.Stderr, " +
			"and no code uses the default logger of log or of log/slog, which writes to the standard error of the process",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 8; docs/spec/15-cli-and-output.md, CLI-016; " +
			".golangci.yml forbids os.Exit, fmt.Print and print, which this check does not repeat",
		exception: "a function that hands the streams of the process on goes into streamSites() in internal/rules/streams_test.go with the reason; " +
			"the default loggers have no exception: give a logger the writer of the invocation",
	}
}

// The check adds to the linter what it does not forbid. It cannot see a
// write to the file descriptors 1 and 2 by another way, such as
// os.NewFile or the package syscall.
//
// Spec: CLI-016
func TestProductCode_WritesToTheStreamsOfTheInvocation(t *testing.T) {
	t.Parallel()
	report(t, streamRule(), checkStreams(product(loadModule(t), testSupport()), streamSites()))
}

// checkStreams reports every use of os.Stdout and os.Stderr outside the
// listed functions, every use of a default logger, and every entry of the
// table that matches no use.
func checkStreams(files []*source, sites []streamSite) []finding {
	var findings []finding
	used := map[int]bool{}
	for _, file := range files {
		file.walk(func(function *ast.FuncDecl, node ast.Node) {
			selected, ok := node.(*ast.SelectorExpr)
			if !ok {
				return
			}
			imported, member, ok := file.selector(selected)
			switch {
			case !ok:
			case imported == "os" && (member == "Stdout" || member == "Stderr"):
				index := slices.IndexFunc(sites, func(site streamSite) bool {
					return site.pkg == file.pkg && site.function == functionName(function)
				})
				if index < 0 || function == nil {
					findings = append(findings, file.at(selected, "got os.%s in %s of %s, want the stream that the invocation passes in", member, describe(function), file.pkg))
					return
				}
				used[index] = true
			case imported == "log" && !slices.Contains(loggerMembers(), member):
				findings = append(findings, file.at(selected, "got log.%s, which uses the default logger of the process, want a logger with the writer of the invocation", member))
			case imported == "log/slog" && slices.Contains(defaultLoggerMembers(), member):
				findings = append(findings, file.at(selected, "got slog.%s, which uses the default logger of the process, want a logger with the writer of the invocation", member))
			}
		})
	}
	for i, site := range sites {
		if !used[i] && exists(files, site.pkg) {
			findings = append(findings, finding{file: site.pkg, text: fmt.Sprintf(
				"got an entry of streamSites() for %s, which names neither os.Stdout nor os.Stderr: want the entry removed", site.function)})
		}
	}
	return findings
}

func TestCheckStreams(t *testing.T) {
	sites := []streamSite{{pkg: "cmd/app", function: "main", reason: "the sample"}}
	const mainFile = `package main

import (
	"os"

	"example.test/app/internal/app"
)

func main() {
	app.Run(os.Stdout, os.Stderr)
}
`
	tests := []struct {
		name  string
		texts map[string]string
		also  []string
	}{
		{
			name: "streams_passed_in",
			texts: map[string]string{
				"cmd/app/main.go": mainFile,
				"internal/app/app.go": `package app

import (
	"fmt"
	"io"
	"log"
	"log/slog"
)

func Run(stdout, stderr io.Writer) {
	fmt.Fprintln(stdout, "done")
	log.New(stderr, "", log.LstdFlags).Print("note")
	slog.New(slog.NewTextHandler(stderr, nil)).Info("note")
}
`,
			},
		},
		{
			name: "streams_of_the_process_named_directly",
			texts: map[string]string{
				"cmd/app/main.go": mainFile + `
func other() {
	_, _ = os.Stderr.WriteString("note") // finding
}
`,
				"internal/app/app.go": `package app

import (
	"fmt"
	"os"
)

func Run() {
	fmt.Fprintln(os.Stdout, "done") // finding
	fmt.Fprintln(os.Stderr, "note") // finding
}
`,
			},
		},
		{
			name: "default_loggers",
			texts: map[string]string{
				"cmd/app/main.go": mainFile,
				"internal/app/app.go": `package app

import (
	"log"
	"log/slog"
)

func Run() {
	log.Printf("note %d", 1) // finding
	log.Fatal("end") // finding
	log.SetOutput(nil) // finding
	slog.Info("note") // finding
	slog.SetDefault(nil) // finding
}
`,
			},
		},
		{
			name:  "entry_that_names_no_stream",
			texts: map[string]string{"cmd/app/main.go": "package main\n\nfunc main() {}\n"},
			also:  []string{"cmd/app:0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkStreams(sample(t, tt.texts), sites), tt.texts, tt.also...)
		})
	}
}
