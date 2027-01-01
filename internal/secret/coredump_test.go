package secret

import (
	"syscall"
	"testing"
)

// After the call the process has a limit of zero for the size of a core
// file, the soft and the hard limit, and a second call changes nothing.
//
// Spec: SCT-030
func TestDisableCoreDumps(t *testing.T) {
	for range 2 {
		if err := DisableCoreDumps(); err != nil {
			t.Fatalf("DisableCoreDumps: got error %v, want none", err)
		}
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &limit); err != nil {
			t.Fatalf("Getrlimit: got error %v, want none", err)
		}
		if limit.Cur != 0 || limit.Max != 0 {
			t.Errorf("limit of the size of a core file: got %d soft and %d hard, want 0 and 0", limit.Cur, limit.Max)
		}
	}
}
