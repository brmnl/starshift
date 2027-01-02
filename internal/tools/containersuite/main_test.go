package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The suite of the project names tests that exist, each scenario of DST-019
// has its tests, and the platforms are those of internal/testserver.
func TestContainerSuite(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	tests, err := containerSuite().tests(root)
	if err != nil {
		t.Fatalf("tests of the suite: got %v, want no error", err)
	}
	for _, out := range []string{"internal/cli.TestIntegrationBuildSecrets", "internal/remote.TestKilledClientHelper", "internal/testserver.TestSweep"} {
		if slices.ContainsFunc(tests, func(found test) bool { return found.String() == out }) {
			t.Errorf("tests of the suite: got %s, want it left out", out)
		}
	}

	source, err := os.ReadFile(filepath.Join(root, "internal", "testserver", "platform.go")) //nolint:gosec // The path is one of the repository.
	if err != nil {
		t.Fatal(err)
	}
	all, err := platforms(everything, everything, everything)
	if err != nil {
		t.Fatalf("every platform: got %v, want no error", err)
	}
	var known []string
	for _, found := range regexp.MustCompile(`(?m)^\t\w+ +(?:Distribution|Network) += "([^"]+)"$`).FindAllStringSubmatch(string(source), -1) {
		known = append(known, found[1])
	}
	engines := regexp.MustCompile(`"(\w+)": Engine`).FindAllStringSubmatch(string(source), -1)
	for _, found := range engines {
		known = append(known, found[1])
	}
	var used []string
	for _, p := range all {
		used = append(used, p.distribution, p.engine, p.network)
	}
	slices.Sort(known)
	slices.Sort(used)
	if used = slices.Compact(used); len(all) != 18 || !slices.Equal(known, used) {
		t.Errorf("platforms: got %d with the values %q, want 18 with those of internal/testserver, %q", len(all), used, known)
	}
}

func TestPlatforms(t *testing.T) {
	got, err := platforms("ubuntu-26.04", "newest", everything)
	if want := []platform{{"ubuntu-26.04", "newest", "ipv4"}, {"ubuntu-26.04", "newest", "ipv6"}, {"ubuntu-26.04", "newest", "dual-stack"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("one distribution and one engine: got %v and %v, want %v", got, err, want)
	}
	for _, values := range [][3]string{{"", everything, everything}, {"debian", everything, everything}, {everything, "latest", everything}, {everything, everything, "ipv5"}} {
		if got, err := platforms(values[0], values[1], values[2]); err == nil {
			t.Errorf("values %q: got %v, want an error", values, got)
		}
	}
}

func TestSuite_Tests(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "p"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"a_test.go": "//go:build integration\n\npackage p\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n\nfunc TestA(t *testing.T) {}\n\nfunc TestMain(m *testing.M) {}\n\nfunc helper() {}\n",
		"b_test.go": "//go:build linux && integration\n\npackage p\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
		"c_test.go": "package p\n\nimport \"testing\"\n\nfunc TestUnit(t *testing.T) {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, "p", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name  string
		suite suite
		want  string
		error string
	}{
		{name: "every_test", suite: suite{packages: []testPackage{{folder: "p"}}}, want: "p.TestA p.TestB p.TestC"},
		{name: "excluded", suite: suite{packages: []testPackage{{folder: "p", excluded: map[string]string{"TestA": "a reason"}}}}, want: "p.TestB p.TestC"},
		{name: "only", suite: suite{packages: []testPackage{{folder: "p", only: []string{"TestC"}}}}, want: "p.TestC"},
		{name: "only_an_unknown_one", suite: suite{packages: []testPackage{{folder: "p", only: []string{"TestUnit"}}}}, error: "no integration test TestUnit"},
		{name: "excluded_an_unknown_one", suite: suite{packages: []testPackage{{folder: "p", excluded: map[string]string{"TestD": "a reason"}}}}, error: "no integration test TestD"},
		{name: "nothing_left", suite: suite{packages: []testPackage{{folder: "p", only: []string{"TestC"}, excluded: map[string]string{"TestC": "a reason"}}}}, error: "no test for the suite"},
		{name: "no_such_folder", suite: suite{packages: []testPackage{{folder: "q"}}}, error: "no test for the suite"},
		{name: "scenario_without_its_test", suite: suite{packages: []testPackage{{folder: "p"}}, scenarios: map[string][]string{"locks": {"p.TestD"}}}, error: `the scenario "locks" has no test p.TestD`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.suite.tests(root)
			if tt.error != "" {
				if err == nil || !strings.Contains(err.Error(), tt.error) {
					t.Errorf("error: got %v, want one with %q", err, tt.error)
				}
				return
			}
			var names []string
			for _, found := range got {
				names = append(names, found.String())
			}
			if err != nil || strings.Join(names, " ") != tt.want {
				t.Errorf("tests: got %q and %v, want %q", names, err, tt.want)
			}
		})
	}
}

