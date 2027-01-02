//go:build integration

package script

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

// sourceTests are the tests that read the source files of the package or
// need a program that no server has. They run with "make test".
const sourceTests = "^(TestUserspaceTests_NameEveryFixedScript|TestScripts_ChangeNoFirewallAndNoNetworkSetting|TestSetupScript_Shellcheck)$"

// TestUserspace_EveryFixedScript runs the tests of this package on a server
// with the userspace of Ubuntu 26.04, whose core utilities are those of
// uutils, and on one with the userspace of Debian 13, which has those of
// GNU. The tests are built once, as a program without a C library, and run
// as the account of the server. Each has the same expectation on both, and
// so each fixed script gives the same results: the same tests and subtests
// pass, none fails, and none is skipped.
//
// Case HST-037-6.
//
// Spec: HST-037
func TestUserspace_EveryFixedScript(t *testing.T) {
	scripts := fixedScriptNames(t)
	if len(scripts) == 0 {
		t.Fatal("fixed scripts of the package: got none, want some")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	program := filepath.Join(t.TempDir(), "script.test")
	build := exec.CommandContext(ctx, "go", "test", "-c", "-o", program, ".") //nolint:gosec // The only variable is a path in the temporary directory of the test.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the tests: %v\n%s", err, output)
	}
	content, err := os.ReadFile(program) //nolint:gosec // The file is the one that the test has just built.
	if err != nil {
		t.Fatalf("read the built tests: %v", err)
	}

	distributions := []testserver.Distribution{testserver.Debian13, testserver.Ubuntu2604}
	passed := make([][]string, len(distributions))
	t.Run("servers", func(t *testing.T) {
		for index, distribution := range distributions {
			t.Run(string(distribution), func(t *testing.T) {
				t.Parallel()
				server := testserver.Start(ctx, t, testserver.EngineMinimum, testserver.Userspace(distribution))
				passed[index] = runUserspaceTests(ctx, t, server, string(content))
				for _, name := range scripts {
					if test := userspaceTests()[name]; !slices.Contains(passed[index], test) {
						t.Errorf("fixed script %s: got no pass of %s, want one", name, test)
					}
				}
			})
		}
	})
	if t.Failed() {
		return
	}
	for index, name := range distributions {
		other := passed[1-index]
		for _, test := range passed[index] {
			if !slices.Contains(other, test) {
				t.Errorf("%s: got a pass on %s alone, want the same results on %s", test, name, distributions[1-index])
			}
		}
	}
}

// runUserspaceTests runs the built tests on a server as its account, and
// returns the tests and subtests that passed.
func runUserspaceTests(ctx context.Context, t *testing.T, server *testserver.Server, program string) []string {
	t.Helper()
	const folder = "/opt/starshift-scripts"
	server.ExecInput(ctx, t, program, "bash", "-c", `mkdir -p -- "$1/testdata/setup" && cat >"$1/script.test" && chmod 0755 -- "$1/script.test"`, "bash", folder)
	files, err := filepath.Glob(filepath.Join("testdata", "setup", "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("files of testdata/setup: got %q and %v, want some", files, err)
	}
	for _, name := range files {
		content, err := os.ReadFile(name) //nolint:gosec // The file is test data of the package.
		if err != nil {
			t.Fatalf("read the test data: %v", err)
		}
		server.ExecInput(ctx, t, string(content), "bash", "-c", `cat >"$1"`, "bash", folder+"/"+name)
	}
	// The status stands in the last line, so that the output of tests that
	// fail is not lost.
	output := server.Exec(ctx, t, "runuser", "-u", server.Account, "--", "bash", "-c",
		`cd -- "$1" && { ./script.test -test.v -test.timeout 5m -test.skip "$2" 2>&1; printf '\nstatus %s\n' "$?"; }`, "bash", folder, sourceTests)
	if !strings.HasSuffix(output, "\nstatus 0\n") {
		t.Errorf("tests of the fixed scripts on %s: got the end %q, want the status 0", server.Distribution, output[max(0, len(output)-200):])
	}
	var passed []string
	for _, found := range regexp.MustCompile(`(?m)^ *--- (PASS|FAIL|SKIP): (\S+)`).FindAllStringSubmatch(output, -1) {
		if found[1] != "PASS" {
			t.Errorf("%s on %s: got %s, want a pass\n%s", found[2], server.Distribution, found[1], outputOf(output, found[2]))
			continue
		}
		passed = append(passed, found[2])
	}
	return passed
}

// outputOf returns what a test wrote, out of the output of all tests.
func outputOf(output, test string) string {
	var lines []string
	own := false
	for line := range strings.SplitSeq(output, "\n") {
		if name, found := strings.CutPrefix(line, "=== "); found {
			fields := strings.Fields(name)
			own = len(fields) == 2 && fields[1] == test
			continue
		}
		if own {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines[:min(len(lines), 40)], "\n")
}
