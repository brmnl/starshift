// Command containersuite runs the container suite of DST-019 on one
// platform or on several, one after the other.
//
// A platform is a distribution, a version of Docker Engine and a network of
// the test servers. The tests of the suite are the integration tests that
// start test servers: each runs in a process of its own, with the variables
// of internal/testserver that select the platform, and some run side by
// side. A test that someone adds to one of the packages belongs to the suite
// unless it is excluded here with a reason.
//
// The suite passes when every test has passed. A test that is skipped, a
// subtest that is skipped, a test that did not run, a scenario of DST-019
// without its test and an unknown platform are failures, so that a run never
// passes for more than it has shown.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// testTimeout bounds one test of the suite.
	testTimeout = "30m"

	everything = "all"
)

// A suite is what runs on every platform.
type suite struct {
	// packages are the folders of the packages, each with its tests.
	packages []testPackage
	// scenarios are what DST-019 says that the suite verifies, each with
	// tests that show it.
	scenarios map[string][]string
}

// A testPackage is a package whose integration tests belong to the suite.
type testPackage struct {
	folder string
	// only names the tests that belong to the suite. Without it every test
	// of a file with the build tag "integration" does.
	only []string
	// excluded names tests that do not belong to the suite, each with the
	// reason.
	excluded map[string]string
}

// containerSuite returns the suite of the project.
func containerSuite() suite {
	return suite{
		packages: []testPackage{
			{folder: "internal/cli", excluded: map[string]string{
				"TestIntegrationBuildSecrets": "it builds on the operator machine and starts no test server",
			}},
			{folder: "internal/remote", excluded: map[string]string{
				"TestKilledClientHelper": "it is the helper process of TestIntegration",
			}},
			{folder: "internal/transport", excluded: map[string]string{
				"TestKilledInvocationHelper": "it is the helper process of TestIntegration",
			}},
			{folder: "internal/script", only: []string{"TestUserspace_EveryFixedScript"}},
			{folder: "internal/testserver", only: []string{"TestPlatform"}},
		},
		scenarios: map[string][]string{
			"deployments":                          {"internal/cli.TestIntegrationDeploy", "internal/cli.TestIntegrationDeployWithRegistry", "internal/cli.TestIntegrationDeployWithoutRegistry", "internal/cli.TestIntegrationStatefulService"},
			"rollback":                             {"internal/cli.TestIntegrationRollbackAndRun"},
			"traffic switch under load":            {"internal/cli.TestIntegrationIngress"},
			"recovery after an interruption":       {"internal/cli.TestIntegrationDeploy", "internal/cli.TestIntegrationIngress", "internal/remote.TestIntegration"},
			"locks":                                {"internal/cli.TestIntegrationLockStatus", "internal/remote.TestIntegration"},
			"secrets":                              {"internal/cli.TestIntegrationSecretFiles", "internal/cli.TestIntegrationSecurityProperties"},
			"hooks":                                {"internal/cli.TestIntegrationDeploy"},
			"several projects on one server":       {"internal/cli.TestIntegrationIngress", "internal/cli.TestIntegrationAddressFamilies"},
			"dual-stack and IPv6-only servers":     {"internal/cli.TestIntegrationAddressFamilies"},
			"fixed scripts on the core utilities":  {"internal/script.TestUserspace_EveryFixedScript"},
			"what a test server provides to tests": {"internal/testserver.TestPlatform"},
		},
	}
}

// A test is one test function of the suite.
type test struct{ folder, name string }

func (t test) String() string { return t.folder + "." + t.name }

