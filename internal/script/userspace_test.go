package script

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// userspaceTests names, for every fixed script, a test that runs it with the
// shell and the utilities of the machine and checks its results.
func userspaceTests() map[string]string {
	return map[string]string{
		"audit-append":     "TestAuditLog_Append",
		"audit-read":       "TestAuditLog_Read",
		"lock-session":     "TestSession_AcquireAndRelease",
		"lock-status":      "TestReader_ReadLocks",
		"server-addresses": "TestReadAddresses",
		"server-clock":     "TestServerTime",
		"server-facts":     "TestReadFacts",
		"server-listeners": "TestReadListeners",
		"server-paths":     "TestReadPaths",
		"server-routes":    "TestReadRoutes",
		"server-setup":     "TestSetupScript_Preview",
		"server-space":     "TestReadSpace",
		"server-survey":    "TestReadSurvey",
		"session-probe":    "TestProbe",
		"state-list":       "TestReader_ReadDir",
		"state-mkdir":      "TestDirectory_MakeDir",
		"state-read":       "TestReader_ReadFile",
		"state-remove":     "TestDirectory_RemoveFile",
		"state-rmdir":      "TestDirectory_RemoveDirectory",
		"state-write":      "TestDirectory_WriteFile",
		"tail-write":       "TestTails_WriteFile",
	}
}

// A new fixed script without a test for the userspace of each distribution is
// found by "make check", and not first by the container suite. The test that
// runs them is TestUserspace_EveryFixedScript (case HST-037-6).
//
// Spec: HST-037
func TestUserspaceTests_NameEveryFixedScript(t *testing.T) {
	scripts := fixedScriptNames(t)
	if named := slices.Sorted(maps.Keys(userspaceTests())); len(scripts) == 0 || !slices.Equal(named, scripts) {
		t.Errorf("fixed scripts with a test for the userspace: got %q, want those of the package, %q", named, scripts)
	}
}

// fixedScriptNames returns the names of the fixed scripts in ascending
// order, as the source files of the package give them, so that a new script
// without a test for the userspace is found.
func fixedScriptNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("source files of the package: %v", err)
	}
	given := regexp.MustCompile(`Script\{name: ("([^"]+)"|setupScriptName)`)
	var names []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		content, err := os.ReadFile(file) //nolint:gosec // The file is a source file of the package.
		if err != nil {
			t.Fatalf("read a source file: %v", err)
		}
		for _, found := range given.FindAllStringSubmatch(string(content), -1) {
			name := found[2]
			if name == "" {
				name = setupScriptName
			}
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
