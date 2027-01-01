// Package scripttest holds what the tests of several packages share when
// they run the fixed scripts of package script on the machine of the test,
// which then stands for a server.
package scripttest

import (
	"runtime"
	"testing"
)

// Require skips a test that runs the fixed scripts, unless the machine of
// the test runs Linux. The scripts are written for the shell and the
// utilities of a server: Bash 4.0 or later, flock of util-linux and the
// GNU core utilities or the implementation that a Tier 1 distribution
// ships in their place (docs/spec/02-servers-and-ssh.md, HST-037). Of the
// platforms of the operator machine, only Linux provides them; macOS ships
// Bash 3.2, no flock and the utilities of BSD (docs/design/assumptions.md,
// F-765, F-816). What needs these tests is verified on Linux only
// (docs/spec/17-distribution-and-compatibility.md, DST-020).
//
// On Linux the test runs, and a program that is missing fails it, as it
// fails the script on a server: the scripts run with the real programs.
func Require(tb testing.TB) {
	tb.Helper()
	if runtime.GOOS != "linux" {
		tb.Skipf("the fixed scripts of a server run on Linux only, with Bash 4, flock of util-linux and the GNU core utilities; this machine runs %s", runtime.GOOS)
	}
}