// tests returns the tests of the suite below the root of the repository. A
// name that the suite states and that no file declares is an error.
func (s suite) tests(root string) ([]test, error) {
	var all []test
	for _, p := range s.packages {
		declared, err := integrationTests(filepath.Join(root, filepath.FromSlash(p.folder)))
		if err != nil {
			return nil, err
		}
		for _, name := range append(slices.Sorted(maps.Keys(p.excluded)), p.only...) {
			if !slices.Contains(declared, name) {
				return nil, fmt.Errorf("%s has no integration test %s, which the suite names", p.folder, name)
			}
		}
		count := 0
		for _, name := range declared {
			if _, out := p.excluded[name]; out || (len(p.only) > 0 && !slices.Contains(p.only, name)) {
				continue
			}
			all = append(all, test{p.folder, name})
			count++
		}
		if count == 0 {
			return nil, fmt.Errorf("%s has no test for the suite", p.folder)
		}
	}
	for _, scenario := range slices.Sorted(maps.Keys(s.scenarios)) {
		for _, name := range s.scenarios[scenario] {
			if !slices.ContainsFunc(all, func(t test) bool { return t.String() == name }) {
				return nil, fmt.Errorf("the scenario %q has no test %s", scenario, name)
			}
		}
	}
	return all, nil
}