// Only a test that ran to its end and skipped nothing passes.
func TestVerdict(t *testing.T) {
	const succeeding = `{"Action":"run","Test":"TestA"}
{"Action":"output","Test":"TestA","Output":"words\n"}
{"Action":"pass","Test":"TestA"}
{"Action":"pass"}
`
	for _, tt := range []struct{ name, output, error string }{
		{name: "pass", output: succeeding},
		{name: "skipped", output: `{"Action":"skip","Test":"TestA"}` + "\n" + `{"Action":"pass"}`, error: "skipped: TestA"},
		{name: "skipped_part", output: `{"Action":"skip","Test":"TestA/part"}` + "\n" + succeeding, error: "skipped: TestA/part"},
		{name: "failed_part", output: `{"Action":"fail","Test":"TestA/part"}` + "\n" + `{"Action":"fail","Test":"TestA"}`, error: "failed: TestA/part, TestA"},
		{name: "another_test", output: strings.ReplaceAll(succeeding, "TestA", "TestB"), error: "did not run to its end"},
		{name: "no_test_matched", output: `{"Action":"output","Output":"testing: warning: no tests to run\n"}` + "\n" + `{"Action":"pass"}`, error: "did not run to its end"},
		{name: "build_error", output: "# package\nundefined: x\n", error: "did not run to its end"},
		{name: "nothing", error: "did not run to its end"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text, err := verdict("TestA", []byte(tt.output))
			if got := errorText(err); got != tt.error {
				t.Errorf("error: got %q, want %q", got, tt.error)
			}
			if tt.name == "pass" && text != "words\n" {
				t.Errorf("text: got %q, want what the test wrote", text)
			}
			if tt.name == "build_error" && !strings.Contains(text, "undefined: x") {
				t.Errorf("text: got %q, want the message of the build", text)
			}
		})
	}
}

func TestRun(t *testing.T) {
	tests := []test{{"p", "TestA"}, {"p", "TestB"}}
	chosen := []platform{{"debian-13", "minimum", "ipv4"}, {"debian-13", "minimum", "ipv6"}}
	passing := func(_ context.Context, _ platform, tt test) ([]byte, error) {
		return []byte(`{"Action":"pass","Test":"` + tt.name + `"}`), nil
	}
	logs := t.TempDir()
	var out strings.Builder
	if err := run(t.Context(), &out, passing, chosen, tests, 2, logs); err != nil || strings.Count(out.String(), "  pass ") != 4 {
		t.Errorf("tests that pass: got %v and %q, want four passes", err, out.String())
	}
	if files, _ := filepath.Glob(filepath.Join(logs, "debian-13-minimum-ipv*-p.Test?.log")); len(files) != 4 {
		t.Errorf("logs: got %q, want one for each test on each platform", files)
	}

	// One test fails on one platform, and the others run all the same.
	out.Reset()
	err := run(t.Context(), &out, func(ctx context.Context, p platform, tt test) ([]byte, error) {
		if p.network == "ipv4" && tt.name == "TestA" {
			return []byte(`{"Action":"output","Test":"TestA","Output":"the cause\n"}` + "\n" + `{"Action":"skip","Test":"TestA"}`), nil
		}
		return passing(ctx, p, tt)
	}, chosen, tests, 1, "")
	if got := errorText(err); !strings.Contains(got, "1 of 4 did not pass:\n  debian-13/minimum/ipv4 p.TestA") {
		t.Errorf("one skipped test: got the error %q, want the test and its platform", got)
	}
	if strings.Count(out.String(), "  pass ") != 3 || !strings.Contains(out.String(), "the cause") {
		t.Errorf("output: got %q, want three passes and the output of the test that was skipped", out.String())
	}

	// A process that ends with an error does not pass.
	err = run(t.Context(), &out, func(ctx context.Context, p platform, tt test) ([]byte, error) {
		output, _ := passing(ctx, p, tt)
		return output, errors.New("exit status 1")
	}, chosen, tests, 2, "")
	if err == nil {
		t.Error("a process with an error: got no error, want one")
	}
	if err := run(t.Context(), &out, passing, chosen, nil, 2, ""); err == nil {
		t.Error("no tests: got no error, want one")
	}
	if err := run(t.Context(), &out, passing, nil, tests, 2, ""); err == nil {
		t.Error("no platforms: got no error, want one")
	}
}

// errorText returns the text of an error, empty for none.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