// integrationTests returns the test functions of the files of a folder that
// need the build tag "integration".
func integrationTests(folder string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(folder, "*_test.go"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, path := range files {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if !needsIntegration(file) {
			continue
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if ok && function.Recv == nil && strings.HasPrefix(function.Name.Name, "Test") && function.Name.Name != "TestMain" {
				names = append(names, function.Name.Name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// needsIntegration reports whether a file is built only with the build tag
// "integration".
func needsIntegration(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, comment := range group.List {
			expression, err := constraint.Parse(comment.Text)
			if err == nil && !expression.Eval(func(tag string) bool { return tag != "integration" }) {
				return true
			}
		}
	}
	return false
}

// A platform is the value of each of the three variables.
type platform struct{ distribution, engine, network string }

func (p platform) String() string { return p.distribution + "/" + p.engine + "/" + p.network }

// platforms returns the platforms that the three values select. Each value
// is one of the known ones or "all".
func platforms(distribution, engine, network string) ([]platform, error) {
	choose := func(what, value string, known ...string) ([]string, error) {
		if value == everything {
			return known, nil
		}
		if !slices.Contains(known, value) {
			return nil, fmt.Errorf("the %s is %q, want %q or one of %q", what, value, everything, known)
		}
		return []string{value}, nil
	}
	// The values are those of internal/testserver, which only an integration
	// test can import. A test compares them.
	distributions, err := choose("distribution", distribution, "debian-13", "ubuntu-24.04", "ubuntu-26.04")
	if err != nil {
		return nil, err
	}
	engines, err := choose("engine", engine, "minimum", "newest")
	if err != nil {
		return nil, err
	}
	networks, err := choose("network", network, "ipv4", "ipv6", "dual-stack")
	if err != nil {
		return nil, err
	}
	var chosen []platform
	for _, d := range distributions {
		for _, e := range engines {
			for _, n := range networks {
				chosen = append(chosen, platform{d, e, n})
			}
		}
	}
	return chosen, nil
}

// event is a line of the output of "go test -json".
type event struct {
	Action string
	Test   string
	Output string
}

// verdict reads the output of "go test -json" for one test and returns the
// text that the test wrote, and an error unless the test passed without a
// skipped part.
func verdict(name string, output []byte) (string, error) {
	var text strings.Builder
	var skipped, failed []string
	passed := false
	lines := bufio.NewReader(bytes.NewReader(output))
	for {
		line, err := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var e event
			if json.Unmarshal(line, &e) != nil {
				// The go command writes some messages as plain text.
				text.Write(line)
				continue
			}
			text.WriteString(e.Output)
			switch {
			case e.Test == "":
			case e.Action == "skip":
				skipped = append(skipped, e.Test)
			case e.Action == "fail":
				failed = append(failed, e.Test)
			case e.Action == "pass" && e.Test == name:
				passed = true
			}
		}
		if err != nil {
			break
		}
	}
	switch {
	case len(failed) > 0:
		return text.String(), fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	case len(skipped) > 0:
		return text.String(), fmt.Errorf("skipped: %s", strings.Join(skipped, ", "))
	case !passed:
		return text.String(), errors.New("did not run to its end")
	}
	return text.String(), nil
}

// A runner starts one test on one platform and returns the output of "go
// test -json".
type runner func(ctx context.Context, p platform, t test) ([]byte, error)

// goTest is the runner of the command.
func goTest(ctx context.Context, p platform, t test) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-tags", "integration", "-count=1", "-timeout", testTimeout, "-run", "^"+t.name+"$", "./"+t.folder) //nolint:gosec // The arguments are names of the repository.
	cmd.Env = append(os.Environ(),
		"STARSHIFT_SUITE_DISTRIBUTION="+p.distribution, "STARSHIFT_SUITE_ENGINE="+p.engine, "STARSHIFT_SUITE_NETWORK="+p.network)
	// A test removes its containers when it ends, so it gets a signal first.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = time.Minute
	return cmd.CombinedOutput()
}

// run runs every test on every platform, up to parallel of them at the same
// time, and writes the result of each and the output of those that did not
// pass. With a folder for logs it writes the whole output of each there.
func run(ctx context.Context, out io.Writer, start runner, chosen []platform, tests []test, parallel int, logs string) error {
	if len(chosen) == 0 || len(tests) == 0 || parallel < 1 {
		return errors.New("there is nothing to run")
	}
	var bad []string
	for _, p := range chosen {
		_, _ = fmt.Fprintf(out, "container suite on %s: %d tests\n", p, len(tests))
		var wg sync.WaitGroup
		var mu sync.Mutex
		free := make(chan struct{}, parallel)
		for _, t := range tests {
			free <- struct{}{}
			wg.Go(func() {
				defer func() { <-free }()
				began := time.Now()
				output, startErr := start(ctx, p, t)
				text, err := verdict(t.name, output)
				if err == nil && startErr != nil {
					err = startErr
				}
				elapsed := time.Since(began).Round(time.Second)
				mu.Lock()
				defer mu.Unlock()
				if logs != "" {
					name := strings.NewReplacer("/", "-").Replace(p.String()+"-"+t.String()) + ".log"
					if writeErr := os.WriteFile(filepath.Join(logs, name), []byte(text), 0o600); writeErr != nil {
						err = errors.Join(err, writeErr)
					}
				}
				if err == nil {
					_, _ = fmt.Fprintf(out, "  pass %s (%s)\n", t, elapsed)
					return
				}
				bad = append(bad, p.String()+" "+t.String())
				_, _ = fmt.Fprintf(out, "  FAIL %s (%s): %v\n%s\n", t, elapsed, err, text)
			})
		}
		wg.Wait()
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("%d of %d did not pass:\n  %s", len(bad), len(chosen)*len(tests), strings.Join(bad, "\n  "))
	}
	_, _ = fmt.Fprintf(out, "every test passed on %d platforms\n", len(chosen))
	return nil
}

func main() {
	distribution := flag.String("distribution", everything, "distribution of the test servers, or all")
	engine := flag.String("engine", everything, "version of Docker Engine: minimum, newest or all")
	network := flag.String("network", everything, "network of the test servers: ipv4, ipv6, dual-stack or all")
	parallel := flag.Int("parallel", 3, "number of tests that run at the same time")
	logs := flag.String("logs", "", "existing folder for the output of each test")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "containersuite: got an argument, want options only")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	chosen, err := platforms(*distribution, *engine, *network)
	if err == nil {
		var tests []test
		if tests, err = containerSuite().tests("."); err == nil {
			err = run(ctx, os.Stdout, goTest, chosen, tests, *parallel, *logs)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "containersuite:", err)
		os.Exit(1) //nolint:gocritic // The process ends, and the signal handler with it.
	}
}
